package app_test

import (
	"errors"
	"strings"
	"testing"
)

func TestShellRunsUserShell(t *testing.T) {
	env := newTestEnv(t)
	env.createClusters(t)
	env.interactive = true
	env.binaries["/bin/zsh"] = "/bin/zsh"
	t.Setenv("SHELL", "/bin/zsh")

	env.run(t, "shell")

	call := env.runner.last(t)
	if got, want := call.Path, "/bin/zsh"; got != want {
		t.Errorf("path: got %q, want %q", got, want)
	}
	if len(call.Args) != 0 {
		t.Errorf("args: got %v, want none", call.Args)
	}
	if got := kubeconfigServers(t, call.Env); strings.Join(got, " ") != "https://api.hosted.fake:6443 https://api.mgmt.fake:6443" {
		t.Errorf("servers: got %v, want the hosted cluster followed by the management cluster", got)
	}
	if got, want := env.stderr, ""+
		"  Spawning a shell with KUBECONFIG set, leave with exit or Ctrl-D\n"+
		"    test-mgmt-workload (hosted, current), test-mgmt (management)\n"; got != want {
		t.Errorf("info: got %q, want %q", got, want)
	}
}

func TestShellInfoWithoutHostedCluster(t *testing.T) {
	env := newTestEnv(t)
	env.hypershift.installErr = errors.New("hypershift install: exit status 1")
	_, _ = env.runErr(t, "create", "--distribution", "openshift", "--platform", "aws",
		"--release", "5.1.0-ec.0",
		"--region", "eu-central-1",
		"--name", "test-mgmt",
		"--pull-secret", env.pullSecret,
	)
	env.interactive = true
	env.binaries["/bin/zsh"] = "/bin/zsh"
	t.Setenv("SHELL", "/bin/zsh")

	env.run(t, "shell")

	if got, want := env.stderr, ""+
		"  Spawning a shell with KUBECONFIG set, leave with exit or Ctrl-D\n"+
		"    test-mgmt (current)\n"; got != want {
		t.Errorf("info: got %q, want %q", got, want)
	}
}

func TestShellNeedsTerminal(t *testing.T) {
	env := newTestEnv(t)

	_, err := env.runErr(t, "shell")

	if err == nil || !strings.Contains(err.Error(), "shell needs a terminal, use: hyperctl exec -- <command>") {
		t.Errorf("got error %v, want a hint to exec", err)
	}
}

func TestShellNeedsShell(t *testing.T) {
	env := newTestEnv(t)
	env.interactive = true
	t.Setenv("SHELL", "")

	_, err := env.runErr(t, "shell")

	if err == nil || !strings.Contains(err.Error(), "SHELL is not set, use: hyperctl exec -- <command>") {
		t.Errorf("got error %v, want a hint to exec", err)
	}
}
