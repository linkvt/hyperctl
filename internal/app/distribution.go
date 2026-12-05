package app

import "cmp"

// Distributions of management clusters: the Kubernetes a management cluster
// runs.
const (
	distributionOpenShift = "openshift"
	distributionEKS       = "eks"
	distributionAKS       = "aks"
)

// platformDistribution is a combination of a platform and a distribution
// that hyperctl creates clusters with.
type platformDistribution struct {
	platform     string
	distribution string
}

// platformDistributions are the combinations hyperctl creates clusters with,
// in the order the prompt offers them.
var platformDistributions = []platformDistribution{
	{platformAWS, distributionOpenShift},
	{platformAWS, distributionEKS},
	{platformAzure, distributionAKS},
}

// label is the name of the combination in prompts.
func (d platformDistribution) label() string {
	platforms := map[string]string{platformAWS: "AWS", platformAzure: "Azure"}
	distributions := map[string]string{distributionOpenShift: "OpenShift", distributionEKS: "EKS", distributionAKS: "AKS"}
	return platforms[d.platform] + ": " + distributions[d.distribution]
}

// String is the combination as in error messages.
func (d platformDistribution) String() string {
	return d.platform + "/" + d.distribution
}

// defaultClusterName returns the default name of a new cluster of the
// combination: <user>-<distribution>, with the platform when the distribution
// runs on more than one platform of combinations and no longer identifies the
// cluster on its own.
func (d platformDistribution) defaultClusterName(user string, combinations []platformDistribution) string {
	name := user + "-" + d.shortName()
	for _, other := range combinations {
		if other.distribution == d.distribution && other.platform != d.platform {
			return name + "-" + d.platform
		}
	}
	return name
}

// shortName is the distribution in cluster names.
func (d platformDistribution) shortName() string {
	distributions := map[string]string{distributionOpenShift: "ocp", distributionEKS: "eks", distributionAKS: "aks"}
	return distributions[d.distribution]
}

// platform returns the platform of a cluster. Records of earlier versions
// lack the field and have the platform those versions created clusters on:
// AWS.
func (r clusterRecord) platform() string {
	return cmp.Or(r.Platform, platformAWS)
}

// distribution returns the distribution of a management cluster. Records of
// earlier versions lack the field and have the distribution those versions
// created on their platform: AKS on Azure, OpenShift otherwise.
func (r clusterRecord) distribution() string {
	if r.Distribution != "" {
		return r.Distribution
	}
	if r.platform() == platformAzure {
		return distributionAKS
	}
	return distributionOpenShift
}
