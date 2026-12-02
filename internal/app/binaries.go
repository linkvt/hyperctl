package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/linkvt/hyperctl/internal/xdg"
)

// resolveHypershift returns the path of a working hypershift binary: from the
// flag, the config file or PATH. With save, a path from the flag is saved to
// the config file unless it has a path already, and if none is found and it
// may prompt, it asks for the path once and saves it to the config file.
// Without save the path is only used for this run and nothing is written to
// the config file. Saved paths are absolute.
func resolveHypershift(ctx context.Context, cmd *cli.Command, deps Deps, dirs xdg.Dirs, cfg *config, save bool) (string, error) {
	path := flagOr(cmd, "hypershift", cfg.Hypershift)
	if path == "" {
		// LookPath fails for a binary in a relative directory of PATH, with
		// exec.ErrDot, and returns that path anyway, which must not run.
		if found, err := deps.LookPath("hypershift"); err == nil {
			path = found
		}
	}
	if path != "" {
		path, err := verifyHypershift(ctx, deps, path)
		if err != nil {
			return "", err
		}
		if save && cmd.String("hypershift") != "" && cfg.Hypershift == "" {
			if err := saveHypershift(dirs, cfg, path); err != nil {
				return "", err
			}
		}
		return path, nil
	}
	if !prompts(cmd, deps) {
		return "", errors.New("hypershift binary not found in PATH, build it from github.com/openshift/hypershift (make build) and pass --hypershift or set hypershift in the config file")
	}

	path, err := promptHypershiftPath(ctx)
	if err != nil {
		return "", err
	}
	if path, err = verifyHypershift(ctx, deps, path); err != nil {
		return "", err
	}
	if save {
		if err := saveHypershift(dirs, cfg, path); err != nil {
			return "", err
		}
	}
	return path, nil
}

// saveHypershift saves the path to the config file, and to cfg so that later
// saves of cfg keep it.
func saveHypershift(dirs xdg.Dirs, cfg *config, path string) error {
	cfg.Hypershift = path
	return saveConfig(dirs.Config, *cfg)
}

// verifyHypershift resolves the path to an absolute one, so that it works
// from any directory, and checks that the binary runs. A bare name is looked
// up in PATH, as running it would, and fails if PATH does not hold it.
func verifyHypershift(ctx context.Context, deps Deps, path string) (string, error) {
	path, err := expandHome(path)
	if err != nil {
		return "", err
	}
	if !strings.ContainsRune(path, os.PathSeparator) {
		if path, err = deps.LookPath(path); err != nil {
			return "", err
		}
	}
	if path, err = filepath.Abs(path); err != nil {
		return "", err
	}
	if err := deps.Hypershift(path, "", io.Discard).Version(ctx); err != nil {
		return "", err
	}
	return path, nil
}
