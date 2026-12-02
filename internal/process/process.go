// Package process runs external commands behind a seam that tests replace
// with a recorder, see processtest.
package process

import (
	"context"
	"io"
	"os"
	"os/exec"
)

// Command is an external command to run.
type Command struct {
	Path string
	Args []string
	// Env is added to the environment of the hyperctl process, overriding
	// entries with the same key, as os/exec keeps the last value.
	Env    []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Runner runs commands.
type Runner interface {
	Run(ctx context.Context, cmd Command) error
}

// Exec runs commands as processes.
type Exec struct{}

// Run runs the command and waits for it to finish.
func (Exec) Run(ctx context.Context, c Command) error {
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	configure(cmd, c)
	return cmd.Run()
}

// configure connects the environment and the standard streams of c to cmd.
func configure(cmd *exec.Cmd, c Command) {
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	cmd.Stdin = c.Stdin
	cmd.Stdout = c.Stdout
	cmd.Stderr = c.Stderr
}
