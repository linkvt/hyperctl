package process

import (
	"context"
	"os"
	"os/exec"
)

// Forward runs commands as processes and forwards the signal that stopped
// hyperctl to them, so that a command gets to shut down as it would when the
// terminal signals it.
type Forward struct {
	// Signal returns the signal to send the command when ctx ends. It is
	// required.
	Signal func() os.Signal
}

// Run runs the command and waits for it to finish. When ctx ends before that,
// it sends the signal to the command and keeps waiting.
func (f Forward) Run(ctx context.Context, c Command) error {
	// Not CommandContext: its cancellation kills the command instead of
	// signalling it.
	cmd := exec.Command(c.Path, c.Args...)
	configure(cmd, c)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	if err := cmd.Process.Signal(f.Signal()); err != nil {
		return <-done
	}
	return <-done
}
