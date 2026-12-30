// Package v1beta1 executes one component's [core.TaskSet].  The executor
// derives DAG edges from task inputs/output declarations plus explicit
// dependsOn edges per doc/design/v1beta1/schema.md D1, then executes tasks in
// topological order with bounded concurrency on the scheduler of package dag.
//
// [TaskSet.Build] runs one component on its own, as holos render component
// does.  The platform engine of package
// internal/platform/v1beta1/engine merges every component's [Graph] into one
// platform-wide DAG and runs each task with [TaskSet.Runner]; see
// doc/design/v1beta1/rendering.md.
package v1beta1

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"sync"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/policy"
	"github.com/holos-run/holos/internal/util"
)

var _ holos.BuildPlan = &TaskSet{}

// taskNamePattern validates task names per schema.md D3: an RFC 1123 label.
var taskNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// TaskSet represents a component builder executing one [core.TaskSet].
type TaskSet struct {
	core.TaskSet
	Opts holos.BuildOpts

	// Reload evaluates the component again and returns its root value.  Holos
	// keeps only a copy of the policy, which has no positions, so it reloads
	// the component when the policy refuses an object.
	Reload func() (cue.Value, error)
	// Files are the CUE files of the component, which Load drops.  Without
	// them holos does not trust a copy of the policy.
	Files []*ast.File
	// policy is spec.policy, nil when it has no rule.
	policy *policy.Policy

	// runHook is a test seam wrapping task execution.  When nil, run is called
	// directly.  Tests may instrument or replace run to observe scheduling
	// behavior without executing task bodies.
	runHook func(ctx context.Context, name string, run func(context.Context) error) error

	// saveMu guards saved so concurrent tasks materialize each store path into
	// the shared build temp directory at most once.
	saveMu sync.Mutex
	saved  map[string]error

	// heldMu guards held, the final artifacts of the Artifact tasks that ran,
	// held until every task of the render succeeded.
	heldMu sync.Mutex
	held   []*HeldArtifact
}

// sharedSave materializes a store path into the shared build temp directory at
// most once.  Store paths are write-once and immutable, so the first
// materialization is authoritative; concurrent tasks consuming the same path
// must not race by truncating and rewriting a file another task is reading.
func (b *TaskSet) sharedSave(dir, path string) error {
	b.saveMu.Lock()
	defer b.saveMu.Unlock()
	if b.saved == nil {
		b.saved = make(map[string]error)
	}
	key := dir + "\x00" + path
	if err, ok := b.saved[key]; ok {
		return err
	}
	err := b.Opts.Store.Save(dir, path)
	b.saved[key] = err
	return err
}

// Load loads the TaskSet from a cue value.
func (b *TaskSet) Load(v cue.Value) error {
	defer func() { b.Files = nil }()
	if _, rules := specAndPolicy(v); rules.Exists() {
		return b.loadWithPolicy(v)
	}
	// First validate the value to get better error messages
	if err := v.Validate(cue.Concrete(true)); err != nil {
		return err
	}
	// Decode drops a field core.TaskSet has no field for, and matches field
	// names case-insensitively.  checkFields fails on both, by design, before
	// Decode.
	if err := checkFields(v, reflect.TypeOf(b.TaskSet), b.Opts.Root()); err != nil {
		return errors.Format("component %s: %w", b.Opts.Leaf(), err)
	}

	if err := v.Decode(&b.TaskSet); err != nil {
		// If it's a CUE error, return it unwrapped to preserve CUE's error formatting
		if v.Err() != nil {
			return v.Err()
		}
		return errors.Wrap(err)
	}
	return nil
}

// Export encodes the TaskSet at index idx.  It says that the TaskSet has a
// policy, and does not have the rules.
func (b *TaskSet) Export(idx int, encoder holos.OrderedEncoder) error {
	ts := b.TaskSet
	if b.policy != nil {
		ts.Spec.Policy = make(map[string]any)
		for _, name := range b.policy.Types() {
			ts.Spec.Policy[name] = "rules not shown"
		}
	}
	if err := encoder.Encode(idx, &ts); err != nil {
		return errors.Wrap(err)
	}
	return nil
}

// Build derives the task graph per schema.md D1, then executes tasks in
// topological order with concurrency bounded by Opts.Concurrency.  It writes
// the artifacts only after every task succeeded.  Build runs the component on
// its own: a dependsOn key naming another component's task is an error.
func (b *TaskSet) Build(ctx context.Context) error {
	name := b.Metadata.Name
	log := logger.FromContext(ctx).With(
		"name", name,
		"path", b.Opts.Leaf(),
	)

	msg := fmt.Sprintf("could not build %s", name)
	if b.Spec.Disabled {
		log.WarnContext(ctx, fmt.Sprintf("%s: disabled", msg))
		return nil
	}

	g, err := b.Graph(false)
	if err != nil {
		return errors.Format("%s: %w", msg, err)
	}
	if err := b.LoadFiles(g); err != nil {
		return errors.Format("%s: %w", msg, err)
	}
	if err := b.RecoverSinks(g); err != nil {
		return errors.Format("%s: %w", msg, err)
	}

	d := dag.New()
	id := func(name string) string { return name }
	// The scheduler's error names the task, so each task runs with an ID and
	// its own messages leave the ID out.
	run := func(name string) dag.RunFunc {
		return b.Runner(name, TaskEnv{ID: fmt.Sprintf("%s:%s/%s", b.Opts.Leaf(), b.Metadata.Name, name)})
	}
	if err := g.Schedule(d, id, run); err != nil {
		return errors.Format("%s: %w", msg, err)
	}
	opts := dag.Options{Concurrency: b.Opts.Concurrency}
	if b.runHook != nil {
		opts.Dispatch = func(ctx context.Context, id string, run dag.RunFunc) error {
			return b.runHook(ctx, id, run)
		}
	}
	if err := d.Run(ctx, opts); err != nil {
		return errors.Format("%s: %w", msg, err)
	}
	problems, err := b.ApplyPolicy()
	if err != nil {
		return errors.Format("%s: %w", msg, err)
	}
	if err := policy.Error(problems); err != nil {
		return errors.Format("%s: %w", msg, err)
	}
	if err := b.WriteHeld(ctx); err != nil {
		return errors.Format("%s: %w", msg, err)
	}
	return nil
}

// RecoverSinks applies the recovery rule of rendering.md R8 to the final
// artifact path of every sink of g, before any task runs.  See
// [RecoverArtifact].
func (b *TaskSet) RecoverSinks(g *Graph) error {
	for _, path := range sortedKeys(g.Sinks) {
		if err := RecoverArtifact(filepath.Join(b.Opts.AbsWriteTo(), path)); err != nil {
			return errors.Wrap(err)
		}
	}
	return nil
}

// BuildContext represents a core BuildContext with version specific helper
// methods.
type BuildContext struct {
	core.BuildContext
}

// Tags returns the cue tags injecting the build context into the TaskSet.
func (bc BuildContext) Tags() ([]string, error) {
	tags := make([]string, 0, 1)
	data, err := json.Marshal(bc.BuildContext)
	if err != nil {
		return tags, errors.Format("could not marshall build context to json: %w", err)
	}
	tags = append(tags, fmt.Sprintf("%s=%s", core.BuildContextTag, string(data)))
	return tags, nil
}

// NewBuildContext returns a new BuildContext
func NewBuildContext(opts holos.BuildOpts) (*BuildContext, error) {
	root := opts.Root()
	if !filepath.IsAbs(root) {
		return nil, errors.Format("not an absolute path: %s", root)
	}
	holosExecutable, err := util.Executable()
	if err != nil {
		return nil, errors.Format("could not get holos executable path: %w", err)
	}
	bc := &BuildContext{
		BuildContext: core.BuildContext{
			TempDir:         opts.TempDir(),
			RootDir:         root,
			LeafDir:         opts.Leaf(),
			HolosExecutable: holosExecutable,
		},
	}
	return bc, nil
}
