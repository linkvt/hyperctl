package awsaccount

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

// FirstZone returns the first available availability zone of a region, the
// zone hypershift uses for hosted clusters without explicit zones.
func (a *Account) FirstZone(ctx context.Context, region string) (string, error) {
	zones, err := a.Zones(ctx, region, 1)
	if err != nil {
		return "", err
	}
	return zones[0], nil
}

// Zones returns the first n available availability zones of a region.
func (a *Account) Zones(ctx context.Context, region string, n int) ([]string, error) {
	out, err := a.ec2.DescribeAvailabilityZones(ctx, &ec2.DescribeAvailabilityZonesInput{
		Filters: []ec2types.Filter{{Name: aws.String("state"), Values: []string{"available"}}},
	}, func(o *ec2.Options) { o.Region = region })
	if err != nil {
		return nil, fmt.Errorf("listing availability zones of %s: %w", region, err)
	}
	if len(out.AvailabilityZones) < n {
		return nil, fmt.Errorf("%s has %d available availability zones, need %d", region, len(out.AvailabilityZones), n)
	}
	zones := make([]string, n)
	for i := range zones {
		zones[i] = aws.ToString(out.AvailabilityZones[i].ZoneName)
	}
	return zones, nil
}
