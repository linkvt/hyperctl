package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"sync/atomic"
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
	// Commands hyperctl starts get the signal that stopped hyperctl, so both
	// interrupts and terminations reach them, see process.Forward.
	var stopped atomic.Pointer[os.Signal]
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		received := <-signals
		stopped.Store(&received)
		cancel()
		// A second signal ends hyperctl at once, so a command that ignores the
		// forwarded one cannot keep it alive.
		signal.Stop(signals)
	}()

	if err := run(ctx, func() os.Signal {
		if received := stopped.Load(); received != nil {
			return *received
		}
		return os.Interrupt
	}); err != nil {
		os.Exit(exitStatus(err, os.Stderr))
	}
}

// exitStatus prints the message of err unless it is empty and returns the code
// hyperctl exits with, 1 for an error without a code of its own.
func exitStatus(err error, stderr io.Writer) int {
	if exitErr, ok := errors.AsType[cli.ExitCoder](err); ok {
		if msg := err.Error(); msg != "" {
			_, _ = fmt.Fprintln(stderr, "Error:", msg)
		}
		return exitErr.ExitCode()
	}
	_, _ = fmt.Fprintln(stderr, "Error:", err)
	return 1
}

func run(ctx context.Context, stopped func() os.Signal) error {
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
			err := process.Forward{Signal: stopped}.Run(ctx, cmd)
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
		Version:       moduleVersion(),
		Interactive:   term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())),
		Stdin:         os.Stdin,
		Stdout:        os.Stdout,
		Stderr:        os.Stderr,
	})
	return cmd.Run(ctx, os.Args)
}

// moduleVersion is the version of the hyperctl module the binary was built
// from: the release tag of a `go install`ed binary, the pseudo-version of
// the checkout otherwise.
func moduleVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "(unknown)"
	}
	return info.Main.Version
}
