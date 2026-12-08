package awsaccount

import (
	"reflect"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
)

func TestSelectClusterZones(t *testing.T) {
	zone := func(id, name string, private bool) r53types.HostedZone {
		return r53types.HostedZone{Id: aws.String(id), Name: aws.String(name), Config: &r53types.HostedZoneConfig{PrivateZone: private}}
	}
	zones := []r53types.HostedZone{
		zone("base", "example.com.", false),
		zone("private-base", "example.com.", true),
		zone("public", "mgmt.example.com.", false),
		zone("private", "mgmt.example.com.", true),
		zone("local", "mgmt.hypershift.local.", true),
		zone("other-public", "mgmt-workload.example.com.", false),
		zone("other-private", "mgmt-workload.example.com.", true),
		zone("other-local", "mgmt-workload.hypershift.local.", true),
		{Id: aws.String("no-config"), Name: aws.String("mgmt.example.com.")},
	}

	got := selectClusterZones(zones, "example.com", "mgmt")

	want := clusterDNS{
		publicZoneID: "base",
		publicZones:  []r53types.HostedZone{zones[2], zones[8]},
		privateZones: []r53types.HostedZone{zones[3], zones[4]},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// TestSelectClusterZonesIgnoresCaseOfName expects a cluster name of an
// earlier version that is not lowercase to select the zones Route53 stores,
// which are in lowercase.
func TestSelectClusterZonesIgnoresCaseOfName(t *testing.T) {
	zone := r53types.HostedZone{Id: aws.String("public"), Name: aws.String("mgmt.example.com."), Config: &r53types.HostedZoneConfig{}}
	zones := []r53types.HostedZone{{Id: aws.String("base"), Name: aws.String("example.com."), Config: &r53types.HostedZoneConfig{}}, zone}

	got := selectClusterZones(zones, "example.com", "Mgmt")

	want := clusterDNS{publicZoneID: "base", publicZones: []r53types.HostedZone{zone}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestNormalizeDomain(t *testing.T) {
	tests := map[string]struct {
		domain string
		want   string
	}{
		"lowercase":                   {domain: "example.com", want: "example.com"},
		"trailing dot":                {domain: "example.com.", want: "example.com"},
		"uppercase":                   {domain: "EXAMPLE.COM", want: "example.com"},
		"uppercase with trailing dot": {domain: "Mgmt.Example.COM.", want: "mgmt.example.com"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := normalizeDomain(tc.domain); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPublicZoneNames(t *testing.T) {
	zone := func(name string, private bool) r53types.HostedZone {
		return r53types.HostedZone{Name: aws.String(name), Config: &r53types.HostedZoneConfig{PrivateZone: private}}
	}
	zones := []r53types.HostedZone{
		zone("b.example.com.", false),
		zone("local.", true),
		zone("A.example.com.", false),
		zone("b.example.com.", false),
		{Name: aws.String("no-config.example.com.")},
	}

	got := publicZoneNames(zones)

	want := []string{"a.example.com", "b.example.com", "no-config.example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestPublicZoneID(t *testing.T) {
	zone := func(id, name string, private bool) r53types.HostedZone {
		return r53types.HostedZone{Id: aws.String(id), Name: aws.String(name), Config: &r53types.HostedZoneConfig{PrivateZone: private}}
	}
	tests := map[string]struct {
		zones []r53types.HostedZone
		want  string
	}{
		"public zone":          {zones: []r53types.HostedZone{zone("sub", "mgmt.example.com.", false), zone("base", "example.com.", false)}, want: "base"},
		"private zone ignored": {zones: []r53types.HostedZone{zone("private", "example.com.", true)}},
		"private zone before":  {zones: []r53types.HostedZone{zone("private", "example.com.", true), zone("base", "example.com.", false)}, want: "base"},
		"sub zone ignored":     {zones: []r53types.HostedZone{zone("sub", "mgmt.example.com.", false)}},
		"no zones":             {},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := publicZoneID(tc.zones, "example.com"); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWithShortNegativeCaching(t *testing.T) {
	tests := map[string]struct {
		soa     string
		want    string
		wantErr bool
	}{
		"Route53 default":  {soa: "ns-1.awsdns-01.org. awsdns-hostmaster.amazon.com. 1 7200 900 1209600 86400", want: "ns-1.awsdns-01.org. awsdns-hostmaster.amazon.com. 1 7200 900 1209600 60"},
		"already short":    {soa: "ns-1.awsdns-01.org. awsdns-hostmaster.amazon.com. 7 7200 900 1209600 60", want: "ns-1.awsdns-01.org. awsdns-hostmaster.amazon.com. 7 7200 900 1209600 60"},
		"extra whitespace": {soa: " ns-1.awsdns-01.org.  awsdns-hostmaster.amazon.com. 1 7200 900 1209600 86400 ", want: "ns-1.awsdns-01.org. awsdns-hostmaster.amazon.com. 1 7200 900 1209600 60"},
		"missing field":    {soa: "ns-1.awsdns-01.org. awsdns-hostmaster.amazon.com. 1 7200 900 1209600", wantErr: true},
		"empty":            {wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := withShortNegativeCaching(tc.soa)

			if (err != nil) != tc.wantErr {
				t.Fatalf("got error %v, want error %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSelectClusterRecords(t *testing.T) {
	record := func(name string, recordType r53types.RRType) r53types.ResourceRecordSet {
		return r53types.ResourceRecordSet{Name: aws.String(name), Type: recordType}
	}
	records := []r53types.ResourceRecordSet{
		record("example.com.", r53types.RRTypeNs),
		record("api.mgmt.example.com.", r53types.RRTypeA),
		record(`\052.apps.mgmt.example.com.`, r53types.RRTypeA),
		record("mgmt.example.com.", r53types.RRTypeNs),
		record("mgmt.example.com.", r53types.RRTypeA),
		record("mgmt-workload.example.com.", r53types.RRTypeNs),
		record("api.mgmt-workload.example.com.", r53types.RRTypeA),
		record(`\052.apps.mgmt-workload.example.com.`, r53types.RRTypeA),
		record("sub.mgmt.example.com.", r53types.RRTypeNs),
	}

	got := selectClusterRecords(records, "example.com", "mgmt")

	want := []r53types.ResourceRecordSet{records[1], records[2], records[3]}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
