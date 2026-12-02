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

// Records of earlier versions lack the platform, it is the one every earlier
// create made.
func TestClusterRecordPlatform(t *testing.T) {
	tests := map[string]struct {
		record clusterRecord
		want   string
	}{
		"AWS":           {clusterRecord{Platform: platformAWS}, platformAWS},
		"Azure":         {clusterRecord{Platform: platformAzure}, platformAzure},
		"no platform":   {clusterRecord{}, platformAWS},
		"EKS":           {clusterRecord{Platform: platformAWS, Distribution: distributionEKS}, platformAWS},
		"hosted record": {clusterRecord{Platform: platformAWS, InfraID: "workload-abcde"}, platformAWS},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tc.record.platform(); got != tc.want {
				t.Errorf("platform: got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClusterRecordCreateFlags(t *testing.T) {
	tests := map[string]struct {
		record clusterRecord
		want   string
	}{
		"OpenShift":                {clusterRecord{Platform: platformAWS, Distribution: distributionOpenShift}, "--distribution openshift --platform aws"},
		"OpenShift of earlier one": {clusterRecord{}, "--distribution openshift --platform aws"},
		"EKS":                      {clusterRecord{Platform: platformAWS, Distribution: distributionEKS}, "--distribution eks"},
		"AKS":                      {clusterRecord{Platform: platformAzure, Distribution: distributionAKS}, "--distribution aks"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tc.record.createFlags(); got != tc.want {
				t.Errorf("createFlags: got %q, want %q", got, tc.want)
			}
		})
	}
}
