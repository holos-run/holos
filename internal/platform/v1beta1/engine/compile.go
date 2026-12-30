package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/load"
	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/component"
	"github.com/holos-run/holos/internal/component/v1alpha5"
	"github.com/holos-run/holos/internal/component/v1alpha6"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/identity"
	"github.com/holos-run/holos/internal/logger"
	"golang.org/x/sync/errgroup"
)

// platformAPIVersion is the api version of every platform the engine renders.
const platformAPIVersion = "v1beta1"

// compile compiles every component in a goroutine with its own cue.Context,
// at most Config.Concurrency at a time (R9).  components is sorted by
// component key.  A failure skips the components after it in that order that
// have not started, never one before it, so the error reported is always the
// one of the smallest component key that fails, whatever the timing.  The
// components without typemeta.yaml among those that compiled, or failed to,
// get one warning before any compile error returns.
func (e *engine) compile(ctx context.Context, components []holos.Component) ([]*unit, error) {
	units := make([]*unit, len(components))
	errs := make([]error, len(components))
	// failed holds the smallest index that failed, len(components) if none.
	var failed atomic.Int64
	failed.Store(int64(len(components)))

	var eg errgroup.Group
	eg.SetLimit(max(1, e.cfg.Concurrency))
	for idx, c := range components {
		eg.Go(func() error {
			if int64(idx) > failed.Load() {
				return nil
			}
			if err := ctx.Err(); err != nil {
				errs[idx] = err
				return nil
			}
			units[idx], errs[idx] = e.compileOne(c)
			if errs[idx] != nil {
				for cur := failed.Load(); int64(idx) < cur; cur = failed.Load() {
					if failed.CompareAndSwap(cur, int64(idx)) {
						break
					}
				}
			}
			return nil
		})
	}
	_ = eg.Wait()
	// Warn before any compile error, which the user fixes first, so the
	// warning is not hidden until then.
	warnNoTypeMeta(ctx, units)
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return units, nil
}

// warnNoTypeMeta logs one warning naming, sorted, the path of every
// component that has no typemeta.yaml and so renders as v1alpha5.  Component
// instances sharing a path are named once.
func warnNoTypeMeta(ctx context.Context, units []*unit) {
	var paths []string
	for _, u := range units {
		if u != nil && u.noTypeMeta {
			paths = append(paths, u.path)
		}
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	const fix = "add " + holos.TypeMetaFile + " with the component's apiVersion to silence this"
	var msg string
	switch len(paths) {
	case 0:
		return
	case 1:
		msg = fmt.Sprintf("%s: no %s: rendering as v1alpha5; %s", paths[0], holos.TypeMetaFile, fix)
	default:
		msg = fmt.Sprintf("%d components have no %s: rendering as v1alpha5: %s; %s", len(paths), holos.TypeMetaFile, strings.Join(paths, ", "), fix)
	}
	logger.FromContext(ctx).WarnContext(ctx, msg, "paths", paths)
}

// compileOne compiles one component into a unit.
func (e *engine) compileOne(c holos.Component) (*unit, error) {
	com, ok := c.(*v1beta1.Component)
	if !ok {
		return nil, surface(errors.Format("could not compile %s: not a v1beta1 platform component", c.Describe()))
	}
	u, err := e.newUnit(com)
	if err != nil {
		return nil, surface(errors.Format("could not compile component %s: %w", com.Key, err))
	}
	if err := e.load(u, c); err != nil {
		// The unit goes back with the error so the render still warns
		// about a missing typemeta.yaml.
		return u, surface(annotate("could not compile component "+u.key, err))
	}
	return u, nil
}

// newUnit makes the unit of a component with its own build temp directory,
// build options and stderr writer.  The platform root is passed explicitly:
// nothing in the engine reads the working directory.
func (e *engine) newUnit(c *v1beta1.Component) (*unit, error) {
	tempDir, err := os.MkdirTemp("", "holos.render")
	if err != nil {
		return nil, errors.Format("could not make temp dir: %w", err)
	}
	e.trackTempDir(tempDir)
	u := &unit{
		key:      c.Key,
		path:     c.Path(),
		describe: c.Describe(),
		stderr:   newLineWriter(e.cfg.Stderr, e.stderrMu, c.Key+": "),

		policyRequired: c.PolicyRequired(),
		policyModeLine: c.PolicyModeLine,
	}
	u.opts = holos.NewBuildOpts(e.cfg.Root, u.path, e.cfg.WriteTo, tempDir)
	u.opts.Stderr = u.stderr
	u.opts.Concurrency = e.cfg.Concurrency
	u.opts.ComponentKey = c.Key
	return u, nil
}

// tags returns the cue tags of a component: the platform --inject tags, then
// the component's own tags, which override a platform tag of the same name.
// holos render platform passed both to holos render component with --inject,
// so this is the same set of tags.
func (e *engine) tags(c holos.Component) ([]string, error) {
	tagMap := make(holos.TagMap)
	for _, tag := range e.cfg.TagMap.Tags() {
		if err := tagMap.Set(tag); err != nil {
			return nil, errors.Wrap(err)
		}
	}
	tags, err := c.Tags()
	if err != nil {
		return nil, errors.Wrap(err)
	}
	for _, tag := range tags {
		if err := tagMap.Set(tag); err != nil {
			return nil, errors.Wrap(err)
		}
	}
	return tagMap.Tags(), nil
}

// load discriminates the component's api version and loads its TaskSet or
// BuildPlan.  Each version has its own case.
func (e *engine) load(u *unit, c holos.Component) error {
	// A missing file reads as v1alpha5.  The render warns once for every
	// component without one ([warnNoTypeMeta]).
	tm, missing, err := (&component.Component{Root: e.cfg.Root, Path: u.path}).LoadTypeMeta(platformAPIVersion)
	if err != nil {
		return errors.Format("could not discriminate component type: %w", err)
	}
	u.noTypeMeta = missing
	tags, err := e.tags(c)
	if err != nil {
		return err
	}
	switch tm.APIVersion {
	case "v1beta1":
		return e.loadTaskSet(u, tm, tags)
	case "v1alpha6":
		return e.loadAlpha6(u, tm, tags)
	case "v1alpha5":
		return e.loadAlpha5(u, tm, tags)
	default:
		return errors.Format("unsupported version: %v", tm.APIVersion)
	}
}

// loadTaskSet loads a v1beta1 component's TaskSet.  The component key is
// offered as the cue tag variable holos_component_key (schema.md D3).
func (e *engine) loadTaskSet(u *unit, tm holos.TypeMeta, tags []string) error {
	if tm.Kind != "TaskSet" {
		return errors.Format("unsupported kind: %s, want TaskSet", tm.Kind)
	}
	bc, err := v1beta1.NewBuildContext(u.opts)
	if err != nil {
		return errors.Format("invalid build context: %w", err)
	}
	bcTags, err := bc.Tags()
	if err != nil {
		return errors.Format("could not get build context tag: %w", err)
	}
	tags = append(tags, bcTags...)
	var tagVars map[string]load.TagVar
	if key := u.key; key != "" {
		tagVars = map[string]load.TagVar{
			core.ComponentKeyTag: {Func: func() (ast.Expr, error) {
				return ast.NewString(key), nil
			}},
		}
	}
	ts := &v1beta1.TaskSet{Opts: u.opts, Reload: func() (cue.Value, error) {
		return v1beta1.BuildValue(u.opts.Root(), u.path, tags, tagVars)
	}}
	hv, err := loadValue(u, tm, tags, tagVars, ts)
	if err != nil {
		return err
	}
	u.taskSet = ts
	return u.exportTasks(hv)
}

// exportTasks keeps the JSON that cue exports for each task of the TaskSet,
// decoded with UseNumber: the options of a task identity come from it, not
// from the Go structs it decodes into (identity.md I4).
func (u *unit) exportTasks(hv cue.Value) error {
	tasks := hv.LookupPath(cue.ParsePath("spec.tasks"))
	if !tasks.Exists() {
		return nil
	}
	data, err := tasks.MarshalJSON()
	if err != nil {
		return errors.Format("could not export tasks: %w", err)
	}
	if err := identity.Decode(data, &u.exported); err != nil {
		return errors.Format("could not decode exported tasks: %w", err)
	}
	return nil
}

// loadAlpha6 loads a v1alpha6 component's BuildPlan for an opaque node.
func (e *engine) loadAlpha6(u *unit, tm holos.TypeMeta, tags []string) error {
	if tm.Kind != "BuildPlan" {
		return errors.Format("unsupported kind: %s, want BuildPlan", tm.Kind)
	}
	bc, err := v1alpha6.NewBuildContext(u.opts)
	if err != nil {
		return errors.Format("invalid build context: %w", err)
	}
	bcTags, err := bc.Tags()
	if err != nil {
		return errors.Format("could not get build context tag: %w", err)
	}
	e.hookLegacy(u)
	bp := &v1alpha6.BuildPlan{Opts: u.opts}
	if _, err := loadValue(u, tm, append(tags, bcTags...), nil, bp); err != nil {
		return err
	}
	u.buildPlan = bp
	return nil
}

// loadAlpha5 loads a v1alpha5 component's BuildPlan for an opaque node.
func (e *engine) loadAlpha5(u *unit, tm holos.TypeMeta, tags []string) error {
	e.hookLegacy(u)
	bp := &v1alpha5.BuildPlan{Opts: u.opts}
	if _, err := loadValue(u, tm, tags, nil, bp); err != nil {
		return err
	}
	u.buildPlan = bp
	return nil
}

// hookLegacy gives an opaque node's BuildPlan the store that checks and holds
// each final artifact file it writes, before the BuildPlan copies the
// build options.
func (e *engine) hookLegacy(u *unit) {
	u.opts.Store = &legacyStore{Store: u.opts.Store, writeTo: filepath.Clean(u.opts.AbsWriteTo()), unit: u, files: &e.written}
}

// loadValue evaluates the component's cue instance with the lock-free loader
// of the v1beta1 case, checks the apiVersion and kind its holos field exports
// against tm, the type meta that picked the loader, loads the field into bp
// and returns it.  A v1beta1 TaskSet must match tm exactly
// ([v1beta1.CheckTypeMeta]); a v1alpha5 or v1alpha6 opaque node refuses only a
// v1beta1 TaskSet ([v1beta1.RejectTaskSet]), as holos render component does,
// so a legacy component that renders today renders under the engine.
func loadValue(u *unit, tm holos.TypeMeta, tags []string, tagVars map[string]load.TagVar, bp holos.BuildPlan) (cue.Value, error) {
	v, err := v1beta1.BuildValue(u.opts.Root(), u.path, tags, tagVars)
	if err != nil {
		return cue.Value{}, errors.Format("could not load cue instance: %w", err)
	}
	hv, err := v1beta1.HolosValue(v, u.path)
	if err != nil {
		return cue.Value{}, errors.Wrap(err)
	}
	check := v1beta1.RejectTaskSet
	if tm.APIVersion == "v1beta1" {
		check = v1beta1.CheckTypeMeta
	}
	if err := check(hv, tm, u.opts.Root(), u.path); err != nil {
		return cue.Value{}, err
	}
	if err := v1beta1.RejectPolicy(hv, tm, u.opts.Root(), u.path); err != nil {
		return cue.Value{}, err
	}
	if ts, ok := bp.(*v1beta1.TaskSet); ok {
		ts.Files = v1beta1.Files(v)
	}
	if err := bp.Load(hv); err != nil {
		return cue.Value{}, errors.Wrap(err)
	}
	return hv, nil
}
