package app_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"
)

func TestExecRunsCommandWithKubeconfig(t *testing.T) {
	env := newTestEnv(t)
	env.createClusters(t)
	env.binaries["oc"] = "/usr/local/bin/oc"

	env.run(t, "exec", "--", "oc", "get", "nodes")

	call := env.runner.last(t)
	if got, want := call.Path, "/usr/local/bin/oc"; got != want {
		t.Errorf("path: got %q, want %q", got, want)
	}
	if got, want := strings.Join(call.Args, " "), "get nodes"; got != want {
		t.Errorf("args: got %q, want %q", got, want)
	}
	got, want := kubeconfigServers(t, call.Env), []string{"https://api.hosted.fake:6443", "https://api.mgmt.fake:6443"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("servers: got %v, want %v", got, want)
	}
}

func TestExecPassesArgumentsVerbatim(t *testing.T) {
	env := newTestEnv(t)
	env.createClusters(t)
	env.binaries["oc"] = "/usr/local/bin/oc"

	env.run(t, "exec", "--cluster", "test-mgmt-workload", "--", "oc", "get", "pods", "-o", "wide")

	if got, want := strings.Join(env.runner.last(t).Args, " "), "get pods -o wide"; got != want {
		t.Errorf("args: got %q, want %q", got, want)
	}
}

func TestExecReplacesKubeconfig(t *testing.T) {
	env := newTestEnv(t)
	env.createClusters(t)
	env.binaries["oc"] = "/usr/local/bin/oc"
	t.Setenv("KUBECONFIG", "/previous/kubeconfig")

	env.run(t, "exec", "--", "oc")

	var entries []string
	for _, entry := range env.runner.last(t).Env {
		if strings.HasPrefix(entry, "KUBECONFIG=") {
			entries = append(entries, entry)
		}
	}
	if len(entries) != 1 {
		t.Fatalf("got KUBECONFIG entries %v, want one", entries)
	}
	if strings.Contains(entries[0], "/previous/kubeconfig") {
		t.Errorf("got %q, want the kubeconfigs of the cluster", entries[0])
	}
}

func TestExecReportsExitCode(t *testing.T) {
	env := newTestEnv(t)
	env.createClusters(t)
	env.binaries["oc"] = "/usr/local/bin/oc"
	env.runner.exitCode = 3

	out, err := env.runErr(t, "exec", "--", "oc", "get", "nodes")

	exitErr, ok := errors.AsType[cli.ExitCoder](err)
	if !ok || exitErr.ExitCode() != 3 {
		t.Errorf("got error %v, want the exit code 3", err)
	}
	if out != "" {
		t.Errorf("got output %q, want none", out)
	}
}

func TestExecRequiresCommand(t *testing.T) {
	env := newTestEnv(t)

	_, err := env.runErr(t, "exec", "--")

	if err == nil || !strings.Contains(err.Error(), "hyperctl exec -- <command>") {
		t.Errorf("got error %v, want a hint to the command", err)
	}
}

func TestExecHintsSeparator(t *testing.T) {
	env := newTestEnv(t)

	_, err := env.runErr(t, "exec", "oc", "get", "pods", "-o", "wide")

	if err == nil || !strings.Contains(err.Error(), "hyperctl exec -- <command>") {
		t.Errorf("got error %v, want a hint to --", err)
	}
}

func TestExecSelectsCluster(t *testing.T) {
	tests := map[string]struct {
		args []string
	}{
		"current cluster":    {},
		"management cluster": {args: []string{"--cluster", "test-mgmt"}},
		"hosted cluster":     {args: []string{"--cluster", "test-mgmt-workload"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t)
			env.createClusters(t)
			env.binaries["oc"] = "/usr/local/bin/oc"
			want := strings.TrimSpace(env.run(t, append([]string{"kubeconfig"}, tc.args...)...))

			env.run(t, append(append([]string{"exec"}, tc.args...), "--", "oc")...)

			if got := kubeconfigValue(t, env.runner.last(t).Env); got != want {
				t.Errorf("KUBECONFIG: got %q, want %q", got, want)
			}
		})
	}
}

func TestExecPropagatesFailure(t *testing.T) {
	env := newTestEnv(t)

	_, err := env.runErr(t, "exec", "--", "nosuchcommand")

	if err == nil || !strings.Contains(err.Error(), "nosuchcommand") {
		t.Errorf("got error %v, want the missing command", err)
	}
}

func TestExecConnectsStreams(t *testing.T) {
	env := newTestEnv(t)
	env.createClusters(t)
	env.binaries["oc"] = "/usr/local/bin/oc"
	env.runner.stdout = "hosted\n"
	env.runner.stderr = "warning\n"

	out, err := env.runErr(t, "exec", "--", "oc", "get", "nodes")
	if err != nil {
		t.Fatalf("exec: %v", err)
	}

	if got, want := out, "hosted\n"; got != want {
		t.Errorf("stdout: got %q, want %q", got, want)
	}
	if got, want := env.stderr, "warning\n"; got != want {
		t.Errorf("stderr: got %q, want %q", got, want)
	}
}

// kubeconfigValue returns the KUBECONFIG of an environment.
func kubeconfigValue(t *testing.T, environment []string) string {
	t.Helper()
	for _, entry := range environment {
		if value, found := strings.CutPrefix(entry, "KUBECONFIG="); found {
			return value
		}
	}
	t.Fatalf("no KUBECONFIG in %v", environment)
	return ""
}

// kubeconfigServers returns the servers of the kubeconfigs in KUBECONFIG, in
// order.
func kubeconfigServers(t *testing.T, environment []string) []string {
	t.Helper()
	var servers []string
	for path := range strings.SplitSeq(kubeconfigValue(t, environment), string(os.PathListSeparator)) {
		servers = append(servers, readKubeconfig(t, path).Clusters[0].Cluster.Server)
	}
	return servers
}
