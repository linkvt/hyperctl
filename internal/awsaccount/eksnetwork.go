package awsaccount

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
)

const (
	eksVPCCIDR   = "10.0.0.0/16"
	eksZoneCount = 3
	// loadBalancerTag marks the subnets that load balancers of Services use.
	loadBalancerTag  = "kubernetes.io/role/elb"
	vpcAvailableWait = time.Minute
	defaultRouteCIDR = "0.0.0.0/0"
	nameTagKey       = "Name"
)

// EKSNetwork is the VPC of an EKS cluster with the subnets of its nodes.
type EKSNetwork struct {
	VPCID   string
	Subnets []EKSSubnet
}

// EKSSubnet is a public subnet in one availability zone.
type EKSSubnet struct {
	ID   string
	Zone string
}

// EnsureEKSNetwork creates the public VPC of an EKS cluster with an internet
// gateway, a default route and subnets in up to three zones. The resources
// are found by their Name tag, so running it again after an interruption
// completes the network instead of duplicating it. Existing subnets are kept,
// also those in zones that replaced rejected ones.
func (a *Account) EnsureEKSNetwork(ctx context.Context, name, region string) (EKSNetwork, error) {
	client := a.ec2In(region)
	available, err := availableZones(ctx, client, region)
	if err != nil {
		return EKSNetwork{}, err
	}
	vpcID, err := ensureVPC(ctx, client, name)
	if err != nil {
		return EKSNetwork{}, err
	}
	if err := ensureDefaultRoute(ctx, client, name, vpcID); err != nil {
		return EKSNetwork{}, err
	}
	existing, err := vpcSubnets(ctx, client, vpcID)
	if err != nil {
		return EKSNetwork{}, err
	}
	var existingZones []string
	for _, subnet := range existing {
		existingZones = append(existingZones, aws.ToString(subnet.AvailabilityZone))
	}
	network := EKSNetwork{VPCID: vpcID}
	for _, zone := range subnetZones(available, existingZones, eksZoneCount) {
		subnet, err := ensureSubnet(ctx, client, name, vpcID, zone, available)
		if err != nil {
			return EKSNetwork{}, err
		}
		network.Subnets = append(network.Subnets, subnet)
	}
	return network, nil
}

// DeleteEKSNetwork deletes the network of an EKS cluster, which must be gone
// already. Parts that don't exist are skipped.
func (a *Account) DeleteEKSNetwork(ctx context.Context, name, region string) error {
	client := a.ec2In(region)
	vpcID, err := findVPC(ctx, client, name)
	if err != nil {
		return err
	}
	if vpcID != "" {
		subnets, err := vpcSubnets(ctx, client, vpcID)
		if err != nil {
			return err
		}
		for _, subnet := range subnets {
			_, err := client.DeleteSubnet(ctx, &ec2.DeleteSubnetInput{SubnetId: subnet.SubnetId})
			if err != nil && !isNotFound(err) {
				return fmt.Errorf("deleting subnet %s: %w", aws.ToString(subnet.SubnetId), err)
			}
		}
	}
	gateway, err := findInternetGateway(ctx, client, name)
	if err != nil {
		return err
	}
	if gateway != nil {
		if err := deleteInternetGateway(ctx, client, *gateway); err != nil {
			return err
		}
	}
	if vpcID == "" {
		return nil
	}
	if _, err := client.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: aws.String(vpcID)}); err != nil && !isNotFound(err) {
		return fmt.Errorf("deleting VPC %s: %w", vpcID, err)
	}
	return nil
}

// availableZones returns the availability zones of a region, not its local
// zones.
func availableZones(ctx context.Context, client *ec2.Client, region string) ([]string, error) {
	out, err := client.DescribeAvailabilityZones(ctx, &ec2.DescribeAvailabilityZonesInput{
		Filters: []ec2types.Filter{
			{Name: aws.String("state"), Values: []string{"available"}},
			{Name: aws.String("zone-type"), Values: []string{"availability-zone"}},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("listing availability zones of %s: %w", region, err)
	}
	var zones []string
	for _, zone := range out.AvailabilityZones {
		zones = append(zones, aws.ToString(zone.ZoneName))
	}
	return zones, nil
}

// subnetZones returns the sorted zones of the subnets of a VPC: the zones of
// the existing subnets, filled up with the first available zones by name
// until there are count zones, or all zones if there are fewer.
func subnetZones(available, existing []string, count int) []string {
	zones := slices.Clone(existing)
	for _, zone := range slices.Sorted(slices.Values(available)) {
		if len(zones) >= count {
			break
		}
		if !slices.Contains(zones, zone) {
			zones = append(zones, zone)
		}
	}
	slices.Sort(zones)
	return zones
}

func ensureVPC(ctx context.Context, client *ec2.Client, name string) (string, error) {
	vpcID, err := findVPC(ctx, client, name)
	if err != nil {
		return "", err
	}
	if vpcID == "" {
		out, err := client.CreateVpc(ctx, &ec2.CreateVpcInput{
			CidrBlock:         aws.String(eksVPCCIDR),
			TagSpecifications: nameTagSpecification(ec2types.ResourceTypeVpc, name),
		})
		if err != nil {
			return "", fmt.Errorf("creating VPC %s: %w", name, err)
		}
		vpcID = aws.ToString(out.Vpc.VpcId)
		if err := ec2.NewVpcAvailableWaiter(client).Wait(ctx, &ec2.DescribeVpcsInput{VpcIds: []string{vpcID}}, vpcAvailableWait); err != nil {
			return "", fmt.Errorf("waiting for VPC %s: %w", vpcID, err)
		}
	}
	// Nodes and load balancers resolve the cluster endpoint and each other
	// by DNS name.
	for _, attribute := range []*ec2.ModifyVpcAttributeInput{
		{VpcId: aws.String(vpcID), EnableDnsSupport: &ec2types.AttributeBooleanValue{Value: aws.Bool(true)}},
		{VpcId: aws.String(vpcID), EnableDnsHostnames: &ec2types.AttributeBooleanValue{Value: aws.Bool(true)}},
	} {
		if _, err := client.ModifyVpcAttribute(ctx, attribute); err != nil {
			return "", fmt.Errorf("configuring DNS of VPC %s: %w", vpcID, err)
		}
	}
	return vpcID, nil
}

func findVPC(ctx context.Context, client *ec2.Client, name string) (string, error) {
	out, err := client.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{Filters: nameFilter(name)})
	if err != nil {
		return "", fmt.Errorf("finding VPC %s: %w", name, err)
	}
	if len(out.Vpcs) == 0 {
		return "", nil
	}
	return aws.ToString(out.Vpcs[0].VpcId), nil
}

// ensureDefaultRoute attaches an internet gateway to the VPC and routes all
// traffic of its main route table through it, so subnets need no association.
func ensureDefaultRoute(ctx context.Context, client *ec2.Client, name, vpcID string) error {
	gateway, err := findInternetGateway(ctx, client, name)
	if err != nil {
		return err
	}
	if gateway == nil {
		out, err := client.CreateInternetGateway(ctx, &ec2.CreateInternetGatewayInput{
			TagSpecifications: nameTagSpecification(ec2types.ResourceTypeInternetGateway, name),
		})
		if err != nil {
			return fmt.Errorf("creating internet gateway %s: %w", name, err)
		}
		gateway = out.InternetGateway
	}
	gatewayID := aws.ToString(gateway.InternetGatewayId)
	if !slices.ContainsFunc(gateway.Attachments, func(attachment ec2types.InternetGatewayAttachment) bool {
		return aws.ToString(attachment.VpcId) == vpcID
	}) {
		_, err := client.AttachInternetGateway(ctx, &ec2.AttachInternetGatewayInput{InternetGatewayId: aws.String(gatewayID), VpcId: aws.String(vpcID)})
		if err != nil {
			return fmt.Errorf("attaching internet gateway %s to VPC %s: %w", gatewayID, vpcID, err)
		}
	}

	tables, err := client.DescribeRouteTables(ctx, &ec2.DescribeRouteTablesInput{Filters: []ec2types.Filter{
		{Name: aws.String("vpc-id"), Values: []string{vpcID}},
		{Name: aws.String("association.main"), Values: []string{"true"}},
	}})
	if err != nil {
		return fmt.Errorf("finding main route table of VPC %s: %w", vpcID, err)
	}
	if len(tables.RouteTables) == 0 {
		return fmt.Errorf("VPC %s has no main route table", vpcID)
	}
	table := tables.RouteTables[0]
	tableID := aws.ToString(table.RouteTableId)
	if slices.ContainsFunc(table.Routes, func(r ec2types.Route) bool { return aws.ToString(r.DestinationCidrBlock) == defaultRouteCIDR }) {
		return nil
	}
	_, err = client.CreateRoute(ctx, &ec2.CreateRouteInput{
		RouteTableId:         aws.String(tableID),
		DestinationCidrBlock: aws.String(defaultRouteCIDR),
		GatewayId:            aws.String(gatewayID),
	})
	if err != nil {
		return fmt.Errorf("creating default route in route table %s: %w", tableID, err)
	}
	return nil
}

func findInternetGateway(ctx context.Context, client *ec2.Client, name string) (*ec2types.InternetGateway, error) {
	out, err := client.DescribeInternetGateways(ctx, &ec2.DescribeInternetGatewaysInput{Filters: nameFilter(name)})
	if err != nil {
		return nil, fmt.Errorf("finding internet gateway %s: %w", name, err)
	}
	if len(out.InternetGateways) == 0 {
		return nil, nil
	}
	return &out.InternetGateways[0], nil
}

// ensureSubnet returns the subnet of the VPC in zone, creating it if missing.
// available are all zones of the region, which fix the address range of each
// zone.
func ensureSubnet(ctx context.Context, client *ec2.Client, name, vpcID, zone string, available []string) (EKSSubnet, error) {
	subnets, err := vpcSubnets(ctx, client, vpcID)
	if err != nil {
		return EKSSubnet{}, err
	}
	var subnetID string
	for _, s := range subnets {
		if aws.ToString(s.AvailabilityZone) == zone {
			subnetID = aws.ToString(s.SubnetId)
		}
	}
	if subnetID == "" {
		out, err := client.CreateSubnet(ctx, &ec2.CreateSubnetInput{
			VpcId:             aws.String(vpcID),
			AvailabilityZone:  aws.String(zone),
			CidrBlock:         aws.String(subnetCIDR(available, zone)),
			TagSpecifications: nameTagSpecification(ec2types.ResourceTypeSubnet, name+"-"+zone),
		})
		if err != nil {
			return EKSSubnet{}, fmt.Errorf("creating subnet in %s: %w", zone, err)
		}
		subnetID = aws.ToString(out.Subnet.SubnetId)
	}
	_, err = client.ModifySubnetAttribute(ctx, &ec2.ModifySubnetAttributeInput{
		SubnetId:            aws.String(subnetID),
		MapPublicIpOnLaunch: &ec2types.AttributeBooleanValue{Value: aws.Bool(true)},
	})
	if err != nil {
		return EKSSubnet{}, fmt.Errorf("configuring subnet %s: %w", subnetID, err)
	}
	_, err = client.CreateTags(ctx, &ec2.CreateTagsInput{
		Resources: []string{subnetID},
		Tags:      []ec2types.Tag{{Key: aws.String(loadBalancerTag), Value: aws.String("1")}},
	})
	if err != nil {
		return EKSSubnet{}, fmt.Errorf("tagging subnet %s: %w", subnetID, err)
	}
	return EKSSubnet{ID: subnetID, Zone: zone}, nil
}

func vpcSubnets(ctx context.Context, client *ec2.Client, vpcID string) ([]ec2types.Subnet, error) {
	out, err := client.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{Filters: []ec2types.Filter{{Name: aws.String("vpc-id"), Values: []string{vpcID}}}})
	if err != nil {
		return nil, fmt.Errorf("listing subnets of VPC %s: %w", vpcID, err)
	}
	return out.Subnets, nil
}

// subnetCIDR returns the address range of the subnet in zone: one /20 of the
// eksVPCCIDR range (10.0.0.0/16, so up to 16 zones) per zone of the region, by
// the position of the zone in the sorted zone names.
func subnetCIDR(available []string, zone string) string {
	index := slices.Index(slices.Sorted(slices.Values(available)), zone)
	return fmt.Sprintf("10.0.%d.0/20", index*16)
}

func deleteInternetGateway(ctx context.Context, client *ec2.Client, gateway ec2types.InternetGateway) error {
	gatewayID := aws.ToString(gateway.InternetGatewayId)
	for _, attachment := range gateway.Attachments {
		_, err := client.DetachInternetGateway(ctx, &ec2.DetachInternetGatewayInput{InternetGatewayId: aws.String(gatewayID), VpcId: attachment.VpcId})
		if err != nil && !isNotFound(err) {
			return fmt.Errorf("detaching internet gateway %s: %w", gatewayID, err)
		}
	}
	if _, err := client.DeleteInternetGateway(ctx, &ec2.DeleteInternetGatewayInput{InternetGatewayId: aws.String(gatewayID)}); err != nil && !isNotFound(err) {
		return fmt.Errorf("deleting internet gateway %s: %w", gatewayID, err)
	}
	return nil
}

func nameFilter(name string) []ec2types.Filter {
	return []ec2types.Filter{{Name: aws.String("tag:" + nameTagKey), Values: []string{name}}}
}

func nameTagSpecification(resourceType ec2types.ResourceType, name string) []ec2types.TagSpecification {
	return []ec2types.TagSpecification{{ResourceType: resourceType, Tags: []ec2types.Tag{{Key: aws.String(nameTagKey), Value: aws.String(name)}}}}
}

// isNotFound reports whether an EC2 call failed because the resource does not
// exist.
func isNotFound(err error) bool {
	apiErr, ok := errors.AsType[smithy.APIError](err)
	return ok && strings.HasSuffix(apiErr.ErrorCode(), ".NotFound")
}
