package awsaccount

import (
	"context"
	"fmt"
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

// Zones returns the first n available availability zones of a region, not its
// local zones.
func (a *Account) Zones(ctx context.Context, region string, n int) ([]string, error) {
	zones, err := availableZones(ctx, a.ec2In(region), region)
	if err != nil {
		return nil, err
	}
	if len(zones) < n {
		return nil, fmt.Errorf("%s has %d available availability zones, need %d", region, len(zones), n)
	}
	return zones[:n], nil
}
