package cli

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"

	"github.com/holos-run/holos/internal/cli/command"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/modcheck"
	"github.com/holos-run/holos/internal/platform"
	"github.com/holos-run/holos/internal/platform/v1beta1/engine"
	"github.com/spf13/cobra"
)

//go:embed long-module-check.txt
var longModuleCheckHelp string

// NewModuleCmd returns the holos module command.
func NewModuleCmd(cfg *platform.Config) *cobra.Command {
	cmd := command.New("module")
	cmd.Short = "work with the cue modules of a platform"
	cmd.AddCommand(newModuleCheckCmd(cfg))
	return cmd
}

func newModuleCheckCmd(cfg *platform.Config) *cobra.Command {
	cmd := command.New("check [platform]")
	cmd.Short = "verify the signatures and versions of the modules"
	cmd.Long = longModuleCheckHelp
	cmd.Args = cobra.MaximumNArgs(1)
	cmd.Flags().AddFlagSet(cfg.FlagSetTags())
	cmd.Flags().VarP(&cfg.ComponentSelectors, "selector", "l", "compare the objects of these components only (e.g. label==string,label!=string)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Root().Context()
		root, err := os.Getwd()
		if err != nil {
			return errors.Wrap(err)
		}
		res, err := modcheck.Check(ctx, root)
		if err != nil {
			return err
		}
		for _, line := range res.Verified {
			fmt.Fprintln(cfg.Stdout, "verified", line)
		}
		for _, line := range res.Warnings {
			fmt.Fprintln(cfg.Stderr, "warning:", line)
		}
		if err := failed(cfg, res.Problems); err != nil {
			return err
		}

		leaf := "platform"
		if len(args) > 0 {
			leaf = args[0]
		} else if _, err := os.Stat(filepath.Join(root, leaf)); errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(cfg.Stderr, "no platform to render, so the objects of the components were not compared")
			return nil
		}
		return compareObjects(ctx, cfg, root, leaf)
	}
	return cmd
}

// failed prints the problems and returns an error when there are any.
func failed(cfg *platform.Config, problems []string) error {
	if len(problems) == 0 {
		return nil
	}
	for _, line := range problems {
		fmt.Fprintln(cfg.Stderr, "problem:", line)
	}
	return errors.Format("the module check failed: problems: %d", len(problems))
}

// compareObjects renders the platform to a temporary directory, which fails when
// two components have the same Kubernetes object.
func compareObjects(ctx context.Context, cfg *platform.Config, root, leaf string) error {
	p := platform.New(cfg, root, leaf)
	if err := p.Load(ctx); err != nil {
		return errors.Format("could not load %s: %w", leaf, err)
	}
	if p.APIVersion() != "v1beta1" {
		return errors.Format("could not compare the objects of the components: %s is a %s platform, want v1beta1", leaf, p.APIVersion())
	}
	dir, err := os.MkdirTemp("", "holos.module.check")
	if err != nil {
		return errors.Wrap(err)
	}
	defer os.RemoveAll(dir)
	return engine.Render(ctx, engine.Config{
		Root:          root,
		WriteTo:       dir,
		Concurrency:   cfg.Concurrency,
		TagMap:        cfg.TagMap,
		Stderr:        cfg.Stderr,
		UniqueObjects: true,
	}, p.Select(cfg.ComponentSelectors...))
}
