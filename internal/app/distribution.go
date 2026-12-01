package app

import "cmp"

// Distributions of management clusters: the Kubernetes a management cluster
// runs.
const (
	distributionOpenShift = "openshift"
	distributionEKS       = "eks"
	distributionAKS       = "aks"
)

// distribution returns the distribution of a management cluster. Records of
// earlier versions lack the field and have the distribution those versions
// created on their platform: AKS on Azure, OpenShift otherwise.
func (r clusterRecord) distribution() string {
	if r.Distribution != "" {
		return r.Distribution
	}
	if cmp.Or(r.Platform, platformAWS) == platformAzure {
		return distributionAKS
	}
	return distributionOpenShift
}
