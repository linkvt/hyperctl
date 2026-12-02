package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/urfave/cli/v3"
	"golang.org/x/term"

	"github.com/linkvt/hyperctl/internal/app"
	"github.com/linkvt/hyperctl/internal/awsaccount"
	"github.com/linkvt/hyperctl/internal/azureaccount"
	"github.com/linkvt/hyperctl/internal/hypershift"
	"github.com/linkvt/hyperctl/internal/oc"
	"github.com/linkvt/hyperctl/internal/ocp"
	"github.com/linkvt/hyperctl/internal/process"
	"github.com/linkvt/hyperctl/internal/releases"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := run(ctx); err != nil {
		// A command hyperctl ran exited with its own code, which hyperctl
		// passes on without a message of its own.
		if exitErr, ok := errors.AsType[cli.ExitCoder](err); ok {
			os.Exit(exitErr.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	awsConfig, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("loading AWS config: %w", err)
	}
	azureAccount, err := azureaccount.New()
	if err != nil {
		return err
	}
	cmd := app.New(app.Deps{
		AWS:   awsaccount.New(awsConfig),
		Azure: azureAccount,
		Hypershift: func(path, kubeconfig string, out io.Writer) app.Hypershift {
			return hypershift.New(path, kubeconfig, out)
		},
		LookPath: exec.LookPath,
		Run: func(ctx context.Context, cmd process.Command) (int, error) {
			err := process.Exec{}.Run(ctx, cmd)
			exitErr, ok := errors.AsType[*exec.ExitError](err)
			if !ok {
				return 0, err
			}
			if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				return 128 + int(status.Signal()), nil
			}
			return exitErr.ExitCode(), nil
		},
		ReleaseImages: ocp.New(),
		Cluster:       oc.New(),
		DefaultRegion: awsConfig.Region,
		ReleasesURL:   releases.DefaultURL,
		Interactive:   term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())),
		Stdin:         os.Stdin,
		Stdout:        os.Stdout,
		Stderr:        os.Stderr,
	})
	return cmd.Run(ctx, os.Args)
}
