package app_test

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/linkvt/hyperctl/internal/awsaccount"
	"github.com/linkvt/hyperctl/internal/hypershift"
)

const testEKSRegion = "eu-central-1"

func TestCreateEKSCreatesCluster(t *testing.T) {
	env := newTestEnv(t)
	env.hypershift.path = ""
	env.aws.beforeClusterDNS = func() { t.Error("expected no DNS lookup for a cluster without base domain") }

	env.createEKSCluster(t)

	want := wantEKSCreateOperations()
	if !reflect.DeepEqual(env.aws.eksOperations, want) {
		t.Errorf("EKS operations:\ngot:  %+v\nwant: %+v", env.aws.eksOperations, want)
	}
	kubeconfig := filepath.Join(env.home, ".local/share/hyperctl/clusters/test-eks/install/auth/kubeconfig")
	if got := readFile(t, kubeconfig); got != strings.TrimSpace(testEKSKubeconfig) {
		t.Errorf("kubeconfig:\ngot:  %s\nwant: %s", got, testEKSKubeconfig)
	}
	storageClassPath := filepath.Join(env.home, ".local/share/hyperctl/clusters/test-eks/storageclass.yaml")
	wantApplied := []fakeApply{{kubeconfig: kubeconfig, source: storageClassPath}}
	if !reflect.DeepEqual(env.cluster.applied, wantApplied) {
		t.Errorf("applied:\ngot:  %+v\nwant: %+v", env.cluster.applied, wantApplied)
	}
	var storageClass struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name        string            `json:"name"`
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
		Provisioner       string            `json:"provisioner"`
		VolumeBindingMode string            `json:"volumeBindingMode"`
		Parameters        map[string]string `json:"parameters"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, storageClassPath)), &storageClass); err != nil {
		t.Fatalf("parsing the manifest: %v", err)
	}
	if storageClass.Kind != "StorageClass" || storageClass.Metadata.Name != "gp3-csi" ||
		storageClass.Metadata.Annotations["storageclass.kubernetes.io/is-default-class"] != "true" ||
		storageClass.Provisioner != "ebs.csi.eks.amazonaws.com" || storageClass.VolumeBindingMode != "WaitForFirstConsumer" ||
		storageClass.Parameters["type"] != "gp3" {
		t.Errorf("expected the default StorageClass gp3-csi, got %+v", storageClass)
	}
	if got := env.currentCluster(t); got != "test-eks" {
		t.Errorf("current cluster: got %q, want test-eks", got)
	}
	if got := len(env.images.pullChecks) + len(env.images.creates) + len(env.hypershift.installs) + len(env.hypershift.clusters); got != 0 {
		t.Errorf("expected no release check, installation, operator or hosted cluster, got %d operations", got)
	}
	if env.aws.bucketsCreated != 0 {
		t.Errorf("expected no OIDC bucket, got %d created", env.aws.bucketsCreated)
	}
}

func TestCreateEKSGrantsAccessToAdminRole(t *testing.T) {
	env := newTestEnv(t)
	env.aws.adminRoleARN = "arn:aws:iam::123456789012:role/123456789012-admin"

	out := env.run(t, env.eksCreateArgs()...)

	if got := env.aws.eksOperations[3]; !reflect.DeepEqual(got, wantEKSCreateOperations()[3]) {
		t.Errorf("operation after creating the cluster: got %+v, want the grant of the admin role", got)
	}
	if want := "Granted cluster access to role arn:aws:iam::123456789012:role/123456789012-admin"; !strings.Contains(out, want) {
		t.Errorf("expected %q in the output, got:\n%s", want, out)
	}
}

func TestCreateEKSWithoutAdminRoleGrantsNothing(t *testing.T) {
	env := newTestEnv(t)

	out := env.run(t, env.eksCreateArgs()...)

	if strings.Contains(out, "Granted cluster access") {
		t.Errorf("expected no grant in the output, got:\n%s", out)
	}
}

func TestCreateEKSRecordsCluster(t *testing.T) {
	env := newTestEnv(t)

	env.createEKSCluster(t)

	var record map[string]any
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(env.home, ".local/share/hyperctl/clusters/test-eks/cluster.yaml"))), &record); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{
		"platform":           "aws",
		"distribution":       "eks",
		"region":             testEKSRegion,
		"phase":              "Installed",
		"release":            "",
		"baseDomain":         "",
		"hypershiftOperator": false,
	} {
		if got := record[key]; got != want {
			t.Errorf("record %s: got %v, want %v", key, got, want)
		}
	}
	if _, found := record["pullSecret"]; found {
		t.Errorf("expected no pull secret in the record, got %v", record["pullSecret"])
	}
}

func TestCreateEKSWithYesDoesNotPrompt(t *testing.T) {
	env := newTestEnv(t)
	env.interactive = true

	env.run(t, "create", "--yes", "--distribution", "eks", "--setup", "standalone", "--region", testEKSRegion, "--name", "test-eks")

	if got := len(env.aws.clusters); got != 1 {
		t.Errorf("expected the EKS cluster to be created, got %d", got)
	}
}

func TestCreateEKSDefaultsRegion(t *testing.T) {
	env := newTestEnv(t)
	env.defaultRegion = "us-east-2"

	env.run(t, "create", "--distribution", "eks", "--setup", "standalone", "--name", "test-eks")

	if got := env.aws.eksOperations[0]; got != (ensuredEKSNetwork{"test-eks", "us-east-2"}) {
		t.Errorf("first EKS operation: got %+v, want the network in the default region", got)
	}
}

func TestCreateEKSRequiresAWSCLI(t *testing.T) {
	env := newTestEnv(t)
	env.awsPath = ""

	_, err := env.runErr(t, env.eksCreateArgs()...)

	if err == nil || !strings.Contains(err.Error(), "the kubeconfig of EKS clusters needs the aws CLI") {
		t.Errorf("expected an error about the aws CLI, got %v", err)
	}
	if len(env.aws.eksOperations) != 0 {
		t.Errorf("expected no EKS operation, got %+v", env.aws.eksOperations)
	}
	if out := env.run(t, "list"); out != "No clusters, create one with: hyperctl create\n" {
		t.Errorf("expected no cluster, got:\n%s", out)
	}
}

func TestCreateEKSRequiresIAMUser(t *testing.T) {
	env := newTestEnv(t)
	env.aws.callerARN = "arn:aws:sts::123456789012:assumed-role/admin/tester"

	_, err := env.runErr(t, env.eksCreateArgs()...)

	if err == nil || !strings.Contains(err.Error(), "assumed role") {
		t.Errorf("expected an error about the assumed role, got %v", err)
	}
	if len(env.aws.eksOperations) != 0 {
		t.Errorf("expected no EKS operation, got %+v", env.aws.eksOperations)
	}
}

func TestCreateEKSRefusesIncompleteCluster(t *testing.T) {
	env := newTestEnv(t)
	env.aws.createEKSClusterErr = errors.New("creating EKS cluster test-eks: quota exceeded")
	if _, err := env.runErr(t, env.eksCreateArgs()...); err == nil {
		t.Fatal("expected failing EKS creation to fail create")
	}
	env.aws.createEKSClusterErr = nil
	operations := len(env.aws.eksOperations)

	_, err := env.runErr(t, env.eksCreateArgs()...)

	if err == nil || !strings.Contains(err.Error(), "previous installation of management cluster test-eks did not complete, destroy it first") {
		t.Errorf("expected incomplete installation error, got %v", err)
	}
	if got := len(env.aws.eksOperations); got != operations {
		t.Errorf("expected no further EKS operation, got %+v", env.aws.eksOperations[operations:])
	}
}

// TestCreateRejectsFlagsOfEKS expects flags that EKS ignores to fail before
// any prompt or AWS operation.
func TestCreateRejectsFlagsOfEKS(t *testing.T) {
	tests := map[string]struct {
		args    []string
		wantErr string
	}{
		"instance type":               {args: []string{"--instance-type", "m6i.large"}, wantErr: "--instance-type does not apply to eks"},
		"workers":                     {args: []string{"--workers", "1"}, wantErr: "--workers does not apply to eks"},
		"release":                     {args: []string{"--release", "5.1.0-ec.0"}, wantErr: "--release does not apply to setup standalone on eks"},
		"base domain":                 {args: []string{"--base-domain", "example.com"}, wantErr: "--base-domain does not apply to setup standalone on eks"},
		"pull secret":                 {args: []string{"--pull-secret", "/pull-secret.json"}, wantErr: "--pull-secret does not apply to setup standalone on eks"},
		"OIDC bucket":                 {args: []string{"--oidc-bucket", "my-oidc"}, wantErr: "--oidc-bucket does not apply to setup standalone"},
		"hypershift":                  {args: []string{"--hypershift", testHypershiftPath}, wantErr: "--hypershift does not apply to setup standalone"},
		"embedded karpenter-operator": {args: []string{"--standalone-karpenter-operator=false"}, wantErr: "--standalone-karpenter-operator=false does not apply to setup standalone"},
		"hosted name":                 {args: []string{"--hosted-name", "other"}, wantErr: "--hosted-name does not apply to setup standalone"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t)
			env.interactive = true
			env.aws.beforeClusterDNS = func() { t.Error("expected no DNS lookup") }

			_, err := env.runErr(t, append(env.eksCreateArgs(), tc.args...)...)

			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("expected error %q, got %v", tc.wantErr, err)
			}
			env.checkNoAWSCall(t, 0)
		})
	}
}

// TestCreateRejectsSizeFlagsOfEKSWithOperator expects the flags that size the
// nodes to fail with every setup, before any prompt or AWS operation, for a
// new cluster as well as for one the run adds to.
func TestCreateRejectsSizeFlagsOfEKSWithOperator(t *testing.T) {
	tests := map[string]struct {
		args []string
		// existing creates the cluster the run adds to first.
		existing bool
		wantErr  string
	}{
		"instance type, new cluster": {args: []string{"--distribution", "eks", "--setup", "hosted", "--instance-type", "m6i.large"}, wantErr: "--instance-type does not apply to eks"},
		"workers, new cluster":       {args: []string{"--distribution", "eks", "--setup", "management", "--workers", "1"}, wantErr: "--workers does not apply to eks"},
		"instance type, adding":      {args: []string{"--cluster", "test-eks", "--setup", "hosted", "--instance-type", "m6i.large"}, existing: true, wantErr: "--instance-type does not apply to eks"},
		"workers, adding":            {args: []string{"--cluster", "test-eks", "--setup", "management", "--workers", "1"}, existing: true, wantErr: "--workers does not apply to eks"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t)
			if tc.existing {
				env.createEKSCluster(t)
			}
			env.interactive = true
			before := env.awsCalls()

			_, err := env.runErr(t, append([]string{"create"}, tc.args...)...)

			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("expected error %q, got %v", tc.wantErr, err)
			}
			env.checkNoAWSCall(t, before)
		})
	}
}

// TestCreateRejectsSizeFlagsOfEKSBeforeSetupPrompt expects the flags that size
// the nodes to fail as soon as the distribution eks is known, before the
// prompt for the setup of a new cluster or for what to add to an existing one.
func TestCreateRejectsSizeFlagsOfEKSBeforeSetupPrompt(t *testing.T) {
	tests := map[string]struct {
		args []string
		// existing creates the cluster the run adds to first.
		existing bool
	}{
		"new cluster": {args: []string{"--name", "new", "--distribution", "eks", "--workers", "1"}},
		"adding":      {args: []string{"--cluster", "test-eks", "--workers", "1"}, existing: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t)
			if tc.existing {
				env.createEKSCluster(t)
			}
			env.interactive = true
			before := env.awsCalls()

			_, err := env.runErr(t, append([]string{"create"}, tc.args...)...)

			const want = "--workers does not apply to eks, which sizes its nodes itself"
			if err == nil || err.Error() != want {
				t.Errorf("got %v, want %q", err, want)
			}
			env.checkNoAWSCall(t, before)
		})
	}
}

// TestCreateRejectsSizeFlagsOfEKSBeforeCreateModePrompt expects the flags that
// size the nodes to fail before the prompt that asks whether to add to the
// current cluster or create a new one, as --distribution eks is set.
func TestCreateRejectsSizeFlagsOfEKSBeforeCreateModePrompt(t *testing.T) {
	env := newTestEnv(t)
	env.createClusters(t)
	env.interactive = true

	_, err := env.runErr(t, "create", "--distribution", "eks", "--workers", "1")

	const want = "--workers does not apply to eks, which sizes its nodes itself"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

func TestCreateEKSWithOperatorRequiresRelease(t *testing.T) {
	env := newTestEnv(t)

	_, err := env.runErr(t, "create", "--distribution", "eks", "--setup", "management", "--region", testEKSRegion, "--name", "test-eks")

	if err == nil || !strings.Contains(err.Error(), "missing required values: --release") {
		t.Errorf("expected missing --release error, got %v", err)
	}
	if len(env.aws.eksOperations) != 0 {
		t.Errorf("expected no EKS operation, got %+v", env.aws.eksOperations)
	}
}

func TestCreateEKSWithOperatorRequiresAWSCredentialsFile(t *testing.T) {
	env := newTestEnv(t)
	if err := os.Remove(filepath.Join(env.home, ".aws", "credentials")); err != nil {
		t.Fatal(err)
	}

	_, err := env.runErr(t, env.eksOperatorCreateArgs("hosted")...)

	if err == nil || !strings.Contains(err.Error(), "AWS credentials file for the HyperShift operator") {
		t.Errorf("expected an error about the credentials file, got %v", err)
	}
	if len(env.aws.eksOperations) != 0 {
		t.Errorf("expected no EKS operation, got %+v", env.aws.eksOperations)
	}
}

func TestCreateEKSWithoutOperatorNeedsNoAWSCredentialsFile(t *testing.T) {
	env := newTestEnv(t)
	if err := os.Remove(filepath.Join(env.home, ".aws", "credentials")); err != nil {
		t.Fatal(err)
	}

	env.createEKSCluster(t)
}

func TestCreateEKSWithOperatorRequiresSpotRole(t *testing.T) {
	env := newTestEnv(t)
	env.aws.spotRoleMissing = true

	_, err := env.runErr(t, env.eksOperatorCreateArgs("hosted")...)

	if err == nil || !strings.Contains(err.Error(), "AWSServiceRoleForEC2Spot") {
		t.Errorf("expected missing Spot role error, got %v", err)
	}
	if len(env.aws.eksOperations) != 0 {
		t.Errorf("expected no EKS operation, got %+v", env.aws.eksOperations)
	}
}

func TestCreateEKSWithOperatorCreatesMissingOIDCBucket(t *testing.T) {
	env := newTestEnv(t)

	env.run(t, append(env.eksOperatorCreateArgs("management"), "--oidc-bucket", "my-oidc")...)

	if got := env.aws.publicBuckets["my-oidc"]; got != testEKSRegion {
		t.Errorf("expected public bucket my-oidc in %s, got buckets %v", testEKSRegion, env.aws.publicBuckets)
	}
}

// TestCreateEKSWithOperatorRejectsTooLongExternalDNSZone expects the zone
// name <name>.<base-domain> to fail before any EKS or DNS operation, as
// Route53 rejects it only after the install.
// TestCreateEKSWithOperatorTrimsTrailingDotOfBaseDomain expects the base
// domain to lose its trailing dot, so that the External DNS zone, the
// HyperShift arguments and the record all use the same name.
func TestCreateEKSWithOperatorTrimsTrailingDotOfBaseDomain(t *testing.T) {
	env := newTestEnv(t)
	args := env.eksOperatorCreateArgs("hosted")
	args[slices.Index(args, "example.com")] = "example.com."

	env.run(t, args...)

	if got := single(t, env.hypershift.installs).params.ExternalDNSDomainFilter; got != "test-eks.example.com" {
		t.Errorf("External DNS domain filter: got %q, want %q", got, "test-eks.example.com")
	}
	if got := single(t, env.hypershift.clusters).params.BaseDomain; got != "example.com" {
		t.Errorf("base domain of the hosted cluster: got %q, want %q", got, "example.com")
	}
	if got := env.readRecord(t, "test-eks")["baseDomain"]; got != "example.com" {
		t.Errorf("base domain in the record: got %v, want %q", got, "example.com")
	}
}

func TestCreateEKSWithOperatorRejectsTooLongExternalDNSZone(t *testing.T) {
	env := newTestEnv(t)
	env.aws.beforeClusterDNS = func() { t.Error("expected no DNS lookup before the zone length check") }
	baseDomain := strings.Repeat("abcdefghi.", 25) + "com"
	zone := "test-eks." + baseDomain
	args := append(env.eksOperatorCreateArgs("management"), "--base-domain", baseDomain)

	_, err := env.runErr(t, args...)

	want := fmt.Sprintf("the External DNS zone %s has %d characters, DNS names have at most 253", zone, len(zone))
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	if len(env.aws.eksOperations) != 0 {
		t.Errorf("expected no EKS operation, got %+v", env.aws.eksOperations)
	}
	for _, op := range env.aws.operations {
		if _, ok := op.(ensuredDNSZone); ok {
			t.Errorf("expected no DNS zone, got %+v", env.aws.operations)
		}
	}
}

// TestCreateEKSWithOperatorMeasuresExternalDNSZoneWithoutTrailingDot expects a
// zone name of 253 characters to pass for a base domain with a trailing dot,
// which EnsureDNSZone strips.
func TestCreateEKSWithOperatorMeasuresExternalDNSZoneWithoutTrailingDot(t *testing.T) {
	env := newTestEnv(t)
	baseDomain := strings.Repeat("abcdefghi.", 24) + "comm."
	if got := len("test-eks." + strings.TrimSuffix(baseDomain, ".")); got != 253 {
		t.Fatalf("test zone has %d characters, want 253", got)
	}
	args := append(env.eksOperatorCreateArgs("management"), "--base-domain", baseDomain)

	env.run(t, args...)
}

// TestCreateEKSCreatesHostedCluster expects the operations of the whole
// create, with their parameters.
func TestCreateEKSCreatesHostedCluster(t *testing.T) {
	env := newTestEnv(t)

	out := env.run(t, env.eksOperatorCreateArgs("hosted")...)

	wantEKS := wantEKSCreateOperations()
	if !reflect.DeepEqual(env.aws.eksOperations, wantEKS) {
		t.Errorf("EKS operations:\ngot:  %+v\nwant: %+v", env.aws.eksOperations, wantEKS)
	}
	wantAccount := []any{
		checkedCallerIdentity{},
		ensuredDNSZone{"example.com", "test-eks.example.com"},
		listedZones{testEKSRegion, 2},
	}
	if !reflect.DeepEqual(env.aws.operations, wantAccount) {
		t.Errorf("account operations:\ngot:  %+v\nwant: %+v", env.aws.operations, wantAccount)
	}
	if got := env.aws.publicBuckets["tester-hypershift-oidc"]; got != testEKSRegion {
		t.Errorf("expected the OIDC bucket tester-hypershift-oidc in %s, got buckets %v", testEKSRegion, env.aws.publicBuckets)
	}

	var crds []string
	for _, url := range appliedCRDURLs(env.cluster.applied) {
		crds = append(crds, path.Base(url))
	}
	wantCRDs := []string{
		"monitoring.coreos.com_servicemonitors.yaml",
		"monitoring.coreos.com_prometheusrules.yaml",
		"monitoring.coreos.com_podmonitors.yaml",
		"routes.crd.yaml",
	}
	if !slices.Equal(crds, wantCRDs) {
		t.Errorf("applied CRDs: got %v, want %v", crds, wantCRDs)
	}

	kubeconfig := filepath.Join(env.home, ".local/share/hyperctl/clusters/test-eks/install/auth/kubeconfig")
	install := single(t, env.hypershift.installs)
	wantInstall := hypershift.InstallParams{
		OIDCBucket:                  "tester-hypershift-oidc",
		OIDCBucketRegion:            testEKSRegion,
		AWSCredentialsFile:          filepath.Join(env.home, ".aws", "credentials"),
		StandaloneKarpenterOperator: true,
		PullSecret:                  env.pullSecret,
		ExternalDNSDomainFilter:     "test-eks.example.com",
		ExternalDNSTXTOwnerID:       "test-eks",
	}
	if install.params != wantInstall {
		t.Errorf("hypershift install:\ngot:  %+v\nwant: %+v", install.params, wantInstall)
	}
	if install.kubeconfig != kubeconfig {
		t.Errorf("hypershift KUBECONFIG: got %q, want %q", install.kubeconfig, kubeconfig)
	}

	hosted := single(t, env.hypershift.clusters)
	params := hosted.params
	if !regexp.MustCompile(`^test-eks-hosted-[a-z0-9]{5}$`).MatchString(params.InfraID) {
		t.Errorf("infra ID: got %q", params.InfraID)
	}
	infraID := params.InfraID
	params.InfraID = ""
	wantHosted := hypershift.CreateClusterParams{
		Name:              "test-eks-hosted",
		Region:            testEKSRegion,
		Zones:             []string{testEKSRegion + "a", testEKSRegion + "b"},
		BaseDomain:        "example.com",
		PullSecret:        env.pullSecret,
		ReleaseImage:      "quay.io/openshift-release-dev/ocp-release:5.1.0-ec.0-x86_64",
		ExternalDNSDomain: "test-eks.example.com",
		Annotations:       []string{"hypershift.openshift.io/pod-security-admission-label-override=baseline"},
	}
	if !reflect.DeepEqual(params, wantHosted) {
		t.Errorf("hypershift create cluster:\ngot:  %+v\nwant: %+v", params, wantHosted)
	}
	if hosted.kubeconfig != kubeconfig {
		t.Errorf("hypershift KUBECONFIG: got %q, want %q", hosted.kubeconfig, kubeconfig)
	}

	mgmtRecord := env.readRecord(t, "test-eks")
	for key, want := range map[string]any{
		"platform":           "aws",
		"distribution":       "eks",
		"region":             testEKSRegion,
		"phase":              "Installed",
		"baseDomain":         "example.com",
		"pullSecret":         env.pullSecret,
		"hypershiftOperator": true,
	} {
		if got := mgmtRecord[key]; got != want {
			t.Errorf("management cluster record %s: got %v, want %v", key, got, want)
		}
	}
	hostedRecord := env.readRecord(t, "test-eks/hosted/test-eks-hosted")
	for key, want := range map[string]any{
		"platform":   "aws",
		"phase":      "Installed",
		"region":     testEKSRegion,
		"release":    "5.1.0-ec.0",
		"baseDomain": "example.com",
		"infraID":    infraID,
	} {
		if got := hostedRecord[key]; got != want {
			t.Errorf("hosted cluster record %s: got %v, want %v", key, got, want)
		}
	}
	if got := env.currentCluster(t); got != "test-eks" {
		t.Errorf("current cluster: got %q, want test-eks", got)
	}
	if !strings.Contains(out, "export KUBECONFIG=$(hyperctl kubeconfig)") {
		t.Errorf("expected the kubeconfig hint, got:\n%s", out)
	}
}

func TestCreateEKSEmbeddedKarpenterOperator(t *testing.T) {
	env := newTestEnv(t)

	env.run(t, append(env.eksOperatorCreateArgs("management"), "--standalone-karpenter-operator=false")...)

	if params := single(t, env.hypershift.installs).params; params.StandaloneKarpenterOperator {
		t.Errorf("expected no standalone Karpenter operator, got hypershift install %+v", params)
	}
}

func TestCreateEKSSetupManagementSkipsHostedCluster(t *testing.T) {
	env := newTestEnv(t)

	env.run(t, env.eksOperatorCreateArgs("management")...)

	if got := len(env.hypershift.clusters); got != 0 {
		t.Errorf("expected no hosted cluster, got %d", got)
	}
	install := single(t, env.hypershift.installs)
	if want := "test-eks.example.com"; install.params.ExternalDNSDomainFilter != want {
		t.Errorf("External DNS domain filter: got %q, want %q", install.params.ExternalDNSDomainFilter, want)
	}
	if got := env.aws.operations[len(env.aws.operations)-1]; got != (ensuredDNSZone{"example.com", "test-eks.example.com"}) {
		t.Errorf("last account operation: got %+v, want the DNS zone", got)
	}
	if got := env.readRecord(t, "test-eks")["hypershiftOperator"]; got != true {
		t.Errorf("hypershiftOperator in the record: got %v, want true", got)
	}
}

// TestCreateEKSAddsOperatorAndHostedClusterToStandaloneCluster expects adding
// to take the base domain and pull secret from the flags, and later runs from
// the record.
func TestCreateEKSAddsOperatorAndHostedClusterToStandaloneCluster(t *testing.T) {
	env := newTestEnv(t)
	env.createEKSCluster(t)

	env.run(t, "create", "--cluster", "test-eks", "--release", "5.1.0-ec.0", "--base-domain", "example.com", "--pull-secret", env.pullSecret)

	install := single(t, env.hypershift.installs)
	if install.params.ExternalDNSDomainFilter != "test-eks.example.com" || install.params.PullSecret != env.pullSecret {
		t.Errorf("hypershift install: %+v", install.params)
	}
	if got := single(t, env.hypershift.clusters).params; got.BaseDomain != "example.com" || got.ExternalDNSDomain != "test-eks.example.com" {
		t.Errorf("hypershift create cluster: %+v", got)
	}
	if got := len(env.aws.eksOperations); got != 5 {
		t.Errorf("expected the EKS cluster to be created only once, got operations %+v", env.aws.eksOperations)
	}
	record := env.readRecord(t, "test-eks")
	for key, want := range map[string]any{"baseDomain": "example.com", "pullSecret": env.pullSecret, "hypershiftOperator": true} {
		if got := record[key]; got != want {
			t.Errorf("record %s: got %v, want %v", key, got, want)
		}
	}
}

func TestCreateEKSAddsOperatorToStandaloneClusterRequiresBaseDomain(t *testing.T) {
	env := newTestEnv(t)
	env.createEKSCluster(t)

	_, err := env.runErr(t, "create", "--cluster", "test-eks", "--setup", "management", "--base-domain", "")

	if err == nil || !strings.Contains(err.Error(), "missing required values: --base-domain") {
		t.Errorf("expected missing --base-domain error, got %v", err)
	}
	if len(env.hypershift.installs) != 0 {
		t.Errorf("expected no operator install, got %d", len(env.hypershift.installs))
	}
}

// TestCreateEKSHostedClusterTakesReleaseOfManagementCluster expects a hosted
// cluster created later to use the release the management cluster recorded,
// not the last release of the state file.
func TestCreateEKSHostedClusterTakesReleaseOfManagementCluster(t *testing.T) {
	env := newTestEnv(t)
	env.run(t, "create", "--distribution", "eks", "--setup", "hosted", "--name", "test-eks",
		"--hosted-name", "test-eks-hosted", "--region", testEKSRegion,
		"--release", "5.1.0-ec.0", "--base-domain", "example.com", "--pull-secret", env.pullSecret)
	if got := env.readRecord(t, "test-eks")["release"]; got != "5.1.0-ec.0" {
		t.Errorf("release in the record: got %v, want 5.1.0-ec.0", got)
	}

	writeFile(t, filepath.Join(env.home, ".local/state/hyperctl/state.yaml"), "lastRelease: 5.1.0-ec.9\n", 0o600)
	env.run(t, "create", "--cluster", "test-eks", "--hosted-name", "test-eks-second")

	if got := env.hypershift.clusters[1].params.ReleaseImage; !strings.Contains(got, "5.1.0-ec.0") {
		t.Errorf("release image of the second hosted cluster: got %q, want 5.1.0-ec.0", got)
	}
}

// TestCreateEKSAddsSecondHostedCluster expects the zone of the management
// cluster to be reused and the operator to be installed again with the same
// owner ID.
func TestCreateEKSAddsSecondHostedCluster(t *testing.T) {
	env := newTestEnv(t)
	env.run(t, env.eksOperatorCreateArgs("hosted")...)

	env.run(t, "create", "--yes")

	if len(env.hypershift.installs) != 2 || env.hypershift.installs[1].params != env.hypershift.installs[0].params {
		t.Errorf("expected the same hypershift install twice, got %+v", env.hypershift.installs)
	}
	if got := len(env.aws.eksOperations); got != 5 {
		t.Errorf("expected the EKS cluster to be created only once, got operations %+v", env.aws.eksOperations)
	}
	zone := ensuredDNSZone{"example.com", "test-eks.example.com"}
	zones := listedZones{testEKSRegion, 2}
	wantAccount := []any{checkedCallerIdentity{}, zone, zones, checkedCallerIdentity{}, zone, zones}
	if !reflect.DeepEqual(env.aws.operations, wantAccount) {
		t.Errorf("account operations:\ngot:  %+v\nwant: %+v", env.aws.operations, wantAccount)
	}
	if len(env.hypershift.clusters) != 2 {
		t.Fatalf("expected a second hosted cluster, got %+v", env.hypershift.clusters)
	}
	second := env.hypershift.clusters[1].params
	if second.Name != "test-eks-hosted-2" || second.ExternalDNSDomain != "test-eks.example.com" || second.BaseDomain != "example.com" || second.PullSecret != env.pullSecret {
		t.Errorf("second hosted cluster: %+v", second)
	}
	if !reflect.DeepEqual(second.Annotations, env.hypershift.clusters[0].params.Annotations) {
		t.Errorf("annotations of the second hosted cluster: got %v", second.Annotations)
	}
}

func TestCreateEKSAddsOperatorAgain(t *testing.T) {
	env := newTestEnv(t)
	env.run(t, env.eksOperatorCreateArgs("management")...)

	env.run(t, "create", "--cluster", "test-eks", "--setup", "management")

	if len(env.hypershift.installs) != 2 || env.hypershift.installs[1].params != env.hypershift.installs[0].params {
		t.Errorf("expected the same hypershift install twice, got %+v", env.hypershift.installs)
	}
	if got := len(env.hypershift.clusters); got != 0 {
		t.Errorf("expected no hosted cluster, got %d", got)
	}
}

func TestCreateEKSDeletesDNSLeftoversOfUntrackedClusters(t *testing.T) {
	env := newTestEnv(t)
	env.aws.dns["test-eks"] = []string{"record NS test-eks.example.com.", "public hosted zone test-eks.example.com."}
	env.aws.dns["test-eks-hosted"] = []string{"record A api.test-eks-hosted.example.com."}
	env.aws.dns["unrelated"] = []string{"record A api.unrelated.example.com."}

	env.run(t, append(env.eksOperatorCreateArgs("hosted"), "--yes")...)

	want := []any{
		checkedCallerIdentity{},
		deletedClusterDNS{"example.com", "test-eks"},
		deletedClusterDNS{"example.com", "test-eks-hosted"},
		ensuredDNSZone{"example.com", "test-eks.example.com"},
		listedZones{testEKSRegion, 2},
	}
	if !reflect.DeepEqual(env.aws.operations, want) {
		t.Errorf("account operations:\ngot:  %+v\nwant: %+v", env.aws.operations, want)
	}
	if got := env.aws.dns["test-eks-hosted"]; len(got) != 0 {
		t.Errorf("expected the DNS leftovers of the hosted cluster to be deleted, got %v", got)
	}
	if got := env.aws.dns["unrelated"]; len(got) != 1 {
		t.Errorf("expected the DNS entries of other clusters to be kept, got %v", got)
	}
}

func TestCreateEKSRequiresConfirmationForDNSLeftovers(t *testing.T) {
	env := newTestEnv(t)
	env.aws.dns["test-eks"] = []string{"public hosted zone test-eks.example.com."}

	_, err := env.runErr(t, env.eksOperatorCreateArgs("hosted")...)

	if err == nil || !strings.Contains(err.Error(), "public hosted zone test-eks.example.com.") || !strings.Contains(err.Error(), "--yes") {
		t.Errorf("expected error listing the zone and --yes, got %v", err)
	}
	if !reflect.DeepEqual(env.aws.operations, []any{checkedCallerIdentity{}}) || len(env.aws.eksOperations) != 0 {
		t.Errorf("expected no AWS call but the identity check, got account operations %+v and EKS operations %+v", env.aws.operations, env.aws.eksOperations)
	}
	if got := len(env.aws.dns["test-eks"]); got != 1 {
		t.Errorf("expected the zone to be kept, got %v", env.aws.dns["test-eks"])
	}
	if out := env.run(t, "list"); out != "No clusters, create one with: hyperctl create\n" {
		t.Errorf("expected no cluster, got:\n%s", out)
	}
}

func TestCreateEKSKeepsDNSOfTrackedClusters(t *testing.T) {
	env := newTestEnv(t)
	env.run(t, env.eksOperatorCreateArgs("management")...)
	env.aws.dns["test-eks"] = []string{"public hosted zone test-eks.example.com."}

	env.run(t, "create", "--cluster", "test-eks", "--setup", "management", "--yes")

	for _, op := range env.aws.operations {
		if _, deleted := op.(deletedClusterDNS); deleted {
			t.Errorf("expected the DNS entries of a tracked cluster to be kept, got operations %+v", env.aws.operations)
		}
	}
}

// TestCreateEKSFailures expects every failing step to stop the create before
// the later ones, and destroy to remove what was created.
func TestCreateEKSFailures(t *testing.T) {
	tests := map[string]struct {
		// fail injects the error of the failing step and returns it.
		fail func(*testEnv) error
		// wantCRDs, wantInstalls and wantHosted are the operations that ran,
		// wantZone reports whether the DNS zone exists.
		wantCRDs, wantInstalls, wantHosted int
		wantZone                           bool
	}{
		"DNS zone": {
			fail: func(e *testEnv) error {
				e.aws.ensureDNSZoneErr = errors.New("creating hosted zone: access denied")
				return e.aws.ensureDNSZoneErr
			},
		},
		"StorageClass": {
			fail: func(e *testEnv) error {
				err := errors.New("applying StorageClass: forbidden")
				e.cluster.applyServerSideErrs = map[string]error{"storageclass.yaml": err}
				return err
			},
		},
		"CRDs": {
			fail: func(e *testEnv) error {
				err := errors.New("applying CRD: forbidden")
				e.cluster.applyServerSideErrs = map[string]error{"monitoring.coreos.com_servicemonitors.yaml": err}
				return err
			},
			wantCRDs: 1, wantZone: true,
		},
		"install": {
			fail: func(e *testEnv) error {
				e.hypershift.installErr = errors.New("hypershift install: exit status 1")
				return e.hypershift.installErr
			},
			wantCRDs: 4, wantInstalls: 1, wantZone: true,
		},
		"hosted cluster": {
			fail: func(e *testEnv) error {
				e.hypershift.createClusterErr = errors.New("hypershift create cluster: timed out")
				return e.hypershift.createClusterErr
			},
			wantCRDs: 4, wantInstalls: 1, wantHosted: 1, wantZone: true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t)
			wantErr := tc.fail(env)

			_, err := env.runErr(t, env.eksOperatorCreateArgs("hosted")...)
			if !errors.Is(err, wantErr) {
				t.Fatalf("expected the error of the failing step %q, got %v", wantErr, err)
			}

			if got := len(appliedCRDURLs(env.cluster.applied)); got != tc.wantCRDs {
				t.Errorf("applied CRDs: got %d, want %d", got, tc.wantCRDs)
			}
			if got := len(env.hypershift.installs); got != tc.wantInstalls {
				t.Errorf("hypershift installs: got %d, want %d", got, tc.wantInstalls)
			}
			if got := len(env.hypershift.clusters); got != tc.wantHosted {
				t.Errorf("hypershift create cluster calls: got %d, want %d", got, tc.wantHosted)
			}
			if got := len(env.aws.dns["test-eks"]) > 0; got != tc.wantZone {
				t.Errorf("zone exists: got %v, want %v", got, tc.wantZone)
			}
			created := len(env.aws.operations)
			env.aws.ensureDNSZoneErr, env.cluster.applyServerSideErrs, env.hypershift.installErr, env.hypershift.createClusterErr = nil, nil, nil, nil
			env.aws.beforeDeleteEKSCluster = func() {
				if got := len(env.hypershift.destroys); got != tc.wantHosted {
					t.Errorf("expected %d hosted clusters to be destroyed before the EKS cluster, got %d", tc.wantHosted, got)
				}
			}

			env.run(t, "destroy", "--yes")

			env.checkNoEKSResources(t)
			if got := env.aws.dns["test-eks"]; len(got) != 0 {
				t.Errorf("expected the zone to be deleted, got %v", got)
			}
			var wantAccount []any
			if tc.wantZone {
				wantAccount = []any{deletedClusterDNS{"example.com", "test-eks"}}
			}
			if got := env.aws.operations[created:]; !slices.Equal(got, wantAccount) {
				t.Errorf("account operations of destroy:\ngot:  %+v\nwant: %+v", got, wantAccount)
			}
			if out := env.run(t, "list"); out != "No clusters, create one with: hyperctl create\n" {
				t.Errorf("expected the clusters to be forgotten, got:\n%s", out)
			}
		})
	}
}

func TestDestroyEKSDestroysClusterRolesAndNetwork(t *testing.T) {
	env := newTestEnv(t)
	env.createEKSCluster(t)
	created := len(env.aws.eksOperations)

	env.run(t, "destroy", "--yes")

	env.checkEKSDeleteOperations(t, created)
	env.checkNoEKSResources(t)
	if out := env.run(t, "list"); out != "No clusters, create one with: hyperctl create\n" {
		t.Errorf("expected the cluster to be forgotten, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(env.home, ".local/share/hyperctl/clusters/test-eks")); !os.IsNotExist(err) {
		t.Errorf("expected the cluster directory with the StorageClass manifest to be removed, got %v", err)
	}
	if got := env.currentCluster(t); got != "" {
		t.Errorf("current cluster: got %q, want none", got)
	}
}

// TestDestroyEKSAfterInterruptedCreate expects destroy to remove what an
// interrupted create left, wherever it stopped.
func TestDestroyEKSAfterInterruptedCreate(t *testing.T) {
	tests := map[string]struct {
		fail func(*fakeAWS)
		// wantLeft is what the interrupted create left in AWS.
		wantLeft func(*fakeAWS) bool
	}{
		"after the record, nothing exists": {
			fail:     func(f *fakeAWS) { f.ensureEKSNetworkErr = errors.New("creating VPC: limit exceeded") },
			wantLeft: func(f *fakeAWS) bool { return len(f.networks)+len(f.roles)+len(f.clusters) == 0 },
		},
		"after the network": {
			fail:     func(f *fakeAWS) { f.ensureEKSRolesErr = errors.New("creating role: access denied") },
			wantLeft: func(f *fakeAWS) bool { return len(f.networks) == 1 && len(f.roles)+len(f.clusters) == 0 },
		},
		"after the cluster, without access for the admin role": {
			fail: func(f *fakeAWS) { f.grantEKSAdminRoleErr = errors.New("creating access entry: access denied") },
			wantLeft: func(f *fakeAWS) bool {
				return len(f.networks) == 1 && len(f.roles) == 1 && len(f.clusters) == 1 && f.clusters["test-eks"].active
			},
		},
		"while the cluster is creating": {
			fail: func(f *fakeAWS) { f.createEKSClusterErr = errors.New("creating EKS cluster: quota exceeded") },
			wantLeft: func(f *fakeAWS) bool {
				return len(f.networks) == 1 && len(f.roles) == 1 && len(f.clusters) == 1 && !f.clusters["test-eks"].active
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t)
			tc.fail(env.aws)
			if _, err := env.runErr(t, env.eksCreateArgs()...); err == nil {
				t.Fatal("expected the interrupted create to fail")
			}
			if !tc.wantLeft(env.aws) {
				t.Fatalf("unexpected state after the interrupted create: networks %v, roles %v, clusters %v", env.aws.networks, env.aws.roles, env.aws.clusters)
			}
			interrupted := len(env.aws.eksOperations)

			env.run(t, "destroy", "--yes")

			env.checkEKSDeleteOperations(t, interrupted)
			env.checkNoEKSResources(t)
			if out := env.run(t, "list"); out != "No clusters, create one with: hyperctl create\n" {
				t.Errorf("expected the cluster to be forgotten, got:\n%s", out)
			}
		})
	}
}

func TestDestroyEKSWithBaseDomainDeletesExternalDNSZone(t *testing.T) {
	env := newTestEnv(t)
	env.writeEKSRecord(t, "baseDomain: example.com\n")
	env.aws.dns["test-eks"] = []string{"record NS test-eks.example.com.", "public hosted zone test-eks.example.com."}
	env.aws.dns["other"] = []string{"A api.other.example.com."}

	out := env.run(t, "destroy", "--cluster", "test-eks", "--yes")

	if got := env.aws.dns["test-eks"]; len(got) != 0 {
		t.Errorf("expected the zone to be deleted, got %v", got)
	}
	if want := []any{deletedClusterDNS{"example.com", "test-eks"}}; !slices.Equal(env.aws.operations, want) {
		t.Errorf("account operations: got %+v, want %+v", env.aws.operations, want)
	}
	if !strings.Contains(out, "public hosted zone test-eks.example.com.") {
		t.Errorf("expected the deleted zone in the output, got:\n%s", out)
	}
	if deleted, destroyed := strings.Index(out, "Deleted DNS entries"), strings.Index(out, "Destroyed management cluster test-eks"); deleted < 0 || destroyed < deleted {
		t.Errorf("expected the cluster to be reported destroyed after its zone was deleted, got:\n%s", out)
	}
	if got := env.aws.dns["other"]; len(got) != 1 {
		t.Errorf("expected the DNS entries of other clusters to be kept, got %v", got)
	}
}

func TestDestroyEKSWithBaseDomainAndNoZoneForgetsCluster(t *testing.T) {
	env := newTestEnv(t)
	env.writeEKSRecord(t, "baseDomain: example.com\n")

	out := env.run(t, "destroy", "--cluster", "test-eks", "--yes")

	if !strings.Contains(out, "No DNS leftovers of test-eks") {
		t.Errorf("expected the report of no DNS leftovers, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(env.home, ".local/share/hyperctl/clusters/test-eks")); !os.IsNotExist(err) {
		t.Errorf("expected the cluster to be forgotten, got %v", err)
	}
}

func TestDestroyEKSWithoutBaseDomainLooksUpNoDNS(t *testing.T) {
	env := newTestEnv(t)
	env.writeEKSRecord(t, "")
	env.aws.beforeClusterDNS = func() { t.Error("expected no DNS lookup for a cluster without base domain") }

	env.run(t, "destroy", "--cluster", "test-eks", "--yes")

	if len(env.aws.eksOperations) != 3 {
		t.Errorf("expected the cluster, roles and network to be deleted, got %+v", env.aws.eksOperations)
	}
}

func TestDestroyEKSDestroysHostedClustersFirst(t *testing.T) {
	env := newTestEnv(t)
	env.run(t, env.eksOperatorCreateArgs("hosted")...)
	env.run(t, "create", "--yes")
	infraIDs := []string{env.hypershift.clusters[0].params.InfraID, env.hypershift.clusters[1].params.InfraID}
	created := len(env.aws.eksOperations)
	env.aws.dns["test-eks-hosted"] = []string{"record A *.apps.test-eks-hosted.example.com."}
	env.aws.beforeDeleteEKSCluster = func() {
		if got := len(env.hypershift.destroys); got != 2 {
			t.Errorf("expected both hosted clusters to be destroyed before the EKS cluster, got %d", got)
		}
	}
	accountOperations := len(env.aws.operations)

	env.run(t, "destroy", "--cluster", "test-eks", "--yes")

	var destroyed []hypershift.DestroyClusterParams
	for _, call := range env.hypershift.destroys {
		destroyed = append(destroyed, call.params)
	}
	wantDestroyed := []hypershift.DestroyClusterParams{
		{Name: "test-eks-hosted", InfraID: infraIDs[0], Region: testEKSRegion, BaseDomain: "example.com"},
		{Name: "test-eks-hosted-2", InfraID: infraIDs[1], Region: testEKSRegion, BaseDomain: "example.com"},
	}
	if !slices.Equal(destroyed, wantDestroyed) {
		t.Errorf("hypershift destroy cluster:\ngot:  %+v\nwant: %+v", destroyed, wantDestroyed)
	}
	for _, call := range env.hypershift.destroys {
		if want := filepath.Join(env.home, ".local/share/hyperctl/clusters/test-eks/install/auth/kubeconfig"); call.kubeconfig != want {
			t.Errorf("hypershift KUBECONFIG: got %q, want %q", call.kubeconfig, want)
		}
	}
	env.checkEKSDeleteOperations(t, created)
	wantAccount := []any{
		deletedClusterDNS{"example.com", "test-eks-hosted"},
		deletedClusterDNS{"example.com", "test-eks"},
	}
	if got := env.aws.operations[accountOperations:]; !slices.Equal(got, wantAccount) {
		t.Errorf("account operations:\ngot:  %+v\nwant: %+v", got, wantAccount)
	}
	env.checkNoEKSResources(t)
	if out := env.run(t, "list"); out != "No clusters, create one with: hyperctl create\n" {
		t.Errorf("expected the clusters to be forgotten, got:\n%s", out)
	}
}

func TestDestroyEKSHostedClusterKeepsManagementCluster(t *testing.T) {
	env := newTestEnv(t)
	env.run(t, env.eksOperatorCreateArgs("hosted")...)
	infraID := env.hostedInfraID(t)
	eksOperations, accountOperations := len(env.aws.eksOperations), len(env.aws.operations)

	env.run(t, "destroy", "--cluster", "test-eks-hosted", "--yes")

	call := single(t, env.hypershift.destroys)
	want := hypershift.DestroyClusterParams{Name: "test-eks-hosted", InfraID: infraID, Region: testEKSRegion, BaseDomain: "example.com"}
	if call.params != want {
		t.Errorf("hypershift destroy cluster:\ngot:  %+v\nwant: %+v", call.params, want)
	}
	if got := len(env.aws.eksOperations) - eksOperations; got != 0 {
		t.Errorf("expected no EKS operation, got %+v", env.aws.eksOperations[eksOperations:])
	}
	if got := env.aws.operations[accountOperations:]; len(got) != 0 {
		t.Errorf("expected the External DNS zone to be kept, got operations %+v", got)
	}
	if got := len(env.aws.dns["test-eks"]); got == 0 {
		t.Error("expected the External DNS zone to exist")
	}
	env.run(t, "kubeconfig", "--cluster", "test-eks")
}

func TestDestroyEKSHostedClusterWhenManagementClusterIsUnreachable(t *testing.T) {
	env := newTestEnv(t)
	env.run(t, env.eksOperatorCreateArgs("hosted")...)
	infraID := env.hostedInfraID(t)
	env.cluster.apiDown = true

	env.run(t, "destroy", "--cluster", "test-eks-hosted", "--yes")

	if calls := env.hypershift.destroys; len(calls) != 0 {
		t.Errorf("expected no hypershift destroy cluster, got %+v", calls)
	}
	want := hypershift.DestroyClusterParams{Name: "test-eks-hosted", InfraID: infraID, Region: testEKSRegion, BaseDomain: "example.com"}
	if calls := env.hypershift.infraDestroys; len(calls) != 1 || calls[0].params != want {
		t.Errorf("hypershift destroy infra:\ngot:  %+v\nwant: %+v", calls, want)
	}
	if _, err := env.runErr(t, "kubeconfig", "--cluster", "test-eks-hosted"); err == nil {
		t.Error("expected no hosted cluster after destroy")
	}
}

// createEKSCluster creates an EKS cluster without the HyperShift operator.
func (e *testEnv) createEKSCluster(t *testing.T) {
	t.Helper()
	e.run(t, e.eksCreateArgs()...)
}

// eksCreateArgs create the cluster of createEKSCluster.
func (e *testEnv) eksCreateArgs() []string {
	return []string{"create",
		"--distribution", "eks",
		"--setup", "standalone",
		"--region", testEKSRegion,
		"--name", "test-eks",
	}
}

// writeEKSRecord writes the record of the installed EKS cluster test-eks, as
// create would, with further record fields.
func (e *testEnv) writeEKSRecord(t *testing.T, fields string) {
	t.Helper()
	dir := filepath.Join(e.home, ".local/share/hyperctl/clusters/test-eks")
	mustMkdir(t, dir)
	writeFile(t, filepath.Join(dir, "cluster.yaml"), "platform: aws\ndistribution: eks\nregion: "+testEKSRegion+"\nphase: Installed\nhypershiftOperator: false\n"+fields, 0o600)
}

// wantEKSCreateOperations returns the EKS operations of creating the cluster
// test-eks and reading its kubeconfig.
func wantEKSCreateOperations() []any {
	network := awsaccount.EKSNetwork{VPCID: "vpc-test-eks", Subnets: []awsaccount.EKSSubnet{
		{ID: "subnet-test-eks-a", Zone: "eu-central-1a"},
		{ID: "subnet-test-eks-b", Zone: "eu-central-1b"},
		{ID: "subnet-test-eks-c", Zone: "eu-central-1c"},
	}}
	roles := awsaccount.EKSRoleARNs{
		Cluster: "arn:aws:iam::123456789012:role/test-eks-eks-cluster",
		Node:    "arn:aws:iam::123456789012:role/test-eks-eks-node",
	}
	params := awsaccount.EKSClusterParams{Name: "test-eks", Region: testEKSRegion, Roles: roles, Network: network}
	return []any{
		ensuredEKSNetwork{"test-eks", testEKSRegion},
		ensuredEKSRoles{"test-eks"},
		createdEKSCluster{params},
		grantedEKSAdmin{params},
		readEKSKubeconfig{"test-eks", testEKSRegion},
	}
}

// checkEKSDeleteOperations fails unless the EKS operations after the first
// from ones are the deletion of the cluster test-eks, its roles and its
// network, in this order.
func (e *testEnv) checkEKSDeleteOperations(t *testing.T, from int) {
	t.Helper()
	want := []any{
		deletedEKSCluster{"test-eks", testEKSRegion},
		deletedEKSRoles{"test-eks"},
		deletedEKSNetwork{"test-eks", testEKSRegion},
	}
	if got := e.aws.eksOperations[from:]; !reflect.DeepEqual(got, want) {
		t.Errorf("EKS operations:\ngot:  %+v\nwant: %+v", got, want)
	}
}

// checkNoEKSResources fails if the fake AWS account has EKS resources.
func (e *testEnv) checkNoEKSResources(t *testing.T) {
	t.Helper()
	if len(e.aws.networks)+len(e.aws.roles)+len(e.aws.clusters) != 0 {
		t.Errorf("expected no EKS resources, got networks %v, roles %v, clusters %v", e.aws.networks, e.aws.roles, e.aws.clusters)
	}
}

// eksOperatorCreateArgs create an EKS cluster with the HyperShift operator and
// with setup hosted a hosted cluster, in a zone of the base domain
// example.com.
func (e *testEnv) eksOperatorCreateArgs(setup string) []string {
	return []string{"create",
		"--distribution", "eks",
		"--setup", setup,
		"--region", testEKSRegion,
		"--name", "test-eks",
		"--release", "5.1.0-ec.0",
		"--base-domain", "example.com",
		"--pull-secret", e.pullSecret,
	}
}

// appliedCRDURLs are the sources of applied that are URLs, the CRDs of the
// HyperShift operator.
func appliedCRDURLs(applied []fakeApply) []string {
	var urls []string
	for _, a := range applied {
		if strings.HasPrefix(a.source, "https://") {
			urls = append(urls, a.source)
		}
	}
	return urls
}
