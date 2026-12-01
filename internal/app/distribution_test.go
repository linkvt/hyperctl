package app

import "testing"

// Records of earlier versions lack the distribution, it is the one every
// earlier create made.
func TestClusterRecordDistribution(t *testing.T) {
	tests := map[string]struct {
		record clusterRecord
		want   string
	}{
		"recorded":          {clusterRecord{Platform: platformAWS, Distribution: distributionEKS}, distributionEKS},
		"recorded on Azure": {clusterRecord{Platform: platformAzure, Distribution: distributionOpenShift}, distributionOpenShift},
		"AWS without it":    {clusterRecord{Platform: platformAWS}, distributionOpenShift},
		"Azure without it":  {clusterRecord{Platform: platformAzure}, distributionAKS},
		"no platform":       {clusterRecord{}, distributionOpenShift},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tc.record.distribution(); got != tc.want {
				t.Errorf("distribution: got %q, want %q", got, tc.want)
			}
		})
	}
}
