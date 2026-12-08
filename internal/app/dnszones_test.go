package app

import (
	"slices"
	"testing"
)

func TestTopLevelZones(t *testing.T) {
	tests := map[string]struct {
		zones []string
		want  []string
	}{
		"no zones": {},
		"one zone": {
			zones: []string{"example.com"},
			want:  []string{"example.com"},
		},
		"subdomain zones are dropped": {
			zones: []string{"user-eks.example.com", "example.com", "a.user-eks.example.com"},
			want:  []string{"example.com"},
		},
		"unrelated zones are sorted": {
			zones: []string{"b.example.org", "a.example.com"},
			want:  []string{"a.example.com", "b.example.org"},
		},
		"duplicates are dropped": {
			zones: []string{"example.com", "example.com"},
			want:  []string{"example.com"},
		},
		"a suffix without a dot is no parent": {
			zones: []string{"example.com", "myexample.com"},
			want:  []string{"example.com", "myexample.com"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := topLevelZones(tc.zones); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParentZone(t *testing.T) {
	tests := map[string]struct {
		zones     []string
		name      string
		want      string
		wantFound bool
	}{
		"parent":                {zones: []string{"example.com"}, name: "user.example.com", want: "example.com", wantFound: true},
		"nearest parent":        {zones: []string{"example.com", "azure.example.com"}, name: "user.azure.example.com", want: "azure.example.com", wantFound: true},
		"the zone is no parent": {zones: []string{"example.com"}, name: "example.com"},
		"no parent":             {zones: []string{"example.org"}, name: "user.example.com"},
		"suffix without a dot":  {zones: []string{"ample.com"}, name: "example.com"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, found := parentZone(tc.zones, tc.name)
			if got != tc.want || found != tc.wantFound {
				t.Errorf("got %q, %v, want %q, %v", got, found, tc.want, tc.wantFound)
			}
		})
	}
}
