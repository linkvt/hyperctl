package app

import "context"

// hypershiftCRDs are the CRDs the HyperShift operator needs that a managed
// Kubernetes cluster lacks.
var hypershiftCRDs = []string{
	"https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/main/example/prometheus-operator-crd/monitoring.coreos.com_servicemonitors.yaml",
	"https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/main/example/prometheus-operator-crd/monitoring.coreos.com_prometheusrules.yaml",
	"https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/main/example/prometheus-operator-crd/monitoring.coreos.com_podmonitors.yaml",
	"https://raw.githubusercontent.com/openshift/api/6bababe9164ea6c78274fd79c94a3f951f8d5ab2/route/v1/zz_generated.crd-manifests/routes.crd.yaml",
}

// podSecurityOverride lets the control plane pods of a hosted cluster run on
// a managed Kubernetes management cluster, which enforces the restricted pod
// security level by default.
const podSecurityOverride = "hypershift.openshift.io/pod-security-admission-label-override=baseline"

// applyHypershiftCRDs adds the CRDs the HyperShift operator expects from an
// OpenShift cluster to a managed Kubernetes management cluster.
func applyHypershiftCRDs(ctx context.Context, p progress, cluster ClusterAPI, kubeconfig string) error {
	err := p.wait(ctx, "Applying the Prometheus and Route CRDs", func(ctx context.Context) error {
		for _, url := range hypershiftCRDs {
			if err := cluster.ApplyServerSide(ctx, kubeconfig, url); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	p.done("Applied the Prometheus and Route CRDs")
	return nil
}
