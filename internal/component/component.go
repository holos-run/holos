package component

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/load"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/component/v1alpha5"
	"github.com/holos-run/holos/internal/component/v1alpha6"
	"github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/util"
	"gopkg.in/yaml.v3"
)

type BuildPlan struct {
	holos.BuildPlan
}

// New returns a new Component used to obtain a BuildPlan.
func New(root string, path string) *Component {
	return &Component{
		Root: root,
		Path: path,
	}
}

// Component implements the holos render component command.
type Component struct {
	// Root represents the cue module root directory.
	Root string
	// Path represents the component path relative to Root.
	Path string
}

// TypeMeta returns the [holos.TypeMeta] of the resource the component produces.
// Useful to discriminate behavior.  If the type meta file does not exist
// TypeMeta returns a v1alpha5 APIVersion BuildPlan Kind.  platformAPIVersion
// is the api version of the platform holding the component, empty when the
// component renders on its own.  In a v1beta1 platform the platform render
// gathers the components without a type meta file into one warning, so
// TypeMeta logs each at debug level only.
func (c *Component) TypeMeta(platformAPIVersion string) (tm holos.TypeMeta, err error) {
	tm, _, err = c.LoadTypeMeta(platformAPIVersion)
	return tm, err
}

// LoadTypeMeta is [Component.TypeMeta] that also reports whether the type
// meta file is missing, so the v1beta1 platform render can name every
// component without one in one warning.
func (c *Component) LoadTypeMeta(platformAPIVersion string) (tm holos.TypeMeta, missing bool, err error) {
	// if typemeta.yaml does not exist, assume v1alpha5 BuildPlan
	tmPath := filepath.Join(c.Root, c.Path, holos.TypeMetaFile)
	if _, err = os.Stat(tmPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return tm, false, errors.Wrap(err)
		}
		switch platformAPIVersion {
		case "v1beta1":
			slog.Debug(fmt.Sprintf("%s: no %s: rendering as v1alpha5", c.Path, holos.TypeMetaFile), "path", tmPath)
		default:
			slog.Debug(fmt.Sprintf("could not load %s assuming v1alpha5", tmPath), "path", tmPath, "err", err)
		}
		tm.APIVersion = "v1alpha5"
		tm.Kind = "BuildPlan"
		return tm, true, nil
	}
	data, err := os.ReadFile(tmPath)
	if err != nil {
		return tm, false, errors.Wrap(err)
	}
	if err = yaml.Unmarshal(data, &tm); err != nil {
		return tm, false, errors.Wrap(err)
	}
	return tm, false, nil
}

// Render renders the component BuildPlan.
func (c *Component) Render(ctx context.Context, writeTo string, stderr io.Writer, concurrency int, tagMap holos.TagMap) error {
	tm, err := c.TypeMeta("")
	if err != nil {
		return errors.Format("could not discriminate component type: %w", err)
	}

	switch tm.APIVersion {
	case "v1beta1":
		if err := c.renderBeta1(ctx, tm, writeTo, stderr, concurrency, tagMap); err != nil {
			return errors.Format("could not render component: %w", err)
		}
	case "v1alpha6":
		if err := c.render(ctx, tm, writeTo, stderr, concurrency, tagMap); err != nil {
			return errors.Format("could not render component: %w", err)
		}
	case "v1alpha5":
		if err := c.renderAlpha5(ctx, writeTo, stderr, concurrency, tagMap); err != nil {
			return errors.Format("could not render v1alpha5 component: %w", err)
		}
	default:
		return errors.Format("unsupported version: %v", tm.APIVersion)
	}
	return nil
}

// BuildPlan returns the BuildPlan for the component.
func (c *Component) BuildPlan(tm holos.TypeMeta, opts holos.BuildOpts, tagMap holos.TagMap) (BuildPlan, error) {
	// Generic build plan wrapper for all api versions.
	var bp BuildPlan
	// All versions allow tags explicitly injected using the --inject flag.
	tags := tagMap.Tags()
	// Tag variables, set only for a v1beta1 component in a v1beta1 platform.
	var tagVars map[string]load.TagVar
	// discriminate the version.
	switch tm.APIVersion {
	case "v1beta1":
		// Prepare runtime build context for injection as a cue tag.
		bc, err := v1beta1.NewBuildContext(opts)
		if err != nil {
			return bp, errors.Format("invalid build context: %w", err)
		}
		buildContextTags, err := bc.Tags()
		if err != nil {
			return bp, errors.Format("could not get build context tag: %w", err)
		}
		// Append the standard tags for the component name, labels, annotations.
		tags = append(tags, opts.Tags...)
		// Append build context tags such as the holos managed temp directory.
		tags = append(tags, buildContextTags...)
		// Offer the component key as the cue tag variable holos_component_key.
		// A tag variable, unlike a tag, fills only the tags that declare it with
		// var=holos_component_key, so a component that leaves the key out still
		// renders, and a tag given with --inject still wins.  Once TagVars is set,
		// a tag naming any other variable fails with "tag variable not found".
		if key := opts.ComponentKey; key != "" {
			tagVars = map[string]load.TagVar{
				core.ComponentKeyTag: {Func: func() (ast.Expr, error) {
					return ast.NewString(key), nil
				}},
			}
		}
		// the version specific task set itself embedded into the wrapper.
		bp = BuildPlan{BuildPlan: &v1beta1.TaskSet{Opts: opts, Reload: func() (cue.Value, error) {
			return v1beta1.BuildValue(c.Root, c.Path, tags, tagVars)
		}}}
	case "v1alpha6":
		// Prepare runtime build context for injection as a cue tag.
		bc, err := v1alpha6.NewBuildContext(opts)
		if err != nil {
			return bp, errors.Format("invalid build context: %w", err)
		}
		buildContextTags, err := bc.Tags()
		if err != nil {
			return bp, errors.Format("could not get build context tag: %w", err)
		}
		// Append the standard tags for the component name, labels, annotations.
		tags = append(tags, opts.Tags...)
		// Append build context tags such as the holos managed temp directory.
		tags = append(tags, buildContextTags...)
		// the version specific build plan itself embedded into the wrapper.
		bp = BuildPlan{BuildPlan: &v1alpha6.BuildPlan{Opts: opts}}
	case "v1alpha5":
		// Append the standard tags for the component name, labels, annotations.
		tags = append(tags, opts.Tags...)
		bp = BuildPlan{BuildPlan: &v1alpha5.BuildPlan{Opts: opts}}
	default:
		return bp, errors.Format("unsupported version: %s", tm.APIVersion)
	}

	inst, err := buildInstance(c.Root, c.Path, tags, tagVars)
	if err != nil {
		return bp, errors.Format("could not load cue instance: %w", err)
	}

	// Get the holos field value from cue.
	v, err := inst.HolosValue()
	if err != nil {
		return bp, errors.Wrap(err)
	}

	// Check the exported apiVersion and kind against typemeta.yaml, which
	// picked the loader.  A v1beta1 TaskSet must match it exactly.  The
	// v1alpha5 and v1alpha6 loaders only refuse a v1beta1 TaskSet, which they
	// would decode into an empty BuildPlan.
	switch tm.APIVersion {
	case "v1beta1":
		if err := v1beta1.CheckTypeMeta(v, tm, c.Root, c.Path); err != nil {
			return bp, err
		}
		if ts, ok := bp.BuildPlan.(*v1beta1.TaskSet); ok {
			ts.Files = v1beta1.Files(inst.value)
		}
	default:
		if err := v1beta1.RejectTaskSet(v, tm, c.Root, c.Path); err != nil {
			return bp, err
		}
		if err := v1beta1.RejectPolicy(v, tm, c.Root, c.Path); err != nil {
			return bp, err
		}
	}

	// Load the BuildPlan from the cue value.
	if err := bp.Load(v); err != nil {
		return bp, errors.Wrap(err)
	}

	return bp, nil
}

// renderBeta1 implements the behavior of holos render component for v1beta1
// components.  It shares no code with the v1alpha6 render below the version
// switch.  A v1beta1 component produces a TaskSet.
func (c *Component) renderBeta1(ctx context.Context, tm holos.TypeMeta, writeTo string, stderr io.Writer, concurrency int, tagMap holos.TagMap) error {
	const wantKind = "TaskSet"
	if tm.Kind != wantKind {
		return errors.Format("unsupported kind: %s, want %s", tm.Kind, wantKind)
	}
	// Honor an absolute write-to as the platform engine does.  The v1alpha5
	// and v1alpha6 renders below keep joining it onto the platform root.
	writeTo, err := v1beta1.RelWriteTo(c.Root, writeTo)
	if err != nil {
		return errors.Wrap(err)
	}
	// temp directory is an important part of the build context.
	tempDir, err := os.MkdirTemp("", "holos.render")
	if err != nil {
		return errors.Format("could not make temp dir: %w", err)
	}
	defer util.Remove(ctx, tempDir)

	// Runtime configuration of the build.
	opts := holos.NewBuildOpts(c.Root, c.Path, writeTo, tempDir)
	opts.Stderr = stderr
	opts.Concurrency = concurrency

	log := logger.FromContext(ctx)
	log.DebugContext(ctx, fmt.Sprintf("rendering %s kind %s version %s", c.Path, tm.Kind, tm.APIVersion), "kind", tm.Kind, "apiVersion", tm.APIVersion, "path", c.Path)

	// Get the TaskSet from cue.
	ts, err := c.BuildPlan(tm, opts, tagMap)
	if err != nil {
		return errors.Wrap(err)
	}
	// Execute the task graph.
	if err := ts.Build(ctx); err != nil {
		return errors.Wrap(err)
	}

	return nil
}

// render implements the behavior of holos render component for v1alpha6
// components.  The typemeta.yaml file located in the component directory must
// be present and is used to discriminate the apiVersion prior to building the
// CUE instance.  Useful to determine which build tags need to be injected
// depending on the apiVersion of the component.
func (c *Component) render(ctx context.Context, tm holos.TypeMeta, writeTo string, stderr io.Writer, concurrency int, tagMap holos.TagMap) error {
	const wantKind = "BuildPlan"
	if tm.Kind != wantKind {
		return errors.Format("unsupported kind: %s, want %s", tm.Kind, wantKind)
	}
	// temp directory is an important part of the build context.
	tempDir, err := os.MkdirTemp("", "holos.render")
	if err != nil {
		return errors.Format("could not make temp dir: %w", err)
	}
	defer util.Remove(ctx, tempDir)

	// Runtime configuration of the build.
	opts := holos.NewBuildOpts(c.Root, c.Path, writeTo, tempDir)
	opts.Stderr = stderr
	opts.Concurrency = concurrency

	log := logger.FromContext(ctx)
	log.DebugContext(ctx, fmt.Sprintf("rendering %s kind %s version %s", c.Path, tm.Kind, tm.APIVersion), "kind", tm.Kind, "apiVersion", tm.APIVersion, "path", c.Path)

	// Get the BuildPlan from cue.
	bp, err := c.BuildPlan(tm, opts, tagMap)
	if err != nil {
		return errors.Wrap(err)
	}
	// Execute the build.
	if err := bp.Build(ctx); err != nil {
		return errors.Wrap(err)
	}

	return nil
}

// renderComponentAlpha5 implements the behavior of holos render component for
// v1alpha5 and earlier.  This method loads the CUE Instance to discriminate the
// apiVersion, which is too late to pass tags properly.
//
// Deprecated: use render() instead
func (c *Component) renderAlpha5(ctx context.Context, writeTo string, stderr io.Writer, concurrency int, tagMap holos.TagMap) error {
	// Manage a temp directory for the build artifacts.  The concrete value is
	// needed prior to exporting the BuildPlan from the CUE instance.
	tempDir, err := os.MkdirTemp("", "holos.render")
	if err != nil {
		return errors.Format("could not make temp dir: %w", err)
	}
	defer util.Remove(ctx, tempDir)

	// Runtime configuration of the build.
	opts := holos.NewBuildOpts(c.Root, c.Path, writeTo, tempDir)
	opts.Stderr = stderr
	opts.Concurrency = concurrency

	tm := holos.TypeMeta{
		Kind:       "BuildPlan",
		APIVersion: "v1alpha5",
	}

	// Get the BuildPlan from cue.
	bp, err := c.BuildPlan(tm, opts, tagMap)
	if err != nil {
		return errors.Wrap(err)
	}

	// Execute the build.
	if err := bp.Build(ctx); err != nil {
		return errors.Wrap(err)
	}

	return nil
}
