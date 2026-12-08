package azureaccount

import (
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
)

func TestPublicDNSZone(t *testing.T) {
	zone := func(id, name string, zoneType *armdns.ZoneType) *armdns.Zone {
		return &armdns.Zone{ID: &id, Name: &name, Properties: &armdns.ZoneProperties{ZoneType: zoneType}}
	}
	const id = "/subscriptions/sub/resourceGroups/dns-group/providers/Microsoft.Network/dnszones/Example.com"
	tests := map[string]struct {
		zone      *armdns.Zone
		want      DNSZone
		wantFound bool
	}{
		"public zone":         {zone: zone(id, "Example.com", new(armdns.ZoneTypePublic)), want: DNSZone{Name: "example.com", ResourceGroup: "dns-group"}, wantFound: true},
		"unset type":          {zone: zone(id, "Example.com", nil), want: DNSZone{Name: "example.com", ResourceGroup: "dns-group"}, wantFound: true},
		"private zone":        {zone: zone(id, "Example.com", new(armdns.ZoneTypePrivate))},
		"invalid ID":          {zone: zone("example.com", "example.com", nil)},
		"zone without a name": {zone: &armdns.Zone{ID: new(id)}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, found := publicDNSZone(tc.zone)
			if got != tc.want || found != tc.wantFound {
				t.Errorf("got %+v, %v, want %+v, %v", got, found, tc.want, tc.wantFound)
			}
		})
	}
}
