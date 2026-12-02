package app_test

import (
	"os"
	"path/filepath"
	"testing"
)

func TestList(t *testing.T) {
	env := newTestEnv(t)
	env.createClusters(t)
	// list reads the records only.
	env.aws, env.azure, env.cluster = nil, nil, nil

	out := env.run(t, "list")

	want := "" +
		"  NAME                   PLATFORM  DISTRIBUTION  SETUP       PHASE\n" +
		"* test-mgmt              aws       openshift     management  Installed\n" +
		"  └─ test-mgmt-workload                                      Installed\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestListShowsDistributions(t *testing.T) {
	env := newTestEnv(t)
	env.createAzureClusters(t)
	env.createEKSCluster(t)

	out := env.run(t, "list")

	want := "" +
		"  NAME                   PLATFORM  DISTRIBUTION  SETUP       PHASE\n" +
		"* test-eks               aws       eks           standalone  Installed\n" +
		"  test-mgmt              azure     aks           management  Installed\n" +
		"  └─ test-mgmt-workload                                      Installed\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

// TestListShowsDistributionsOfEarlierVersions expects records without the
// distribution to show the one earlier versions created on their platform.
func TestListShowsDistributionsOfEarlierVersions(t *testing.T) {
	env := newTestEnv(t)
	if err := os.CopyFS(filepath.Join(env.home, ".local/share/hyperctl"), os.DirFS(filepath.Join("testdata", "data"))); err != nil {
		t.Fatal(err)
	}

	out := env.run(t, "list")

	want := "" +
		"  NAME                  PLATFORM  DISTRIBUTION  SETUP       PHASE\n" +
		"  aks-mgmt              azure     aks           management  Installed\n" +
		"  └─ aks-mgmt-workload                                      Installed\n" +
		"  aws-mgmt              aws       openshift     management  Installed\n" +
		"  └─ aws-mgmt-workload                                      Installing\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

// TestListShowsPlatformOfRecordWithoutPlatform expects a record of an earlier
// version that lacks the platform to be an AWS cluster.
func TestListShowsPlatformOfRecordWithoutPlatform(t *testing.T) {
	env := newTestEnv(t)
	env.writeRecordWithoutPlatform(t)

	out := env.run(t, "list")

	want := "" +
		"  NAME      PLATFORM  DISTRIBUTION  SETUP       PHASE\n" +
		"  old-mgmt  aws       openshift     management  Installed\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestListShowsClustersNotCreated(t *testing.T) {
	env := newTestEnv(t)
	if _, err := env.runErr(t, "create", "--distribution", "openshift", "--platform", "aws", "--setup", "standalone",
		"--release", "5.1.0-ec.0",
		"--region", "eu-central-1",
		"--name", "test-mgmt",
		"--pull-secret", env.pullSecret,
		"--ssh-key", filepath.Join(env.home, "missing.pub"),
	); err == nil {
		t.Fatal("expected create to fail without the SSH key")
	}

	out := env.run(t, "list")

	want := "" +
		"  NAME       PLATFORM  DISTRIBUTION  SETUP  PHASE\n" +
		"* test-mgmt                                 not created\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestListWithoutClusters(t *testing.T) {
	env := newTestEnv(t)

	out := env.run(t, "list")

	if want := "No clusters, create one with: hyperctl create\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}
