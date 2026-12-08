package awsaccount

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/google/uuid"
)

const (
	// delegationTTL is the TTL in seconds of the NS record that delegates a
	// zone.
	delegationTTL = 300
	// negativeCachingSeconds is the minimum field of the SOA record of the
	// zones hyperctl creates. Resolvers cache a missing record for the
	// smaller of it and the SOA TTL, Route53 defaults to 15 minutes, which
	// delays the lookup of a record that is created shortly after it was
	// queried.
	negativeCachingSeconds = 60
)

// clusterDNS are the DNS entries of a cluster: records in the public zone of
// the base domain, the public hosted zones of the cluster and its private
// hosted zones.
type clusterDNS struct {
	publicZoneID string
	records      []r53types.ResourceRecordSet
	publicZones  []r53types.HostedZone
	privateZones []r53types.HostedZone
}

// ClusterDNS describes the DNS entries the installer, HyperShift or
// EnsureDNSZone create for a cluster with the given name.
func (a *Account) ClusterDNS(ctx context.Context, baseDomain, name string) ([]string, error) {
	dns, err := a.findClusterDNS(ctx, baseDomain, name)
	if err != nil {
		return nil, err
	}
	var entries []string
	for _, r := range dns.records {
		entries = append(entries, fmt.Sprintf("record %s %s", r.Type, decodeRecordName(aws.ToString(r.Name))))
	}
	for _, z := range dns.publicZones {
		entries = append(entries, "public hosted zone "+aws.ToString(z.Name))
	}
	for _, z := range dns.privateZones {
		entries = append(entries, "private hosted zone "+aws.ToString(z.Name))
	}
	return entries, nil
}

// DeleteClusterDNS deletes the DNS entries of a cluster with the given name.
func (a *Account) DeleteClusterDNS(ctx context.Context, baseDomain, name string) error {
	dns, err := a.findClusterDNS(ctx, baseDomain, name)
	if err != nil {
		return err
	}
	if err := a.deleteRecords(ctx, dns.publicZoneID, dns.records); err != nil {
		return err
	}
	for _, z := range slices.Concat(dns.publicZones, dns.privateZones) {
		if err := a.deleteHostedZone(ctx, aws.ToString(z.Id)); err != nil {
			return err
		}
	}
	return nil
}

// EnsureDNSZone creates the public hosted zone unless it exists, shortens the
// negative caching of its records and delegates it from the public zone of
// the base domain with an NS record. A trailing dot and the case of the names
// are ignored.
func (a *Account) EnsureDNSZone(ctx context.Context, baseDomain, zone string) error {
	baseDomain = normalizeDomain(baseDomain)
	zone = normalizeDomain(zone)
	zones, err := a.hostedZones(ctx)
	if err != nil {
		return err
	}
	baseZoneID := publicZoneID(zones, baseDomain)
	if baseZoneID == "" {
		return fmt.Errorf("no public hosted zone for base domain %s", baseDomain)
	}
	zoneID := publicZoneID(zones, zone)
	if zoneID == "" {
		out, err := a.route53.CreateHostedZone(ctx, &route53.CreateHostedZoneInput{
			Name:            aws.String(zone),
			CallerReference: aws.String(uuid.NewString()),
		})
		if err != nil {
			return fmt.Errorf("creating hosted zone %s: %w", zone, err)
		}
		zoneID = aws.ToString(out.HostedZone.Id)
	}
	if err := a.ensureShortNegativeCaching(ctx, zoneID, zone); err != nil {
		return err
	}

	out, err := a.route53.GetHostedZone(ctx, &route53.GetHostedZoneInput{Id: aws.String(zoneID)})
	if err != nil {
		return fmt.Errorf("getting hosted zone %s: %w", zone, err)
	}
	var nameServers []r53types.ResourceRecord
	for _, server := range out.DelegationSet.NameServers {
		nameServers = append(nameServers, r53types.ResourceRecord{Value: aws.String(server)})
	}
	_, err = a.route53.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
		HostedZoneId: aws.String(baseZoneID),
		ChangeBatch: &r53types.ChangeBatch{Changes: []r53types.Change{{
			Action: r53types.ChangeActionUpsert,
			ResourceRecordSet: &r53types.ResourceRecordSet{
				Name:            aws.String(zone),
				Type:            r53types.RRTypeNs,
				TTL:             aws.Int64(delegationTTL),
				ResourceRecords: nameServers,
			},
		}}},
	})
	if err != nil {
		return fmt.Errorf("delegating hosted zone %s from %s: %w", zone, baseDomain, err)
	}
	return nil
}

// normalizeDomain returns the domain name without trailing dot and in
// lowercase, as Route53 stores it.
func normalizeDomain(name string) string {
	return strings.ToLower(strings.TrimSuffix(name, "."))
}

// publicZoneID returns the ID of the public zone with the given name, or "".
func publicZoneID(zones []r53types.HostedZone, name string) string {
	for _, z := range zones {
		if (z.Config == nil || !z.Config.PrivateZone) && aws.ToString(z.Name) == name+"." {
			return aws.ToString(z.Id)
		}
	}
	return ""
}

// ensureShortNegativeCaching sets the minimum field of the SOA record of the
// zone to negativeCachingSeconds, keeping the other fields and the TTL.
func (a *Account) ensureShortNegativeCaching(ctx context.Context, zoneID, zone string) error {
	out, err := a.route53.ListResourceRecordSets(ctx, &route53.ListResourceRecordSetsInput{
		HostedZoneId:    aws.String(zoneID),
		StartRecordName: aws.String(zone),
		StartRecordType: r53types.RRTypeSoa,
		MaxItems:        aws.Int32(1),
	})
	if err != nil {
		return fmt.Errorf("getting SOA record of hosted zone %s: %w", zone, err)
	}
	if len(out.ResourceRecordSets) == 0 || out.ResourceRecordSets[0].Type != r53types.RRTypeSoa || len(out.ResourceRecordSets[0].ResourceRecords) != 1 {
		return fmt.Errorf("hosted zone %s has no SOA record", zone)
	}
	soa := out.ResourceRecordSets[0]
	value, err := withShortNegativeCaching(aws.ToString(soa.ResourceRecords[0].Value))
	if err != nil {
		return fmt.Errorf("hosted zone %s: %w", zone, err)
	}
	soa.ResourceRecords[0].Value = aws.String(value)
	_, err = a.route53.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
		HostedZoneId: aws.String(zoneID),
		ChangeBatch: &r53types.ChangeBatch{Changes: []r53types.Change{{
			Action:            r53types.ChangeActionUpsert,
			ResourceRecordSet: &soa,
		}}},
	})
	if err != nil {
		return fmt.Errorf("shortening negative caching of hosted zone %s: %w", zone, err)
	}
	return nil
}

// withShortNegativeCaching returns the value of an SOA record with its last
// field, the minimum, set to negativeCachingSeconds.
func withShortNegativeCaching(soa string) (string, error) {
	fields := strings.Fields(soa)
	if len(fields) != 7 {
		return "", fmt.Errorf("SOA record %q does not have 7 fields", soa)
	}
	fields[6] = strconv.Itoa(negativeCachingSeconds)
	return strings.Join(fields, " "), nil
}

func (a *Account) findClusterDNS(ctx context.Context, baseDomain, name string) (clusterDNS, error) {
	baseDomain = normalizeDomain(baseDomain)
	zones, err := a.hostedZones(ctx)
	if err != nil {
		return clusterDNS{}, err
	}
	dns := selectClusterZones(zones, baseDomain, name)
	if dns.publicZoneID == "" {
		return dns, fmt.Errorf("no public hosted zone for base domain %s", baseDomain)
	}

	records, err := a.records(ctx, dns.publicZoneID)
	if err != nil {
		return dns, err
	}
	dns.records = selectClusterRecords(records, baseDomain, name)
	return dns, nil
}

// selectClusterZones returns the public zone of the base domain and the zones
// of the cluster. The cluster's private zones and its public zone can have
// the same name, they are told apart by their PrivateZone setting. Route53
// stores names in lowercase, so the cluster name is compared in lowercase.
func selectClusterZones(zones []r53types.HostedZone, baseDomain, name string) clusterDNS {
	var dns clusterDNS
	name = strings.ToLower(name)
	clusterZoneName := name + "." + baseDomain + "."
	privateZoneNames := []string{
		clusterZoneName,
		name + ".hypershift.local.",
	}
	for _, z := range zones {
		zoneName := aws.ToString(z.Name)
		private := z.Config != nil && z.Config.PrivateZone
		switch {
		case !private && zoneName == baseDomain+".":
			dns.publicZoneID = aws.ToString(z.Id)
		case !private && zoneName == clusterZoneName:
			dns.publicZones = append(dns.publicZones, z)
		case private && slices.Contains(privateZoneNames, zoneName):
			dns.privateZones = append(dns.privateZones, z)
		}
	}
	return dns
}

// selectClusterRecords returns the records of the cluster in the zone of the
// base domain: the endpoints and the delegation of its public zone.
func selectClusterRecords(records []r53types.ResourceRecordSet, baseDomain, name string) []r53types.ResourceRecordSet {
	name = strings.ToLower(name)
	endpointNames := []string{
		"api." + name + "." + baseDomain + ".",
		"*.apps." + name + "." + baseDomain + ".",
	}
	delegationName := name + "." + baseDomain + "."
	var selected []r53types.ResourceRecordSet
	for _, r := range records {
		recordName := decodeRecordName(aws.ToString(r.Name))
		if slices.Contains(endpointNames, recordName) || (r.Type == r53types.RRTypeNs && recordName == delegationName) {
			selected = append(selected, r)
		}
	}
	return selected
}

// PublicZones returns the names of the public hosted zones, sorted and
// without trailing dot.
func (a *Account) PublicZones(ctx context.Context) ([]string, error) {
	zones, err := a.hostedZones(ctx)
	if err != nil {
		return nil, err
	}
	return publicZoneNames(zones), nil
}

func publicZoneNames(zones []r53types.HostedZone) []string {
	var names []string
	for _, z := range zones {
		if z.Config == nil || !z.Config.PrivateZone {
			names = append(names, normalizeDomain(aws.ToString(z.Name)))
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func (a *Account) hostedZones(ctx context.Context) ([]r53types.HostedZone, error) {
	var zones []r53types.HostedZone
	pages := route53.NewListHostedZonesPaginator(a.route53, &route53.ListHostedZonesInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing hosted zones: %w", err)
		}
		zones = append(zones, page.HostedZones...)
	}
	return zones, nil
}

func (a *Account) records(ctx context.Context, zoneID string) ([]r53types.ResourceRecordSet, error) {
	var records []r53types.ResourceRecordSet
	pages := route53.NewListResourceRecordSetsPaginator(a.route53, &route53.ListResourceRecordSetsInput{HostedZoneId: aws.String(zoneID)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing records of hosted zone %s: %w", zoneID, err)
		}
		records = append(records, page.ResourceRecordSets...)
	}
	return records, nil
}

func (a *Account) deleteRecords(ctx context.Context, zoneID string, records []r53types.ResourceRecordSet) error {
	if len(records) == 0 {
		return nil
	}
	var changes []r53types.Change
	for _, r := range records {
		changes = append(changes, r53types.Change{Action: r53types.ChangeActionDelete, ResourceRecordSet: &r})
	}
	_, err := a.route53.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
		HostedZoneId: aws.String(zoneID),
		ChangeBatch:  &r53types.ChangeBatch{Changes: changes},
	})
	if err != nil {
		return fmt.Errorf("deleting records in hosted zone %s: %w", zoneID, err)
	}
	return nil
}

// deleteHostedZone deletes a hosted zone, which requires deleting all its
// records except the NS and SOA records of the zone apex first.
func (a *Account) deleteHostedZone(ctx context.Context, zoneID string) error {
	records, err := a.records(ctx, zoneID)
	if err != nil {
		return err
	}
	records = slices.DeleteFunc(records, func(r r53types.ResourceRecordSet) bool {
		return r.Type == r53types.RRTypeNs || r.Type == r53types.RRTypeSoa
	})
	if err := a.deleteRecords(ctx, zoneID, records); err != nil {
		return err
	}
	_, err = a.route53.DeleteHostedZone(ctx, &route53.DeleteHostedZoneInput{Id: aws.String(zoneID)})
	var notFound *r53types.NoSuchHostedZone
	if err != nil && !errors.As(err, &notFound) {
		return fmt.Errorf("deleting hosted zone %s: %w", zoneID, err)
	}
	return nil
}

// decodeRecordName decodes the octal escape Route53 uses for "*".
func decodeRecordName(name string) string {
	return strings.ReplaceAll(name, `\052`, "*")
}
