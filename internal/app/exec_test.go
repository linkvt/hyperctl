package app_test

import (
	"errors"
	"os"
	"slices"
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
	if want := []string{"get", "nodes"}; !slices.Equal(call.Args, want) {
		t.Errorf("args: got %q, want %q", call.Args, want)
	}
	got, want := kubeconfigServers(t, call.Env), []string{"https://api.hosted.fake:6443", "https://api.mgmt.fake:6443"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("servers: got %v, want %v", got, want)
	}
}

func TestExecPassesArgumentsVerbatim(t *testing.T) {
	tests := map[string]struct {
		args []string
		want []string
	}{
		"flags of the command": {
			args: []string{"--cluster", "test-mgmt-hosted", "--", "oc", "get", "pods", "-o", "wide"},
			want: []string{"get", "pods", "-o", "wide"},
		},
		"without the separator": {
			args: []string{"oc", "get", "pods", "-o", "wide"},
			want: []string{"get", "pods", "-o", "wide"},
		},
		"a flag hyperctl knows": {
			args: []string{"oc", "get", "pods", "--cluster", "other"},
			want: []string{"get", "pods", "--cluster", "other"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t)
			env.createClusters(t)
			env.binaries["oc"] = "/usr/local/bin/oc"

			env.run(t, append([]string{"exec"}, tc.args...)...)

			if got := env.runner.last(t).Args; !slices.Equal(got, tc.want) {
				t.Errorf("args: got %q, want %q", got, tc.want)
			}
		})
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
	// hyperctl passes on the exit code of the command it ran without a message
	// of its own, see exitStatus.
	if exitErr.Error() != "" {
		t.Errorf("got message %q, want none", exitErr.Error())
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

func TestExecHelpAndUnknownFlags(t *testing.T) {
	env := newTestEnv(t)

	out, err := env.runErr(t, "exec", "--help")
	if err != nil {
		t.Fatalf("exec --help: %v", err)
	}
	if !strings.Contains(out, "hyperctl exec") {
		t.Errorf("got help %q, want the usage of exec", out)
	}

	_, err = env.runErr(t, "exec", "--bogus", "oc")
	if err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
		t.Errorf("got error %v, want the unknown flag", err)
	}
}

func TestExecSelectsCluster(t *testing.T) {
	tests := map[string]struct {
		args []string
	}{
		"current cluster":    {},
		"management cluster": {args: []string{"--cluster", "test-mgmt"}},
		"hosted cluster":     {args: []string{"--cluster", "test-mgmt-hosted"}},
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
	env.stdin = strings.NewReader("typed\n")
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
	if call := env.runner.last(t); call.Stdin != env.stdin {
		t.Errorf("stdin: got %v, want the standard input of hyperctl", call.Stdin)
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
