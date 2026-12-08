package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// detectBaseDomain sets the base domain to the only candidate of the run. With
// several candidates it returns them, preselecting the first, for the caller
// to choose from.
func detectBaseDomain(ctx context.Context, p progress, run platformCreate, opts *createOptions) ([]string, error) {
	var zones []string
	err := p.wait(ctx, "Looking for the public DNS zone of the base domain", func(ctx context.Context) error {
		var err error
		zones, err = run.baseDomains(ctx)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("%w, pass --base-domain instead", err)
	}
	switch len(zones) {
	case 0:
		return nil, errors.New("no public DNS zone found, create one or pass --base-domain")
	case 1:
		opts.BaseDomain = zones[0]
		p.done("Base domain %s, the only public DNS zone of the account", zones[0])
		return nil, nil
	}
	opts.BaseDomain = zones[0]
	return zones, nil
}

// topLevelZones returns the zones that are no subdomain of another zone in the
// list, sorted and without duplicates. The zones below them are what clusters create for themselves,
// only the others are candidates for a base domain.
func topLevelZones(zones []string) []string {
	var top []string
	for _, zone := range zones {
		if _, found := parentZone(zones, zone); !found {
			top = append(top, zone)
		}
	}
	slices.Sort(top)
	return slices.Compact(top)
}

// parentZone returns the longest zone in the list that name is a subdomain of.
func parentZone(zones []string, name string) (string, bool) {
	var parent string
	for _, zone := range zones {
		if strings.HasSuffix(name, "."+zone) && len(zone) > len(parent) {
			parent = zone
		}
	}
	return parent, parent != ""
}
