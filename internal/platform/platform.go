package platform

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	cueapi "cuelang.org/go/cue"
	cueerrors "cuelang.org/go/cue/errors"
	"cuelang.org/go/cue/token"

	"github.com/holos-run/holos/internal/cli/command"
	"github.com/holos-run/holos/internal/cue"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/platform/v1alpha5"
	"github.com/holos-run/holos/internal/platform/v1alpha6"
	"github.com/holos-run/holos/internal/platform/v1beta1"
	"github.com/holos-run/holos/internal/util"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"
)

func New(cfg *Config, root, leaf string) *Platform {
	return &Platform{
		cfg:  cfg,
		root: root,
		leaf: leaf,
	}
}

// NewCommand returns a new platform command wired to cfg.  Flags are not wired
// to cfg automatically to allow callers to compose behavior as needed.  Use
// cmd.Flags().AddFlagSet(cfg.FlagSet()) to wire them up.
func NewCommand(cfg *Config, run func(context.Context, *Platform) error) *cobra.Command {
	cmd := command.New("platform")
	cmd.Short = "process a platform resource"
	cmd.Args = cobra.MinimumNArgs(0)
	cmd.SetOut(cfg.Stdout)
	cmd.SetErr(cfg.Stderr)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Root().Context()
		wd, err := os.Getwd()
		if err != nil {
			return errors.Format("could not get current directory: %w", err)
		}
		if len(args) == 0 {
			args = append(args, "platform")
		}
		for _, leaf := range args {
			if filepath.IsAbs(leaf) {
				wd, leaf, err = util.FindRootLeaf(leaf)
				if err != nil {
					return errors.Wrap(err)
				}
			}
			p := New(cfg, wd, leaf)
			if err := p.Load(ctx); err != nil {
				return errors.Format("could not load %s: %w", leaf, err)
			}
			if err := run(ctx, p); err != nil {
				return errors.Wrap(err)
			}
		}
		return nil
	}
	return cmd
}

func NewConfig() *Config {
	cfg := &Config{
		Concurrency: runtime.NumCPU(),
		TagMap:      make(holos.TagMap),
		WriteTo:     os.Getenv(holos.WriteToEnvVar),
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
	}
	if cfg.WriteTo == "" {
		cfg.WriteTo = holos.WriteToDefault
	}
	return cfg
}

type Config struct {
	// ComponentSelectors select platform components to process.
	ComponentSelectors holos.Selectors
	// TagMap represents cue tags to inject.
	TagMap holos.TagMap
	// Concurrency represents the number of subcommands to execute concurrently.
	Concurrency int
	// WriteTo represents the output base directory for rendered artifacts.
	WriteTo string
	// Stdout represents the standard output pipe.
	Stdout io.Writer
	// Stderr represents the standard error pipe.  Used to copy stderr output from
	// subcommands.
	Stderr io.Writer
}

func (c *Config) FlagSetTags() *pflag.FlagSet {
	fs := pflag.NewFlagSet("", pflag.ContinueOnError)
	fs.VarP(c.TagMap, "inject", "t", holos.TagMapHelp)
	return fs
}

func (c *Config) FlagSet() *pflag.FlagSet {
	fs := c.FlagSetTags()
	fs.VarP(&c.ComponentSelectors, "selector", "l", "label selector (e.g. label==string,label!=string)")
	fs.IntVar(&c.Concurrency, "concurrency", c.Concurrency, "number of concurrent build steps")
	fs.StringVar(&c.WriteTo, "write-to", c.WriteTo, fmt.Sprintf("write to directory (%s)", holos.WriteToEnvVar))
	return fs
}

// SupportedVersions lists the platform api versions holos loads.
var SupportedVersions = []string{"v1alpha5", "v1alpha6", "v1beta1"}

type Platform struct {
	holos.Platform
	cfg        *Config
	root       string
	leaf       string
	apiVersion string
}

// APIVersion returns the api version of the loaded platform: v1alpha5 when the
// platform has no typemeta.yaml file.  Empty before Load.
func (p *Platform) APIVersion() string {
	return p.apiVersion
}

// Root returns the platform root directory.
func (p *Platform) Root() string {
	return p.root
}

// Load discriminates the api version then loads the platform configuration by
// building a cue instance.
func (p *Platform) Load(ctx context.Context) error {
	tags := p.cfg.TagMap.Tags()

	tm, err := cue.TypeMeta(p.root, p.leaf)
	if err != nil {
		return errors.Wrap(err)
	}

	// A platform without a typemeta.yaml file is v1alpha5.
	typeMetaVersion := tm.APIVersion
	if tm.APIVersion == "" {
		tm.APIVersion = "v1alpha5"
	}

	// The type meta switch is the compatibility boundary.  Each version has its
	// own case and its own loader.  See CLAUDE.md and
	// doc/design/v1beta1/README.md.
	switch tm.APIVersion {
	case "v1alpha5":
		p.Platform = &v1alpha5.Platform{}
	case "v1alpha6":
		p.Platform = &v1alpha6.Platform{}
	case "v1beta1":
		// v1beta1 has its own loader, which fails on a bottom platform.
		pl := &v1beta1.Platform{}
		p.Platform = pl
		p.apiVersion = tm.APIVersion
		return errors.Wrap(pl.LoadDir(p.root, p.leaf, tags))
	default:
		path := filepath.Join(p.root, p.leaf, holos.TypeMetaFile)
		return errors.Format("%s: unsupported apiVersion %q: supported versions are %s", path, tm.APIVersion, strings.Join(SupportedVersions, ", "))
	}
	p.apiVersion = tm.APIVersion

	inst, err := cue.BuildInstance(p.root, p.leaf, tags)
	if err != nil {
		return errors.Format("could not build cue instance: %w", err)
	}
	val, err := inst.HolosValue()
	if err != nil {
		return errors.Format("could not get holos field value: %w", err)
	}
	if err := checkComponentsStruct(val, filepath.Join(p.root, p.leaf, holos.TypeMetaFile), typeMetaVersion, tm.APIVersion); err != nil {
		return err
	}
	if err := p.Platform.Load(val); err != nil {
		return errors.Wrap(err)
	}

	return nil
}

// checkComponentsStruct fails when spec.components of a v1alpha5 or v1alpha6
// platform value v is a struct.  A struct keyed by component key is the shape
// of a v1beta1 platform (doc/design/v1beta1/schema.md D3), and the v1alpha5
// and v1alpha6 loaders decode a list, so the load would fail with CUE's decode
// error, which prints the whole struct: 97 KB, twice, for holos-run/distro.
// This happens when a platform moved to v1beta1 but its typemeta.yaml did not.
// Any struct fails that decode, so a platform that loads today never reaches
// this error.  The error names the type meta file and what to change, with the
// CUE positions of spec.components, and never prints the value.  typeMetaVersion
// is the apiVersion the file gives, empty when there is no file, and
// apiVersion the version holos read the platform as.
func checkComponentsStruct(v cueapi.Value, typeMetaPath, typeMetaVersion, apiVersion string) error {
	components := v.LookupPath(cueapi.ParsePath("spec.components"))
	if !components.Exists() || components.IncompleteKind() != cueapi.StructKind {
		return nil
	}
	var positions []token.Pos
	add := func(pos token.Pos) {
		if pos.IsValid() && !slices.Contains(positions, pos) {
			positions = append(positions, pos)
		}
	}
	add(components.Pos())
	if op, args := components.Expr(); op == cueapi.AndOp {
		for _, arg := range args {
			add(arg.Pos())
		}
	}
	add(v.Pos())
	var msg string
	if typeMetaVersion == "" {
		msg = fmt.Sprintf("spec.components is a struct keyed by component key, the v1beta1 platform shape, "+
			"but there is no %s, so holos reads the platform as %s, whose platform lists its components: "+
			"add it with kind: Platform and apiVersion: v1beta1, which holos v0.107.0 or later renders "+
			"(see the v1beta1 upgrade guide)", typeMetaPath, apiVersion)
	} else {
		msg = fmt.Sprintf("spec.components is a struct keyed by component key, the v1beta1 platform shape, "+
			"but %s says apiVersion %s, whose platform lists its components: "+
			"set apiVersion: v1beta1 in it, which holos v0.107.0 or later renders "+
			"(see the v1beta1 upgrade guide)", typeMetaPath, apiVersion)
	}
	return &positionsError{msg: msg, detail: "spec.components is a struct at", positions: positions}
}

// positionsError is a CUE error with a message and the positions that
// contributed to it, so holos prints it like the CUE errors it reports: the
// message, then the positions headed by detail.
type positionsError struct {
	msg       string
	detail    string
	positions []token.Pos
}

var _ cueerrors.Error = &positionsError{}

func (e *positionsError) Error() string { return e.msg }

func (e *positionsError) Position() token.Pos {
	if len(e.positions) == 0 {
		return token.NoPos
	}
	return e.positions[0]
}

func (e *positionsError) InputPositions() []token.Pos { return e.positions }

func (e *positionsError) Path() []string { return nil }

func (e *positionsError) Msg() (string, []any) { return "%s", []any{e.detail} }

// BuildOpts represents build options when processing the components in a
// platform.
type BuildOpts struct {
	PerComponentFunc func(context.Context, int, holos.Component) error
	InfoEnabled      bool
}

// Build calls [opts.PerComponentFunc] for each platform component.
func (p *Platform) Build(ctx context.Context, opts BuildOpts) error {
	limit := max(1, p.cfg.Concurrency)
	parentStart := time.Now()
	components := p.Select(p.cfg.ComponentSelectors...)
	total := len(components)

	g, ctx := errgroup.WithContext(ctx)
	// Limit the number of concurrent goroutines due to CUE memory usage concerns
	// while rendering components.  One more for the producer.
	g.SetLimit(limit + 1)
	// Spawn a producer because g.Go() blocks when the group limit is reached.
	g.Go(func() error {
		for idx := range components {
			select {
			case <-ctx.Done():
				return errors.Wrap(ctx.Err())
			default:
				// Capture idx to avoid issues with closure.  Fixed in Go 1.22.
				idx := idx
				component := components[idx]
				// Worker go routine. Blocks if limit has been reached.
				g.Go(func() error {
					select {
					case <-ctx.Done():
						return errors.Wrap(ctx.Err())
					default:
						start := time.Now()
						log := logger.FromContext(ctx).With("num", idx+1, "total", total)
						if err := opts.PerComponentFunc(ctx, idx, component); err != nil {
							return errors.Wrap(err)
						}
						duration := time.Since(start)
						msg := fmt.Sprintf("rendered %s in %s", component.Describe(), duration)
						if opts.InfoEnabled {
							log.InfoContext(ctx, msg, "duration", duration)
						} else {
							log.DebugContext(ctx, msg, "duration", duration)
						}
						return nil
					}
				})
			}
		}
		return nil
	})

	// Wait for completion and return the first error (if any)
	if err := g.Wait(); err != nil {
		return err
	}

	duration := time.Since(parentStart)
	msg := fmt.Sprintf("rendered platform in %s", duration)
	if opts.InfoEnabled {
		logger.FromContext(ctx).InfoContext(ctx, msg, "duration", duration)
	} else {
		logger.FromContext(ctx).DebugContext(ctx, msg, "duration", duration)
	}
	return nil
}
