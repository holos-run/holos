// Package engine renders a v1beta1 platform as one platform-wide DAG, Phase 2
// of doc/design/v1beta1/rendering.md.
//
// [Render] runs five steps:
//
//  1. Compile.  Each selected component compiles in a goroutine with its own
//     cue.Context, at most Config.Concurrency at a time (R9).  A v1beta1
//     component yields a TaskSet; a v1alpha5 or v1alpha6 component yields a
//     BuildPlan (rendering-migration.md).  A component whose policyMode is
//     "Required" has to have a policy (resources.md V3).
//  2. Merge.  Every TaskSet task joins one [dag.Graph] under its canonical ID
//     <component-key>:<task-name>, each component keeps its own artifact
//     store, so store keys are the pair of component key and store path, and
//     a dependsOn key holding a colon becomes a cross-component edge (step 2,
//     schema.md D3).  A BuildPlan becomes one opaque node named by its
//     component key.  Every final artifact path, a BuildPlan's declared paths
//     included, joins one platform-wide collision check.  Two or
//     more BuildPlans may share a declared path, and a file two of them
//     write fails the render as it is written.
//  3. Vendor.  Each Helm task whose chart is not committed gets a pull task
//     under the reserved component key holos.internal (step 3, R6).  Helm
//     tasks with helm.pull.dedupe true share the pull task of (repository
//     url, chart name, chart version), or of helm.pull.identity when set;
//     with dedupe false each has its own (identity.md I10).
//  4. Run.  The graph runs with Kahn's algorithm over a min-heap ready queue
//     by canonical ID, at most Config.Concurrency nodes at a time, failing
//     fast with the failed node's ID (step 4, R7, R8).  A task with dedupe
//     true shares one run with the tasks of its identity, each getting a
//     copy of the output (identity.md).  The identity is the task's user
//     identity, namespaced by kind, or else computed from its kind, options
//     and input bytes when it runs.  Tasks with dedupe false, Artifact
//     sinks, tasks holos cannot hash, and opaque nodes run alone.  A Command
//     or a Kustomize task that may read more than its inputs fails when it
//     sets dedupe without identity.
//  5. Write.  Holos holds each artifact in memory and writes none until every
//     task succeeded, then writes them (R8); see
//     [v1beta1.TaskSet.WriteHeld] and [v1beta1.RecoverArtifact].  Before that
//     it unifies them with the policy of their component (resources.md); see
//     [v1beta1.TaskSet.ApplyPolicy].  It reports the names in the policies
//     that select nothing, see [policy.Unused].  With Config.UniqueObjects it then
//     checks that no two components have the same Kubernetes object.  The previous manifest is read and checked
//     after the components compile and before any task runs.  Once the
//     artifacts are written, holos deletes the files the previous manifest
//     lists for a selected component that this render did not write (F7),
//     then writes holos.manifest.json and its sidecar
//     holos.manifest.json.sha256 at the root of the write-to directory
//     (manifest.md).  With Config.NoPrune holos deletes nothing and the new
//     manifest keeps the stale entries.
//     A failed render writes and prunes nothing and leaves the previous
//     manifest.
//
// After the components compiled, the render takes an exclusive lock on the
// write-to directory ([manifest.Lock]) and holds it from before it reads the
// previous manifest until it wrote the sidecar, so a second holos process
// waits for it.
//
// A v1alpha6 platform does not use the engine.
package engine

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/manifest"
	"github.com/holos-run/holos/internal/util"
)

// Config configures a platform render.
type Config struct {
	// Root is the platform root directory holding the cue module.
	Root string
	// WriteTo is the output directory for rendered artifacts, relative to
	// Root, or absolute.  An absolute WriteTo is used as given, not joined
	// onto Root.
	WriteTo string
	// Concurrency bounds both the components compiling at once and the graph
	// nodes running at once.  Values below 1 mean 1.
	Concurrency int
	// TagMap holds the cue tags given to holos render platform with --inject.
	// A component's own tags override a tag of the same name.
	TagMap holos.TagMap
	// Stderr receives the standard error of the commands tasks run, one whole
	// line at a time, each line prefixed with its component key.
	Stderr io.Writer
	// Subset is set when a selector chose the components, so they may be a
	// subset of the platform: the previous manifest entries of the components
	// not selected carry over into the new manifest (manifest.md F7).  When
	// false every component of the platform is selected, and the previous
	// entries of a component removed from the platform are stale.  A
	// disabled component is selected either way, and writes nothing, so
	// its previous entries are stale too.
	Subset bool
	// NoPrune skips pruning for this render: the stale files stay on disk
	// and the new manifest keeps their entries, so the next render without
	// it prunes them (manifest.md, Pruning).
	NoPrune bool
	// UniqueObjects fails the render, before it writes any artifact, when two
	// components have the same Kubernetes object.  See
	// [modcheck.DuplicateObjects] for how it tells clusters apart.
	UniqueObjects bool
	// LockTimeout bounds the wait for another holos process to release the
	// lock on the write-to directory.  Values below 1 mean
	// [manifest.LockTimeout].
	LockTimeout time.Duration
}

// Render renders the components of a v1beta1 platform, selected and sorted
// by component key, as one platform-wide DAG.
func Render(ctx context.Context, cfg Config, components []holos.Component) error {
	start := time.Now()
	e, err := newEngine(cfg)
	if err != nil {
		return err
	}
	defer e.cleanup(ctx)

	units, err := e.compile(ctx, components)
	if err != nil {
		return err
	}
	if err := checkRequired(units); err != nil {
		return err
	}
	// Compiling writes nothing to the write-to directory, so components of
	// two renders compile at once.  Lock the directory before the previous
	// manifest is read, since pruning acts on it, and hold the lock until the
	// sidecar is written.
	lock, err := manifest.Lock(ctx, e.writeToDir(), cfg.LockTimeout)
	if err != nil {
		return surface(err)
	}
	defer func() {
		if err := lock.Release(); err != nil {
			logger.FromContext(ctx).WarnContext(ctx, err.Error())
		}
	}()
	if err := e.readPrevious(ctx); err != nil {
		return err
	}
	g, err := e.merge(ctx, units)
	if err != nil {
		return err
	}
	if err := e.recover(units); err != nil {
		return err
	}
	if err := e.run(ctx, g, units); err != nil {
		return err
	}
	if err := e.applyPolicies(ctx, units); err != nil {
		return err
	}
	if cfg.UniqueObjects {
		if err := checkObjects(ctx, units); err != nil {
			return err
		}
	}
	// A path the manifest cannot list fails the render before the first
	// artifact is written.
	written, dirs, err := e.entries(units)
	if err != nil {
		return surface(err)
	}
	for _, u := range units {
		if err := u.write(ctx); err != nil {
			return surface(err)
		}
	}
	if err := e.writeManifest(ctx, units, written, dirs); err != nil {
		return err
	}

	duration := time.Since(start)
	tasks := e.memo.dispatched.Load()
	reused := e.memo.reused.Load()
	ran := tasks - reused
	msg := fmt.Sprintf("rendered platform: %s, %d ran, %d reused a run", plural(int(tasks), "task", "tasks"), ran, reused)
	switch {
	case e.pruned == 1:
		msg += ", pruned 1 stale file"
	case e.pruned > 1:
		msg += fmt.Sprintf(", pruned %d stale files", e.pruned)
	}
	switch {
	case e.keptStale == 1:
		msg += ", kept 1 stale file (--no-prune)"
	case e.keptStale > 1:
		msg += fmt.Sprintf(", kept %d stale files (--no-prune)", e.keptStale)
	}
	msg += fmt.Sprintf(", in %s", duration)
	logger.FromContext(ctx).InfoContext(ctx, msg, "tasks", tasks, "ran", ran, "reused", reused, "pruned", e.pruned, "kept", e.keptStale, "duration", duration)
	return nil
}

// engine holds the state of one render.
type engine struct {
	cfg Config
	// tempCharts puts each chart that a component has not committed in the
	// component's temp directory, and not in its vendor directory.
	tempCharts bool
	// stderrMu serializes whole lines written to cfg.Stderr by components.
	stderrMu *sync.Mutex

	// written records the component that wrote each final artifact file of
	// an opaque node.
	written writtenFiles
	// memo shares one run among the tasks with the same identity
	// (identity.md I5).
	memo *memo

	// previous is the manifest the render found before any task ran, nil
	// for a first render (manifest.md F7).
	previous *manifest.Previous
	// pruned counts the stale files the render deleted (manifest.md F7).
	pruned int
	// keptStale counts the stale files a --no-prune render kept.
	keptStale int

	mu       sync.Mutex
	tempDirs []string
	// identities holds the identity of each v1beta1 task that has one, by
	// canonical ID, for its manifest entries (manifest.md F4).
	identities map[string]string
}

func newEngine(cfg Config) (*engine, error) {
	writeTo, err := v1beta1.RelWriteTo(cfg.Root, cfg.WriteTo)
	if err != nil {
		return nil, err
	}
	cfg.WriteTo = writeTo
	return &engine{cfg: cfg, stderrMu: &sync.Mutex{}, memo: newMemo()}, nil
}

// trackTempDir registers a build temp directory for removal after the render.
func (e *engine) trackTempDir(dir string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tempDirs = append(e.tempDirs, dir)
}

// cleanup removes every build temp directory.
func (e *engine) cleanup(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, dir := range e.tempDirs {
		util.Remove(ctx, dir)
	}
}

// recover applies the recovery rule of R8 to the final path of every
// Artifact sink before any task runs.
func (e *engine) recover(units []*unit) error {
	for _, u := range units {
		for _, dest := range u.sinks {
			if err := v1beta1.RecoverArtifact(dest); err != nil {
				return surface(errors.Format("component %s: could not recover %s: %w", u.key, dest, err))
			}
		}
	}
	return nil
}

// run executes the platform graph.  Each node run goes through dispatch.
func (e *engine) run(ctx context.Context, g *dag.Graph, units []*unit) error {
	err := g.Run(ctx, dag.Options{Concurrency: e.cfg.Concurrency, Dispatch: e.dispatch})
	for _, u := range units {
		u.stderr.Flush()
	}
	if err != nil {
		return surface(err)
	}
	return nil
}

// plural returns n and the noun, singular when n is 1.
func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
