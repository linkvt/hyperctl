package app_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"
)

func TestUnknownCommand(t *testing.T) {
	for name, args := range map[string][]string{
		"command":    {"asdf"},
		"subcommand": {"cache", "asdf"},
		"image":      {"image", "asdf"},
		"help":       {"help", "asdf"},
	} {
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t)

			out, err := env.runErr(t, args...)

			exitErr, ok := errors.AsType[cli.ExitCoder](err)
			if !ok || exitErr.ExitCode() != 3 {
				t.Errorf("got error %v, want the exit code 3", err)
			}
			if want := "No help topic for 'asdf'"; err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("got error %v, want %q", err, want)
			}
			if out != "" {
				t.Errorf("got output %q, want none", out)
			}
		})
	}
}
