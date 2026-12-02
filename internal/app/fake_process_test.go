package app_test

import (
	"context"
	"io"
	"testing"

	"github.com/linkvt/hyperctl/internal/process"
)

// fakeProcess records the commands hyperctl starts in a subprocess instead of
// running them.
type fakeProcess struct {
	// stdout and stderr are what a command writes.
	stdout, stderr string
	// exitCode is the exit code of a command that fails.
	exitCode int
	// err fails a command without an exit code.
	err error
	// calls are the commands in the order they ran.
	calls []process.Command
}

func (f *fakeProcess) run(_ context.Context, cmd process.Command) (int, error) {
	f.calls = append(f.calls, cmd)
	if cmd.Stdout != nil {
		_, _ = io.WriteString(cmd.Stdout, f.stdout)
	}
	if cmd.Stderr != nil {
		_, _ = io.WriteString(cmd.Stderr, f.stderr)
	}
	return f.exitCode, f.err
}

// last returns the command that ran last.
func (f *fakeProcess) last(t *testing.T) process.Command {
	t.Helper()
	if len(f.calls) == 0 {
		t.Fatalf("expected hyperctl to run a command, ran none")
	}
	return f.calls[len(f.calls)-1]
}
