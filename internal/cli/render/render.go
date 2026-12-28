package render

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/holos-run/holos/internal/cli/command"
	"github.com/holos-run/holos/internal/component"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/modcheck"
	"github.com/holos-run/holos/internal/platform"
	"github.com/holos-run/holos/internal/platform/v1beta1/engine"
	"github.com/holos-run/holos/internal/util"
	"github.com/spf13/cobra"
)

func New(cfg *holos.Config) *cobra.Command {
	cmd := command.New("render")
	cmd.Args = cobra.NoArgs
	cmd.Short = "render platforms and components to manifest files"
	cmd.AddCommand(NewRenderPlatformCommand(cfg, platform.NewConfig()))
	cmd.AddCommand(component.NewCommand(component.NewConfig()))
	return cmd
}

func NewRenderPlatformCommand(cfg *holos.Config, pcfg *platform.Config) (cmd *cobra.Command) {
	rp := &renderPlatform{cfg: cfg, pcfg: pcfg}
	cmd = platform.NewCommand(pcfg, rp.Run)
	cmd.Short = "render an entire platform"
	cmd.Long = longRenderPlatformHelp
	cmd.Flags().AddFlagSet(pcfg.FlagSet())
	cmd.Flags().BoolVar(&rp.noPrune, "no-prune", false, "keep the stale files of a v1beta1 platform for this render; the next render prunes them")
	return cmd
}

//go:embed long-render-platform.txt
var longRenderPlatformHelp string

// renderPlatform implements the holos render platform command.
type renderPlatform struct {
	cfg  *holos.Config
	pcfg *platform.Config
	// noPrune skips pruning for one render of a v1beta1 platform.
	noPrune bool
}

// Run executes the holos render component command concurrently for each
// platform component.  The overall approach is to marshal the component into
// cue tags, pass the log level and format, then execute the command as a sub
// process.
//
// Note that the marshalling of component fields through the argument vector has
// been quite awkward to maintain.  Consider refactoring to an approach of
// marshaling the entire component structure via stdin to a sub process that
// returns a build plan on stdout.  The purpose of using a sub process is to
// execute cue concurrently.  Cue is not safe for concurrent use within the same
// process.
func (r *renderPlatform) Run(ctx context.Context, p *platform.Platform) error {
	if modcheck.SumMissing(p.Root()) {
		logger.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("the modules are not checked: there is %s and no %s: run holos module check", modcheck.KeysFile, modcheck.SumFile))
	}
	// A v1beta1 platform renders in this process as one platform-wide DAG.
	// See doc/design/v1beta1/rendering.md.  Other platforms keep one holos
	// render component subprocess per component.
	if p.APIVersion() == "v1beta1" {
		return r.runBeta1(ctx, p)
	}
	if r.noPrune {
		logger.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("ignored --no-prune: a %s platform prunes nothing", p.APIVersion()), "apiVersion", p.APIVersion())
	}
	prefixArgs := []string{
		"--log-level", r.cfg.LogConfig().Level(),
		"--log-format", r.cfg.LogConfig().Format(),
	}

	opts := platform.BuildOpts{
		PerComponentFunc: func(ctx context.Context, i int, c holos.Component) error {
			select {
			case <-ctx.Done():
				return errors.Wrap(ctx.Err())
			default:
				args := make([]string, 0, 100)
				args = append(args, prefixArgs...)
				args = append(args, "render", "component")
				// Add the write-to flag
				args = append(args, "--write-to", r.pcfg.WriteTo)
				// holos render platform --inject tags
				for _, tag := range r.pcfg.TagMap.Tags() {
					args = append(args, "--inject", tag)
				}
				// component tags (name, labels, annotations)
				if tags, err := c.Tags(); err != nil {
					return errors.Wrap(err)
				} else {
					for _, tag := range tags {
						args = append(args, "--inject", tag)
					}
				}
				// component path
				args = append(args, c.Path())

				// Get current executable path.
				holosPath, err := util.Executable()
				if err != nil {
					return errors.Wrap(err)
				}

				// Run holos render component ...
				if _, err := util.RunCmdA(ctx, r.pcfg.Stderr, holosPath, args...); err != nil {
					return errors.Format("could not render component: %w", err)
				}
			}
			return nil
		},
		InfoEnabled: true,
	}

	return errors.Wrap(p.Build(ctx, opts))
}

// runBeta1 renders the selected components of a v1beta1 platform with the
// platform DAG engine.
func (r *renderPlatform) runBeta1(ctx context.Context, p *platform.Platform) error {
	cfg := engine.Config{
		Root:        p.Root(),
		WriteTo:     r.pcfg.WriteTo,
		Concurrency: r.pcfg.Concurrency,
		TagMap:      r.pcfg.TagMap,
		Stderr:      r.pcfg.Stderr,
		Subset:      len(r.pcfg.ComponentSelectors) > 0,
		NoPrune:     r.noPrune,
		// Signed packages can ask for the same object, so a site that checks
		// its modules checks this too.
		UniqueObjects: modcheck.HasSum(p.Root()),
	}
	return engine.Render(ctx, cfg, p.Select(r.pcfg.ComponentSelectors...))
}
