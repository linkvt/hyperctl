package app

import (
	"context"
	"errors"

	"github.com/urfave/cli/v3"

	"github.com/linkvt/hyperctl/internal/process"
)

func execCommand(deps Deps) *cli.Command {
	return &cli.Command{
		Name:      "exec",
		Usage:     "Run a command with the kubeconfig of the cluster in KUBECONFIG",
		ArgsUsage: "[--] <command> [args...]",
		Flags:     []cli.Flag{clusterFlag()},
		// Everything after the command belongs to it, so hyperctl neither
		// parses the flags of the command nor consumes the ones it knows.
		StopOnNthArg: new(1),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			argv := cmd.Args().Slice()
			if len(argv) == 0 {
				return errors.New("expected a command, use: hyperctl exec -- <command> [args...]")
			}
			path, err := deps.LookPath(argv[0])
			if err != nil {
				return err
			}
			kubeconfigs, err := selectedKubeconfigs(ctx, cmd, deps)
			if err != nil {
				return err
			}
			return startCommand(ctx, cmd, deps, kubeconfigs, path, argv[1:]...)
		},
	}
}

// startCommand runs the command at path with the kubeconfigs in KUBECONFIG and
// returns its exit code.
func startCommand(ctx context.Context, cmd *cli.Command, deps Deps, kubeconfigs []kubeconfigFile, path string, args ...string) error {
	// An interrupt reaches the command as the signal that stopped hyperctl, see
	// process.Forward.
	code, err := deps.Run(ctx, process.Command{
		Path:   path,
		Args:   args,
		Env:    []string{"KUBECONFIG=" + kubeconfigEnv(kubeconfigs)},
		Stdin:  deps.Stdin,
		Stdout: cmd.Root().Writer,
		Stderr: cmd.Root().ErrWriter,
	})
	if err != nil {
		return err
	}
	if code != 0 {
		return cli.Exit("", code)
	}
	return nil
}
