package app

import "testing"

// A cluster's default name names its distribution, and adds the platform only
// when the distribution runs on more than one platform, so that it stays short
// as long as the distribution identifies the cluster of a user.
func TestPlatformDistributionDefaultClusterName(t *testing.T) {
	single := []platformDistribution{
		{platformAWS, distributionOpenShift},
		{platformAWS, distributionEKS},
		{platformAzure, distributionAKS},
	}
	shared := append(single, platformDistribution{platformAzure, distributionOpenShift})
	tests := map[string]struct {
		combinations []platformDistribution
		combination  platformDistribution
		want         string
	}{
		"OpenShift": {combinations: single, combination: platformDistribution{platformAWS, distributionOpenShift}, want: "tester-ocp"},
		"EKS":       {combinations: single, combination: platformDistribution{platformAWS, distributionEKS}, want: "tester-eks"},
		"AKS":       {combinations: single, combination: platformDistribution{platformAzure, distributionAKS}, want: "tester-aks"},
		"OpenShift on AWS shared": {
			combinations: shared,
			combination:  platformDistribution{platformAWS, distributionOpenShift},
			want:         "tester-ocp-aws",
		},
		"OpenShift on Azure shared": {
			combinations: shared,
			combination:  platformDistribution{platformAzure, distributionOpenShift},
			want:         "tester-ocp-azure",
		},
		"EKS of a shared OpenShift": {combinations: shared, combination: platformDistribution{platformAWS, distributionEKS}, want: "tester-eks"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tc.combination.defaultClusterName("tester", tc.combinations); got != tc.want {
				t.Errorf("default cluster name: got %q, want %q", got, tc.want)
			}
		})
	}
}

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
