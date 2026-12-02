package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/urfave/cli/v3"
)

func shellCommand(deps Deps) *cli.Command {
	return &cli.Command{
		Name:  "shell",
		Usage: "Run a shell with the kubeconfig of the cluster in KUBECONFIG",
		Flags: []cli.Flag{clusterFlag()},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := noArguments(cmd); err != nil {
				return err
			}
			if !deps.Interactive {
				return errors.New("shell needs a terminal, use: hyperctl exec -- <command>")
			}
			shell := os.Getenv("SHELL")
			if shell == "" {
				return errors.New("SHELL is not set, use: hyperctl exec -- <command>")
			}
			path, err := deps.LookPath(shell)
			if err != nil {
				return err
			}
			kubeconfigs, err := selectedKubeconfigs(ctx, cmd, deps)
			if err != nil {
				return err
			}
			printShellInfo(cmd.Root().ErrWriter, kubeconfigs)
			return startCommand(ctx, cmd, deps, kubeconfigs, path)
		},
	}
}

// printShellInfo lists the clusters the shell gets in KUBECONFIG and how to
// leave it.
func printShellInfo(w io.Writer, kubeconfigs []kubeconfigFile) {
	entries := make([]string, len(kubeconfigs))
	for i, k := range kubeconfigs {
		role := "management"
		switch {
		case len(kubeconfigs) == 1:
			role = "current"
		case i == 0:
			role = "hosted, current"
		}
		entries[i] = fmt.Sprintf("%s (%s)", k.cluster, role)
	}
	_, _ = fmt.Fprintf(w, "  Spawning a shell with KUBECONFIG set, leave with exit or Ctrl-D\n    %s\n", strings.Join(entries, ", "))
}
