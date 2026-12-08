package app_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/linkvt/hyperctl/internal/app"
	"github.com/linkvt/hyperctl/internal/awsaccount"
	"github.com/linkvt/hyperctl/internal/xdg"
)

const (
	testPullSecret = `{"auths":{"example.com":{"auth":"Zm9vOmJhcg=="}}}`
	testIAMUserARN = "arn:aws:iam::123456789012:user/tester"
	// testAWSPath is the aws CLI in PATH.
	testAWSPath          = "/usr/local/bin/aws"
	testHostedKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: cluster
  cluster:
    server: https://api.hosted.fake:6443
contexts:
- name: admin
  context:
    cluster: cluster
    namespace: default
    user: admin
current-context: admin
users:
- name: admin
  user:
    token: hosted-token
`
)

// testEnv isolates a hyperctl run: temp HOME and XDG directories and fakes
// of the clouds and the wrapped binaries.
type testEnv struct {
	home       string
	pullSecret string
	aws        *fakeAWS
	hypershift *fakeHypershift
	images     *fakeReleaseImages
	cluster    *fakeCluster
	azure      *fakeAzure
	// awsPath is the aws CLI in PATH, none if empty.
	awsPath       string
	defaultRegion string
	releasesURL   string
	// binaries are the commands LookPath finds, mapped to their paths.
	binaries map[string]string
	// runner runs the commands hyperctl starts in a subprocess.
	runner *fakeProcess
	// stdin is the standard input of the commands hyperctl starts.
	stdin io.Reader
	// interactive runs hyperctl as in a terminal. Prompts fail in tests, as
	// they find no terminal.
	interactive bool
	// version is the module version hyperctl reports, see --version.
	version string
	// stderr is the error output of the last run.
	stderr string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	root := t.TempDir()
	cluster := newFakeCluster()
	azure := newFakeAzure()
	e := &testEnv{
		home:       filepath.Join(root, "home"),
		pullSecret: filepath.Join(root, "pull-secret.json"),
		aws:        newFakeAWS(),
		azure:      azure,
		hypershift: newFakeHypershift(cluster, azure),
		images:     &fakeReleaseImages{},
		cluster:    cluster,
		awsPath:    testAWSPath,
		binaries:   map[string]string{},
		runner:     &fakeProcess{},
	}
	mustMkdir(t, filepath.Join(e.home, ".aws"))
	writeFile(t, filepath.Join(e.home, ".aws", "credentials"), "[default]\n", 0o600)
	writeFile(t, e.pullSecret, testPullSecret, 0o600)

	// os.UserHomeDir reads HOME on Unix and USERPROFILE on Windows, and the
	// XDG defaults stay empty, so hyperctl only sees directories of this test.
	t.Setenv("HOME", e.home)
	t.Setenv("USERPROFILE", e.home)
	t.Setenv("USER", "tester")
	for _, v := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(v, "")
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "")
	requireTestDirs(t, root)
	seedSigningKey(t, e)
	return e
}

// requireTestDirs fails unless hyperctl resolves its directories below root,
// so that a test never reads or writes the directories of the user running it.
func requireTestDirs(t *testing.T, root string) {
	t.Helper()
	dirs, err := xdg.Resolve("hyperctl")
	if err != nil {
		t.Fatalf("resolving XDG directories: %v", err)
	}
	for _, dir := range []string{dirs.Config, dirs.Data, dirs.State, dirs.Cache} {
		if !strings.HasPrefix(dir, root+string(filepath.Separator)) {
			t.Fatalf("hyperctl resolves %s outside the test directory %s", dir, root)
		}
	}
}

// seedSigningKey writes the signing key create expects, so that tests do not
// each generate one. The key in testdata is only parsed, no test signs with it.
func seedSigningKey(t *testing.T, e *testEnv) {
	t.Helper()
	path := e.signingKeyFile(t)
	mustMkdir(t, filepath.Dir(path))
	writeFile(t, path, readFile(t, filepath.Join("testdata", "azure", "serviceaccount-signer.private")), 0o600)
}

// signingKeyFile is where create stores the signing key of the OIDC issuer, see
// azureShared.
func (e *testEnv) signingKeyFile(t *testing.T) string {
	t.Helper()
	dirs, err := xdg.Resolve("hyperctl")
	if err != nil {
		t.Fatalf("resolving XDG directories: %v", err)
	}
	return filepath.Join(dirs.Data, "azure", "serviceaccount-signer.private")
}

// run executes hyperctl with the given arguments and fails the test on error.
func (e *testEnv) run(t *testing.T, args ...string) string {
	t.Helper()
	out, err := e.runErr(t, args...)
	if err != nil {
		t.Fatalf("hyperctl %v: %v\noutput:\n%s", args, err, out)
	}
	return out
}

func (e *testEnv) runErr(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out, stderr bytes.Buffer
	cmd := app.New(app.Deps{
		AWS:           e.aws,
		Azure:         e.azure,
		Hypershift:    e.hypershift.cli,
		LookPath:      e.lookPath,
		ReleaseImages: e.images,
		Cluster:       e.cluster,
		DefaultRegion: e.defaultRegion,
		ReleasesURL:   e.releasesURL,
		Version:       e.version,
		Interactive:   e.interactive,
		Run:           e.runner.run,
		Stdin:         e.stdin,
		Stdout:        &out,
		Stderr:        &stderr,
	})
	err := cmd.Run(context.Background(), append([]string{"hyperctl"}, args...))
	e.stderr = stderr.String()
	return out.String(), err
}

// lookPath finds the binaries in PATH: the hypershift binary, the aws CLI and
// the binaries of e.binaries.
func (e *testEnv) lookPath(file string) (string, error) {
	if file == "aws" && e.awsPath != "" {
		return e.awsPath, nil
	}
	if path, found := e.binaries[file]; found {
		return path, nil
	}
	return e.hypershift.lookPath(file)
}

// fakeAWS is an in-memory AWS account, the EKS operations are in
// fake_eks_test.go.
type fakeAWS struct {
	callerARN       string
	spotRoleMissing bool
	// publicBuckets maps bucket names to their region.
	publicBuckets  map[string]string
	bucketsCreated int
	// bucketObjects maps bucket names to the keys of their objects.
	bucketObjects  map[string][]string
	deletedBuckets []deletedBucket
	// dns maps cluster names to their DNS entries.
	dns map[string][]string
	// beforeClusterDNS runs before the DNS entries of a cluster are looked up.
	beforeClusterDNS func()
	// publicZones are the public DNS zones, EnsureDNSZone adds the zones it
	// creates.
	publicZones []string
	// ensureDNSZoneErr fails EnsureDNSZone.
	ensureDNSZoneErr error
	// publicZonesErr fails PublicZones.
	publicZonesErr error
	// zonesErr fails Zones.
	zonesErr error
	// operations are the account operations in the order they ran, as the
	// types below.
	operations []any

	fakeEKS
}

func newFakeAWS() *fakeAWS {
	return &fakeAWS{
		callerARN:     testIAMUserARN,
		publicBuckets: map[string]string{},
		dns:           map[string][]string{},
		publicZones:   []string{"example.com"},
		networks:      map[string]awsaccount.EKSNetwork{},
		roles:         map[string]awsaccount.EKSRoleARNs{},
		clusters:      map[string]fakeEKSCluster{},
	}
}

// Operations of the fake AWS account. They hold the parameters of the calls.
type (
	checkedCallerIdentity struct{}
	listedPublicZones     struct{}
	ensuredDNSZone        struct{ baseDomain, zone string }
	deletedClusterDNS     struct{ baseDomain, name string }
	listedZones           struct {
		region string
		n      int
	}
)

func (f *fakeAWS) CallerIdentity(context.Context) (string, error) {
	f.operations = append(f.operations, checkedCallerIdentity{})
	return f.callerARN, nil
}

func (f *fakeAWS) SpotRoleExists(context.Context) (bool, error) {
	return !f.spotRoleMissing, nil
}

func (f *fakeAWS) BucketRegion(_ context.Context, bucket string) (string, bool, error) {
	region, found := f.publicBuckets[bucket]
	return region, found, nil
}

func (f *fakeAWS) CreatePublicBucket(_ context.Context, bucket, region string) error {
	f.publicBuckets[bucket] = region
	f.bucketsCreated++
	return nil
}

func (f *fakeAWS) BucketObjects(_ context.Context, bucket, _ string) ([]string, error) {
	return f.bucketObjects[bucket], nil
}

// deletedBucket is a bucket deleted in a region.
type deletedBucket struct {
	name, region string
}

func (f *fakeAWS) DeleteBucket(_ context.Context, bucket, region string) error {
	delete(f.publicBuckets, bucket)
	f.deletedBuckets = append(f.deletedBuckets, deletedBucket{bucket, region})
	return nil
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeAWS) ClusterDNS(_ context.Context, _, name string) ([]string, error) {
	if f.beforeClusterDNS != nil {
		f.beforeClusterDNS()
	}
	return f.dns[name], nil
}

func (f *fakeAWS) DeleteClusterDNS(_ context.Context, baseDomain, name string) error {
	f.operations = append(f.operations, deletedClusterDNS{baseDomain, name})
	delete(f.dns, name)
	return nil
}

// EnsureDNSZone creates the zone, which ClusterDNS reports for the cluster
// of the same name until DeleteClusterDNS deletes it.
func (f *fakeAWS) EnsureDNSZone(_ context.Context, baseDomain, zone string) error {
	f.operations = append(f.operations, ensuredDNSZone{baseDomain, zone})
	if f.ensureDNSZoneErr != nil {
		return f.ensureDNSZoneErr
	}
	if !slices.Contains(f.publicZones, zone) {
		f.publicZones = append(f.publicZones, zone)
	}
	name := strings.TrimSuffix(zone, "."+baseDomain)
	f.dns[name] = []string{"record NS " + zone + ".", "public hosted zone " + zone + "."}
	return nil
}

func (f *fakeAWS) PublicZones(context.Context) ([]string, error) {
	f.operations = append(f.operations, listedPublicZones{})
	if f.publicZonesErr != nil {
		return nil, f.publicZonesErr
	}
	return slices.Clone(f.publicZones), nil
}

func (f *fakeAWS) Zones(_ context.Context, region string, n int) ([]string, error) {
	f.operations = append(f.operations, listedZones{region, n})
	if f.zonesErr != nil {
		return nil, f.zonesErr
	}
	return []string{region + "a", region + "b", region + "c"}[:n], nil
}

func (f *fakeAWS) FirstZone(_ context.Context, region string) (string, error) {
	return region + "b", nil
}

// writeRecordWithoutPlatform writes the record of the installed management
// cluster old-mgmt as earlier versions did, without platform and distribution.
func (e *testEnv) writeRecordWithoutPlatform(t *testing.T) {
	t.Helper()
	dir := filepath.Join(e.home, ".local/share/hyperctl/clusters/old-mgmt")
	mustMkdir(t, dir)
	writeFile(t, filepath.Join(dir, "cluster.yaml"), "phase: Installed\nregion: eu-central-1\nrelease: 5.1.0-ec.0\n", 0o600)
}

// readRecord returns the record of the cluster in the directory dir below the
// clusters directory.
func (e *testEnv) readRecord(t *testing.T, dir string) map[string]any {
	t.Helper()
	var record map[string]any
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(e.home, ".local/share/hyperctl/clusters", dir, "cluster.yaml"))), &record); err != nil {
		t.Fatal(err)
	}
	return record
}

// awsCalls returns the number of operations the fake AWS account got.
func (e *testEnv) awsCalls() int {
	return len(e.aws.operations) + len(e.aws.eksOperations)
}

// checkNoAWSCall fails if the fake AWS account got an operation after awsCalls
// returned before.
func (e *testEnv) checkNoAWSCall(t *testing.T, before int) {
	t.Helper()
	if got := e.awsCalls() - before; got != 0 {
		t.Errorf("expected no AWS call, got account operations %+v and EKS operations %+v", e.aws.operations, e.aws.eksOperations)
	}
}
