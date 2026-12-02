package process_test

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"

	"github.com/linkvt/hyperctl/internal/process"
)

func TestForwardRunSignalsRunningCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	running := make(chan error, 1)
	go func() {
		running <- process.Forward{Signal: func() os.Signal { return syscall.SIGTERM }}.Run(ctx, process.Command{
			Path:   "/bin/sh",
			Args:   []string{"-c", `echo "$MARKER"; sleep 30`},
			Env:    []string{"MARKER=ready"},
			Stdout: writer,
		})
	}()
	marker := make([]byte, len("ready\n"))
	if _, err := io.ReadFull(reader, marker); err != nil {
		t.Fatalf("waiting for the command: %v", err)
	}
	if got, want := string(marker), "ready\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	cancel()

	err := <-running
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		t.Fatalf("expected the command to be signalled, got %v", err)
	}
	if status, ok := exitErr.Sys().(syscall.WaitStatus); !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Errorf("got %v, want SIGTERM", exitErr)
	}
}

func TestForwardRunReturnsTheExitCode(t *testing.T) {
	err := process.Forward{Signal: func() os.Signal { return syscall.SIGTERM }}.Run(context.Background(), process.Command{
		Path: "/bin/sh",
		Args: []string{"-c", "exit 3"},
	})

	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exitErr.ExitCode() != 3 {
		t.Errorf("got %v, want exit code 3", err)
	}
}
