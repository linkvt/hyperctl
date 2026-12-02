package process_test

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/linkvt/hyperctl/internal/process"
)

func TestExecRun(t *testing.T) {
	t.Setenv("PROCESS_TEST_INHERITED", "inherited")
	var stdout, stderr bytes.Buffer

	err := process.Exec{}.Run(context.Background(), process.Command{
		Path:   "/bin/sh",
		Args:   []string{"-c", `echo "$PROCESS_TEST_INHERITED $PROCESS_TEST_ADDED $1"; echo err >&2; exit 3`, "sh", "arg"},
		Env:    []string{"PROCESS_TEST_ADDED=added"},
		Stdout: &stdout,
		Stderr: &stderr,
	})

	if exitErr, ok := errors.AsType[*exec.ExitError](err); !ok || exitErr.ExitCode() != 3 {
		t.Errorf("expected exit code 3, got %v", err)
	}
	if got, want := stdout.String(), "inherited added arg\n"; got != want {
		t.Errorf("stdout: got %q, want %q", got, want)
	}
	if got, want := stderr.String(), "err\n"; got != want {
		t.Errorf("stderr: got %q, want %q", got, want)
	}
}

func TestExecRunOverridesEnv(t *testing.T) {
	t.Setenv("PROCESS_TEST_OVERRIDDEN", "inherited")
	var stdout bytes.Buffer

	err := process.Exec{}.Run(context.Background(), process.Command{
		Path:   "/bin/sh",
		Args:   []string{"-c", `echo "$PROCESS_TEST_OVERRIDDEN"`},
		Env:    []string{"PROCESS_TEST_OVERRIDDEN=added"},
		Stdout: &stdout,
	})

	if err != nil {
		t.Fatalf("expected the command to succeed, got %v", err)
	}
	if got, want := stdout.String(), "added\n"; got != want {
		t.Errorf("stdout: got %q, want %q", got, want)
	}
}

func TestExecRunConnectsStdin(t *testing.T) {
	var stdout bytes.Buffer

	err := process.Exec{}.Run(context.Background(), process.Command{
		Path:   "/bin/sh",
		Args:   []string{"-c", `read line; echo "$line"`},
		Stdin:  strings.NewReader("typed\n"),
		Stdout: &stdout,
	})

	if err != nil {
		t.Fatalf("expected the command to succeed, got %v", err)
	}
	if got, want := stdout.String(), "typed\n"; got != want {
		t.Errorf("stdout: got %q, want %q", got, want)
	}
}
