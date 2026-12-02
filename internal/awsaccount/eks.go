package awsaccount

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"sigs.k8s.io/yaml"
)

const (
	eksCreateTimeout        = 30 * time.Minute
	eksDeleteTimeout        = 20 * time.Minute
	rolePropagationAttempts = 6
	rolePropagationDelay    = 10 * time.Second

	eksClusterAdminPolicyARN = "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy"
)

// EKSClusterParams configure an EKS cluster with Auto Mode.
type EKSClusterParams struct {
	Name   string
	Region string
	Roles  EKSRoleARNs
	// Network holds the subnets of the nodes. Subnets in zones EKS doesn't
	// support for the control plane are replaced by subnets in the VPC.
	Network EKSNetwork
}

// CreateEKSCluster creates an EKS cluster with Auto Mode and its built-in
// node pools, and waits until it is active. A cluster that exists already is
// waited for instead.
func (a *Account) CreateEKSCluster(ctx context.Context, p EKSClusterParams) error {
	client := a.eksIn(p.Region)
	cluster, err := describeEKSCluster(ctx, client, p.Name)
	if err != nil {
		return err
	}
	switch {
	case cluster == nil:
		if err := a.createEKSCluster(ctx, client, p); err != nil {
			return err
		}
	case cluster.Status == ekstypes.ClusterStatusDeleting || cluster.Status == ekstypes.ClusterStatusFailed:
		return fmt.Errorf("EKS cluster %s is %s", p.Name, strings.ToLower(string(cluster.Status)))
	}
	err = eks.NewClusterActiveWaiter(client).Wait(ctx, &eks.DescribeClusterInput{Name: aws.String(p.Name)}, eksCreateTimeout)
	if err != nil {
		return fmt.Errorf("waiting for EKS cluster %s: %w", p.Name, err)
	}
	return nil
}

// createEKSCluster starts the cluster. A zone the control plane doesn't
// support is replaced once, a role IAM hasn't propagated yet is retried for a
// while.
func (a *Account) createEKSCluster(ctx context.Context, client *eks.Client, p EKSClusterParams) error {
	subnets := p.Network.Subnets
	zonesReplaced := false
	for attempt := 1; ; attempt++ {
		_, err := client.CreateCluster(ctx, eksCreateInput(p, subnets))
		if err == nil {
			return nil
		}
		if zoneErr, ok := errors.AsType[*ekstypes.UnsupportedAvailabilityZoneException](err); ok && !zonesReplaced {
			zonesReplaced = true
			if subnets, err = a.replaceRejectedSubnets(ctx, p, subnets, zoneErr.ValidZones); err != nil {
				return err
			}
			continue
		}
		if isRolePropagationError(err, p.Roles.Cluster, p.Roles.Node) && attempt < rolePropagationAttempts {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(rolePropagationDelay):
			}
			continue
		}
		return fmt.Errorf("creating EKS cluster %s: %w", p.Name, err)
	}
}

func eksCreateInput(p EKSClusterParams, subnets []EKSSubnet) *eks.CreateClusterInput {
	var subnetIDs []string
	for _, subnet := range subnets {
		subnetIDs = append(subnetIDs, subnet.ID)
	}
	return &eks.CreateClusterInput{
		Name:    aws.String(p.Name),
		RoleArn: aws.String(p.Roles.Cluster),
		ResourcesVpcConfig: &ekstypes.VpcConfigRequest{
			SubnetIds:             subnetIDs,
			EndpointPublicAccess:  aws.Bool(true),
			EndpointPrivateAccess: aws.Bool(false),
		},
		AccessConfig: &ekstypes.CreateAccessConfigRequest{
			AuthenticationMode:                      ekstypes.AuthenticationModeApi,
			BootstrapClusterCreatorAdminPermissions: aws.Bool(true),
		},
		ComputeConfig: &ekstypes.ComputeConfigRequest{
			Enabled:     aws.Bool(true),
			NodePools:   []string{"general-purpose", "system"},
			NodeRoleArn: aws.String(p.Roles.Node),
		},
		KubernetesNetworkConfig: &ekstypes.KubernetesNetworkConfigRequest{
			ElasticLoadBalancing: &ekstypes.ElasticLoadBalancing{Enabled: aws.Bool(true)},
			IpFamily:             ekstypes.IpFamilyIpv4,
		},
		StorageConfig: &ekstypes.StorageConfigRequest{
			BlockStorage: &ekstypes.BlockStorage{Enabled: aws.Bool(true)},
		},
	}
}

// replaceRejectedSubnets swaps the subnets in zones the control plane doesn't
// support for subnets in validZones. The rejected subnets are deleted, as load
// balancers use every subnet tagged for them.
func (a *Account) replaceRejectedSubnets(ctx context.Context, p EKSClusterParams, subnets []EKSSubnet, validZones []string) ([]EKSSubnet, error) {
	client := a.ec2In(p.Region)
	available, err := availableZones(ctx, client, p.Region)
	if err != nil {
		return nil, err
	}
	kept, rejected, newZones := replaceRejectedZones(subnets, validZones, available)
	for _, zone := range newZones {
		subnet, err := ensureSubnet(ctx, client, p.Name, p.Network.VPCID, zone, available)
		if err != nil {
			return nil, err
		}
		kept = append(kept, subnet)
	}
	for _, subnet := range rejected {
		_, err := client.DeleteSubnet(ctx, &ec2.DeleteSubnetInput{SubnetId: aws.String(subnet.ID)})
		if err != nil && !isNotFound(err) {
			return nil, fmt.Errorf("deleting subnet %s in unsupported zone %s: %w", subnet.ID, subnet.Zone, err)
		}
	}
	return kept, nil
}

// replaceRejectedZones splits subnets into those in validZones and the
// rejected ones, and returns the zones for as many replacements as possible:
// the first available valid zones without a subnet.
func replaceRejectedZones(subnets []EKSSubnet, validZones, availableZones []string) (kept, rejected []EKSSubnet, newZones []string) {
	for _, subnet := range subnets {
		if slices.Contains(validZones, subnet.Zone) {
			kept = append(kept, subnet)
		} else {
			rejected = append(rejected, subnet)
		}
	}
	for _, zone := range slices.Sorted(slices.Values(availableZones)) {
		if len(newZones) == len(rejected) {
			break
		}
		if slices.Contains(validZones, zone) && !slices.ContainsFunc(kept, func(s EKSSubnet) bool { return s.Zone == zone }) {
			newZones = append(newZones, zone)
		}
	}
	return kept, rejected, newZones
}

// isRolePropagationError reports whether EKS rejected a role of the cluster.
// A role created moments ago can be rejected until IAM has propagated it.
func isRolePropagationError(err error, roleARNs ...string) bool {
	paramErr, ok := errors.AsType[*ekstypes.InvalidParameterException](err)
	if !ok {
		return false
	}
	return slices.ContainsFunc(roleARNs, func(arn string) bool { return strings.Contains(aws.ToString(paramErr.Message), arn) })
}

// GrantEKSAdminRole gives the role <account ID>-admin cluster admin access to
// the cluster, which the SAML login of the account uses, e.g. in the EKS
// console. Without it only the IAM user that created the cluster has access.
// It returns the ARN of the role, or "" if the account has no such role. The
// account is the one of the cluster role. Access entries are deleted with the
// cluster.
func (a *Account) GrantEKSAdminRole(ctx context.Context, p EKSClusterParams) (string, error) {
	roleName, err := eksAdminRole(p.Roles.Cluster)
	if err != nil {
		return "", err
	}
	out, err := a.iam.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String(roleName)})
	if _, ok := errors.AsType[*iamtypes.NoSuchEntityException](err); ok {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("getting role %s: %w", roleName, err)
	}
	roleARN := aws.ToString(out.Role.Arn)

	client := a.eksIn(p.Region)
	_, err = client.CreateAccessEntry(ctx, &eks.CreateAccessEntryInput{
		ClusterName:  aws.String(p.Name),
		PrincipalArn: aws.String(roleARN),
	})
	if _, ok := errors.AsType[*ekstypes.ResourceInUseException](err); err != nil && !ok {
		return "", fmt.Errorf("creating access entry of role %s in EKS cluster %s: %w", roleName, p.Name, err)
	}
	_, err = client.AssociateAccessPolicy(ctx, &eks.AssociateAccessPolicyInput{
		ClusterName:  aws.String(p.Name),
		PrincipalArn: aws.String(roleARN),
		PolicyArn:    aws.String(eksClusterAdminPolicyARN),
		AccessScope:  &ekstypes.AccessScope{Type: ekstypes.AccessScopeTypeCluster},
	})
	if err != nil {
		return "", fmt.Errorf("granting role %s admin access to EKS cluster %s: %w", roleName, p.Name, err)
	}
	return roleARN, nil
}

// eksAdminRole returns the name of the role <account ID>-admin in the
// account of an IAM role ARN.
func eksAdminRole(roleARN string) (string, error) {
	parsed, err := arn.Parse(roleARN)
	if err != nil {
		return "", fmt.Errorf("parsing role ARN %q: %w", roleARN, err)
	}
	return parsed.AccountID + "-admin", nil
}

// EKSKubeconfig returns a kubeconfig that reaches the cluster with the AWS
// credentials of the aws CLI.
func (a *Account) EKSKubeconfig(ctx context.Context, name, region string) ([]byte, error) {
	cluster, err := describeEKSCluster(ctx, a.eksIn(region), name)
	if err != nil {
		return nil, err
	}
	if cluster == nil {
		return nil, fmt.Errorf("EKS cluster %s does not exist", name)
	}
	if cluster.Endpoint == nil || cluster.CertificateAuthority == nil {
		return nil, fmt.Errorf("EKS cluster %s has no endpoint yet, it is %s", name, strings.ToLower(string(cluster.Status)))
	}
	return eksKubeconfig(name, region, aws.ToString(cluster.Endpoint), aws.ToString(cluster.CertificateAuthority.Data))
}

// eksKubeconfig returns a kubeconfig whose context, cluster and user carry
// the name of the cluster. The region is passed to the aws CLI, so the token
// is for the region of the cluster whatever the environment says, and its
// output is JSON whatever the output setting of the aws CLI says.
func eksKubeconfig(name, region, endpoint, certificateAuthorityData string) ([]byte, error) {
	kubeconfig := map[string]any{
		"apiVersion": "v1",
		"kind":       "Config",
		"clusters": []any{map[string]any{
			"name": name,
			"cluster": map[string]any{
				"server":                     endpoint,
				"certificate-authority-data": certificateAuthorityData,
			},
		}},
		"contexts": []any{map[string]any{
			"name":    name,
			"context": map[string]any{"cluster": name, "user": name},
		}},
		"current-context": name,
		"users": []any{map[string]any{
			"name": name,
			"user": map[string]any{"exec": map[string]any{
				"apiVersion":      "client.authentication.k8s.io/v1beta1",
				"command":         "aws",
				"args":            []string{"eks", "get-token", "--cluster-name", name, "--region", region, "--output", "json"},
				"interactiveMode": "Never",
			}},
		}},
	}
	out, err := yaml.Marshal(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("rendering kubeconfig of EKS cluster %s: %w", name, err)
	}
	return out, nil
}

// DeleteEKSCluster deletes an EKS cluster, also one that is still being
// created, and waits until it is gone. A cluster that doesn't exist is
// skipped.
func (a *Account) DeleteEKSCluster(ctx context.Context, name, region string) error {
	client := a.eksIn(region)
	cluster, err := describeEKSCluster(ctx, client, name)
	if err != nil || cluster == nil {
		return err
	}
	if cluster.Status != ekstypes.ClusterStatusDeleting {
		_, err := client.DeleteCluster(ctx, &eks.DeleteClusterInput{Name: aws.String(name)})
		if _, ok := errors.AsType[*ekstypes.ResourceNotFoundException](err); ok {
			return nil
		}
		if err != nil {
			return fmt.Errorf("deleting EKS cluster %s: %w", name, err)
		}
	}
	err = eks.NewClusterDeletedWaiter(client).Wait(ctx, &eks.DescribeClusterInput{Name: aws.String(name)}, eksDeleteTimeout)
	if err != nil {
		return fmt.Errorf("waiting for deletion of EKS cluster %s: %w", name, err)
	}
	return nil
}

// describeEKSCluster returns the cluster, or nil if it doesn't exist.
func describeEKSCluster(ctx context.Context, client *eks.Client, name string) (*ekstypes.Cluster, error) {
	out, err := client.DescribeCluster(ctx, &eks.DescribeClusterInput{Name: aws.String(name)})
	if _, ok := errors.AsType[*ekstypes.ResourceNotFoundException](err); ok {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("describing EKS cluster %s: %w", name, err)
	}
	return out.Cluster, nil
}
