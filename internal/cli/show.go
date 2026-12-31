package cli

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"

	v1alpha5 "github.com/holos-run/holos/api/core/v1alpha5"
	v1alpha6 "github.com/holos-run/holos/api/core/v1alpha6"
	v1beta1 "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/cli/command"
	"github.com/holos-run/holos/internal/compile"
	componentv1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/platform"
	"github.com/holos-run/holos/internal/platform/v1beta1/engine"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

//go:embed long-show-buildplans.txt
var longShowBuildPlansHelp string

//go:embed long-show-resources.txt
var longShowResourcesHelp string

func NewShowCmd(cfg *platform.Config) (cmd *cobra.Command) {
	cmd = command.New("show")
	cmd.Short = "show a platform, build plans or resources"

	spf := &showPlatform{
		Format: "yaml",
		Out:    cfg.Stdout,
	}
	spCmd := platform.NewCommand(cfg, spf.Run)
	spCmd.Flags().AddFlagSet(cfg.FlagSetTags())
	spCmd.Flags().AddFlagSet(spf.flagSet())
	cmd.AddCommand(spCmd)

	sbp := &showBuildPlans{
		format: "yaml",
		cfg:    cfg,
	}
	sbCmd := platform.NewCommand(cfg, sbp.Run)
	sbCmd.Use = "buildplans"
	sbCmd.Short = "show buildplans"
	sbCmd.Long = longShowBuildPlansHelp
	sbCmd.Aliases = []string{"buildplan", "components", "component"}
	sbCmd.Flags().AddFlagSet(cfg.FlagSet())
	sbCmd.Flags().AddFlagSet(sbp.flagSet())
	cmd.AddCommand(sbCmd)

	sr := &showResources{
		format: "yaml",
		cfg:    cfg,
	}
	srCmd := platform.NewCommand(cfg, sr.Run)
	srCmd.Use = "resources"
	srCmd.Short = "show what a policy is unified with"
	srCmd.Long = longShowResourcesHelp
	srCmd.Args = cobra.MaximumNArgs(1) // the output is one document
	srCmd.Flags().AddFlagSet(cfg.FlagSet())
	srCmd.Flags().AddFlagSet(sr.flagSet())
	cmd.AddCommand(srCmd)
	return cmd
}

type showPlatform struct {
	Format string
	Out    io.Writer
}

func (s *showPlatform) flagSet() *pflag.FlagSet {
	fs := pflag.NewFlagSet("", pflag.ContinueOnError)
	fs.StringVar(&s.Format, "format", "yaml", "yaml or json format")
	return fs
}

func (s *showPlatform) Run(ctx context.Context, p *platform.Platform) error {
	encoder, err := holos.NewEncoder(s.Format, s.Out)
	if err != nil {
		return errors.Wrap(err)
	}
	defer encoder.Close()
	return errors.Wrap(p.Export(encoder))
}

type showBuildPlans struct {
	format string
	cfg    *platform.Config
}

func (s *showBuildPlans) flagSet() *pflag.FlagSet {
	fs := pflag.NewFlagSet("", pflag.ContinueOnError)
	fs.StringVar(&s.format, "format", "yaml", "yaml or json format")
	return fs
}

func (s *showBuildPlans) Run(ctx context.Context, p *platform.Platform) error {
	components := p.Select(s.cfg.ComponentSelectors...)
	reqs := make([]compile.BuildPlanRequest, len(components))

	for idx, c := range components {
		tags, err := c.Tags()
		if err != nil {
			return errors.Wrap(err)
		}
		reqs[idx] = compile.BuildPlanRequest{
			APIVersion: "v1alpha6",
			Kind:       "BuildPlanRequest",
			Root:       p.Root(),
			Leaf:       c.Path(),
			WriteTo:    s.cfg.WriteTo,
			TempDir:    "${TMPDIR_PLACEHOLDER}",
			Tags:       tags,
		}
		// Only a component of a v1beta1 platform has a component key.
		if k, ok := c.(componentv1beta1.ComponentKeyer); ok && p.APIVersion() == "v1beta1" {
			reqs[idx].ComponentKey = k.ComponentKey()
		}
	}

	resp, err := compile.Compile(ctx, s.cfg.Concurrency, reqs)
	if err != nil {
		return errors.Wrap(err)
	}

	encoder, err := holos.NewEncoder(s.format, s.cfg.Stdout)
	if err != nil {
		return errors.Wrap(err)
	}

	for _, buildPlanResponse := range resp {
		var tm holos.TypeMeta
		if err := json.Unmarshal(buildPlanResponse.RawMessage, &tm); err != nil {
			return errors.Format("could not discriminate type meta: %w", err)
		}
		// Each version checks its own kind.  v1beta1 replaces the BuildPlan kind
		// with TaskSet.
		var buildPlan any
		switch tm.APIVersion {
		case "v1alpha5":
			if err := checkKind(tm, "BuildPlan"); err != nil {
				return err
			}
			buildPlan = &v1alpha5.BuildPlan{}
		case "v1alpha6":
			if err := checkKind(tm, "BuildPlan"); err != nil {
				return err
			}
			buildPlan = &v1alpha6.BuildPlan{}
		case "v1beta1":
			if err := checkKind(tm, "TaskSet"); err != nil {
				return err
			}
			buildPlan = &v1beta1.TaskSet{}
		default:
			if err := checkKind(tm, "BuildPlan"); err != nil {
				return err
			}
			slog.WarnContext(ctx, fmt.Sprintf("unknown BuildPlan APIVersion %s: assuming v1alpha6 schema", tm.APIVersion))
			buildPlan = &v1alpha6.BuildPlan{}
		}

		if err := json.Unmarshal(buildPlanResponse.RawMessage, buildPlan); err != nil {
			return errors.Wrap(err)
		}
		if err := encoder.Encode(buildPlan); err != nil {
			return errors.Wrap(err)
		}
	}

	return nil
}

type showResources struct {
	format string
	cfg    *platform.Config
}

func (s *showResources) flagSet() *pflag.FlagSet {
	fs := pflag.NewFlagSet("", pflag.ContinueOnError)
	fs.StringVar(&s.format, "format", "yaml", "yaml or json format")
	return fs
}

// Run prints one struct with the resources of each selected component by its key.
func (s *showResources) Run(ctx context.Context, p *platform.Platform) error {
	if p.APIVersion() != "v1beta1" {
		return errors.Format("a %s platform has no policy: holos show resources needs a v1beta1 platform", p.APIVersion())
	}
	encoder, err := holos.NewEncoder(s.format, s.cfg.Stdout)
	if err != nil {
		return errors.Wrap(err)
	}
	resources, err := engine.Resources(ctx, engine.Config{
		Root:        p.Root(),
		WriteTo:     s.cfg.WriteTo,
		Concurrency: s.cfg.Concurrency,
		TagMap:      s.cfg.TagMap,
		Stderr:      s.cfg.Stderr,
	}, p.Select(s.cfg.ComponentSelectors...))
	if err != nil {
		return err
	}
	if err := encoder.Encode(resources); err != nil {
		return errors.Wrap(err)
	}
	return errors.Wrap(encoder.Close())
}

// checkKind returns an error when tm is not of kind want.
func checkKind(tm holos.TypeMeta, want string) error {
	if tm.Kind != want {
		return errors.Format("invalid kind %s: must be %s", tm.Kind, want)
	}
	return nil
}
