package cli

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/holos-run/holos/internal/cli/command"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/modcheck"
	"github.com/holos-run/holos/internal/platform"
	"github.com/holos-run/holos/internal/platform/v1beta1/engine"
	"github.com/holos-run/holos/internal/util"
	"github.com/spf13/cobra"
)

//go:embed long-module-check.txt
var longModuleCheckHelp string

//go:embed long-module-outdated.txt
var longModuleOutdatedHelp string

//go:embed long-module-update.txt
var longModuleUpdateHelp string

//go:embed long-module-why.txt
var longModuleWhyHelp string

// NewModuleCmd returns the holos module command.
func NewModuleCmd(cfg *platform.Config) *cobra.Command {
	cmd := command.New("module")
	cmd.Short = "work with the cue modules of a platform"
	cmd.AddCommand(newModuleCheckCmd(cfg))
	cmd.AddCommand(newModuleOutdatedCmd(cfg))
	cmd.AddCommand(newModuleUpdateCmd(cfg))
	cmd.AddCommand(newModuleWhyCmd(cfg))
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
		Subset:        len(cfg.ComponentSelectors) > 0,
		UniqueObjects: true,
	}, p.Select(cfg.ComponentSelectors...))
}

func newModuleOutdatedCmd(cfg *platform.Config) *cobra.Command {
	cmd := command.New("outdated")
	cmd.Short = "list newer versions of the modules"
	cmd.Long = longModuleOutdatedHelp
	cmd.Args = cobra.NoArgs
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		newer, err := modcheck.Outdated(cmd.Root().Context(), ".")
		if err != nil {
			return errors.Wrap(err)
		}
		if len(newer) == 0 {
			fmt.Fprintln(cfg.Stderr, "every module has its newest version")
			return nil
		}
		w := newTable(cfg.Stdout, "COMPONENT", "VERSION", "UPSTREAM", "NEWER", "UPSTREAM", "RANGE")
		for _, n := range newer {
			inRange := ""
			switch {
			case len(n.Outside) > 0:
				inRange = "outside " + strings.Join(n.Outside, ", ")
			case n.Ranged:
				inRange = "inside"
			}
			w.row(n.Current.Path(), n.Current.Version(), n.CurrentUpstream, n.Version, n.Upstream, inRange)
		}
		return errors.Wrap(w.Flush())
	}
	return cmd
}

func newModuleWhyCmd(cfg *platform.Config) *cobra.Command {
	cmd := command.New("why <component>")
	cmd.Short = "list what the modules ask of a component"
	cmd.Long = longModuleWhyHelp
	cmd.Args = cobra.ExactArgs(1)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		picked, requests, err := modcheck.Why(cmd.Root().Context(), ".", args[0])
		if err != nil {
			return errors.Wrap(err)
		}
		fmt.Fprintln(cfg.Stdout, picked)
		if len(requests) == 0 {
			fmt.Fprintln(cfg.Stderr, "no other module asks for it")
			return nil
		}
		w := newTable(cfg.Stdout, "ASKED BY", "MINIMUM", "TESTED", "RANGE")
		for _, r := range requests {
			w.row(r.By, r.Min, r.Tested, r.Range)
		}
		return errors.Wrap(w.Flush())
	}
	return cmd
}

func newModuleUpdateCmd(cfg *platform.Config) *cobra.Command {
	var u modcheck.Updater
	cmd := command.New("update <component>[@<version>]...")
	cmd.Short = "raise components of a meta-package after a test"
	cmd.Long = longModuleUpdateHelp
	cmd.Args = cobra.MinimumNArgs(1)
	cmd.Flags().StringVar(&u.Site, "site", "", "directory of a site that uses the meta-package")
	cmd.Flags().StringVar(&u.Test, "test", "test/cluster.sh", "program in the site that tests a render, which gets its directory")
	if err := cmd.MarkFlagRequired("site"); err != nil {
		panic(err) // The flag is defined above.
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		// Ctrl-C lets the test remove its cluster, and then the copies go.
		ctx, stop := signal.NotifyContext(cmd.Root().Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		exe, err := util.Executable()
		if err != nil {
			return errors.Wrap(err)
		}
		u.Root, u.Holos, u.Stdout, u.Stderr = ".", exe, cfg.Stdout, cfg.Stderr
		return errors.Wrap(u.Update(ctx, args))
	}
	return cmd
}

// table prints rows in columns.
type table struct{ *tabwriter.Writer }

func newTable(w io.Writer, header ...string) table {
	t := table{tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)}
	t.row(header...)
	return t
}

// row prints a row, with a - for each empty cell.
func (t table) row(cells ...string) {
	for i, cell := range cells {
		cells[i] = cmp.Or(cell, "-")
	}
	fmt.Fprintln(t, strings.Join(cells, "\t"))
}
