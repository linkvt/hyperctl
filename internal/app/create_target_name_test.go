package app

import "testing"

// TestFirstFreeName expects the default name of a cluster, and for a further
// cluster of the same platform and distribution the first free numbered name,
// which a prompt offers.
func TestFirstFreeName(t *testing.T) {
	taken := func(names ...string) clusterList {
		var clusters clusterList
		for _, name := range names {
			clusters = append(clusters, storedCluster{clusterRef: managementCluster(name)})
		}
		return clusters
	}
	tests := map[string]struct {
		clusters clusterList
		want     string
	}{
		"none taken":         {want: "tester-ocp"},
		"default taken":      {clusters: taken("tester-ocp"), want: "tester-ocp-2"},
		"two taken":          {clusters: taken("tester-ocp", "tester-ocp-2"), want: "tester-ocp-3"},
		"first number free":  {clusters: taken("tester-ocp", "tester-ocp-3"), want: "tester-ocp-2"},
		"other distribution": {clusters: taken("tester-eks"), want: "tester-ocp"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := firstFreeName(tc.clusters, "tester-ocp"); got != tc.want {
				t.Errorf("first free name: got %q, want %q", got, tc.want)
			}
		})
	}
}
