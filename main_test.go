package main

import (
	"bytes"
	"errors"
	"testing"

	"github.com/urfave/cli/v3"
)

func TestExitStatus(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		stderr string
		code   int
	}{
		"error of hyperctl":                   {errors.New("no cluster selected"), "Error: no cluster selected\n", 1},
		"error of the CLI":                    {cli.Exit("No help topic for 'asdf'", 3), "Error: No help topic for 'asdf'\n", 3},
		"exit code of a command hyperctl ran": {cli.Exit("", 4), "", 4},
	} {
		t.Run(name, func(t *testing.T) {
			var stderr bytes.Buffer

			code := exitStatus(tc.err, &stderr)

			if code != tc.code {
				t.Errorf("got exit code %d, want %d", code, tc.code)
			}
			if stderr.String() != tc.stderr {
				t.Errorf("got stderr %q, want %q", stderr.String(), tc.stderr)
			}
		})
	}
}
