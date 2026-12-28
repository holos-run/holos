package engine

import (
	"context"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/component/v1alpha5"
	"github.com/holos-run/holos/internal/component/v1alpha6"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/manifest"
)

// CanonicalID returns the canonical ID of a task, <component-key>:<task-name>
// (schema.md D3).  A task name holds no colon, so the ID splits at its last
// colon whatever the key holds.
func CanonicalID(key, task string) string {
	return key + ":" + task
}

// merger builds the platform graph from the compiled units.
type merger struct {
	graph *dag.Graph
	// sinks maps each final artifact path, relative to the write-to
	// directory, to the nodes declaring it: one v1beta1 sink, or any number
	// of opaque nodes.
	sinks map[string][]declarer
	// external holds the canonical dependsOn targets of each task, by the
	// task's canonical ID.
	external map[string][]string
	// owners maps each node ID to the key of the component that owns it, so
	// an ID claimed twice is an error naming both components.
	owners map[string]string
	// opaque holds the IDs of opaque nodes, which have no task ID.
	opaque map[string]bool
	vendor *vendors
	// dedupe wraps the run of a v1beta1 task, so it shares one run with the
	// tasks of the same identity.
	dedupe func(*task, dag.RunFunc) dag.RunFunc
	// holdSink wraps the run of an Artifact sink to hold its write.  It is
	// nil when the sinks write as they run.
	holdSink func(*task, dag.RunFunc) dag.RunFunc
}

// merge builds one platform-wide graph from every unit (step 2) and adds the
// chart pull tasks (step 3).  It fails before any task runs on a bad task
// graph, a colliding final artifact path, an unknown or cyclic dependency.
func (e *engine) merge(ctx context.Context, units []*unit) (*dag.Graph, error) {
	m := &merger{
		graph:    dag.New(),
		sinks:    make(map[string][]declarer),
		external: make(map[string][]string),
		owners:   make(map[string]string),
		opaque:   make(map[string]bool),
		vendor:   newVendors(),
		dedupe:   e.dedupe,
	}
	if e.cfg.UniqueObjects {
		m.holdSink = e.holdSink
	}
	for _, u := range units {
		var err error
		if u.taskSet != nil {
			err = m.addTaskSet(ctx, u)
		} else {
			err = m.addOpaque(u)
		}
		if err != nil {
			return nil, surface(err)
		}
	}
	if err := m.checkSinks(); err != nil {
		return nil, surface(err)
	}
	if err := m.addExternal(); err != nil {
		return nil, surface(err)
	}
	if err := m.vendor.addNodes(m.graph); err != nil {
		return nil, surface(err)
	}
	if err := m.graph.Check(); err != nil {
		return nil, surface(err)
	}
	return m.graph, nil
}

// addTaskSet adds every task of a v1beta1 component under its canonical ID,
// with the edges derived within the component (schema.md D1).  The
// component's own artifact store holds its store paths, so store keys are the
// pair of component key and store path, and data-flow edges never cross a
// component boundary.
func (m *merger) addTaskSet(ctx context.Context, u *unit) error {
	ts := u.taskSet
	if ts.Spec.Disabled {
		u.disabled = true
		logger.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("could not build %s: disabled", ts.Metadata.Name), "name", ts.Metadata.Name, "path", u.path)
		return nil
	}
	g, err := ts.Graph(true)
	if err != nil {
		return errors.Format("component %s: %w", u.key, err)
	}
	if err := ts.LoadFiles(g); err != nil {
		return errors.Format("component %s: %w", u.key, err)
	}
	id := func(name string) string { return CanonicalID(u.key, name) }
	for _, name := range g.Names {
		if err := m.claim(id(name), u.key, false); err != nil {
			return err
		}
	}
	run := func(name string) dag.RunFunc {
		env := v1beta1.TaskEnv{ID: id(name), OnWrite: u.recordWrite}
		t := &task{id: id(name), name: name, unit: u, task: ts.Spec.Tasks[name], exported: u.exported[name]}
		if t.task.Kind == "Artifact" && m.holdSink != nil {
			return u.node(m.holdSink(t, ts.Runner(name, env)))
		}
		if t.task.Kind != "Helm" {
			return u.node(m.dedupe(t, ts.Runner(name, env)))
		}
		dest := m.chartDir(u, id(name), t.task.Helm)
		return u.node(func(ctx context.Context) error {
			// The pull tasks are known once every component merged, so
			// the chart directory is resolved when the task runs.
			env.ChartDir = m.vendor.chartDir(t.id, dest)
			t.chartDir = env.ChartDir
			return m.dedupe(t, ts.Runner(name, env))(ctx)
		})
	}
	if err := g.Schedule(m.graph, id, run); err != nil {
		return errors.Format("component %s: %w", u.key, err)
	}
	for name, targets := range g.External {
		m.external[id(name)] = targets
	}
	u.outputs = make(map[string]string, len(ts.Spec.Tasks))
	u.artifacts = make(map[string]sinkInfo, len(g.Sinks))
	for _, name := range g.Names {
		if output := ts.Spec.Tasks[name].Output; output != "" {
			u.outputs[string(output)] = name
		}
	}
	for _, path := range slices.Sorted(maps.Keys(g.Sinks)) {
		name := g.Sinks[path]
		if err := checkManifestPath(path, id(name)); err != nil {
			return err
		}
		if err := m.addSink(path, declarer{name: id(name)}); err != nil {
			return err
		}
		dest := filepath.Join(u.opts.AbsWriteTo(), path)
		u.sinks = append(u.sinks, dest)
		u.artifacts[dest] = sinkInfo{id: id(name), input: string(ts.Spec.Tasks[name].Inputs[0])}
	}
	return nil
}

// checkManifestPath checks the final path of a v1beta1 sink, named by its
// canonical ID, against the path rules of manifest.md F3: a path the
// manifest cannot list, or the path of the manifest or its sidecar, fails
// the render before any task runs.
func checkManifestPath(p, id string) error {
	slash := path.Clean(filepath.ToSlash(p))
	if manifest.Reserved(slash) {
		return errors.Format("task %s: artifact path %s: reserved for %s", id, p, manifest.Name)
	}
	if err := manifest.CheckPath(slash); err != nil {
		return errors.Format("task %s: artifact %w", id, err)
	}
	return nil
}

// claim records that component key owns the node id.  An opaque node's ID is
// its component key, which may hold a colon, so it can equal the canonical ID
// of another component's task: that is an error naming both components.
func (m *merger) claim(id, key string, opaque bool) error {
	if prev, ok := m.owners[id]; ok {
		switch {
		case opaque:
			return errors.Format("component %s: its opaque node ID %s collides with a task of component %s; rename one of the component keys", key, id, prev)
		case m.opaque[id]:
			return errors.Format("component %s: task ID %s collides with the opaque node of component %s; rename one of the component keys", key, id, prev)
		default:
			return errors.Format("component %s: task ID %s collides with a task of component %s", key, id, prev)
		}
	}
	m.owners[id] = key
	if opaque {
		m.opaque[id] = true
	}
	return nil
}

// chartDir resolves the chart directory of a Helm task, always the
// component's vendor/<version>/<chart>.  A chart committed there needs no
// pull and gets no pull task.  Any other chart is pulled by the pull task
// h.Pull selects, shared or the Helm task's own, which copies it there
// (rendering.md step 3, identity.md I10).
func (m *merger) chartDir(u *unit, id string, h core.Helm) string {
	dir := v1beta1.ComponentChartDir(u.opts, h)
	if !exists(dir) {
		m.vendor.add(id, h.Chart, h.Pull, dir)
	}
	return dir
}

// addOpaque adds a v1alpha5 or v1alpha6 component as one opaque node named by
// its component key, which builds its BuildPlan in-process
// (rendering-migration.md).  The node has no task ID.  The BuildPlan's
// declared final artifact paths join the platform-wide collision check
// against v1beta1 sinks.  They are not exclusive against another opaque
// node's: v1alpha6 components share a directory artifact, and a file both
// write fails the render when the second writes it (see [writtenFiles]).
func (m *merger) addOpaque(u *unit) error {
	id := u.key
	u.disabled = disabled(u.buildPlan)
	if err := m.claim(id, u.key, true); err != nil {
		return err
	}
	if err := m.graph.Add(id, u.node(u.buildPlan.Build)); err != nil {
		return errors.Wrap(err)
	}
	for _, path := range declaredPaths(u.buildPlan) {
		if manifest.Reserved(filepath.ToSlash(filepath.Clean(path))) {
			return errors.Format("component %s: artifact path %s: reserved for %s", u.key, path, manifest.Name)
		}
		if err := m.addSink(path, declarer{name: "render component " + u.key, legacy: true}); err != nil {
			return err
		}
	}
	return nil
}

// disabled reports whether a BuildPlan is disabled.
func disabled(bp any) bool {
	switch bp := bp.(type) {
	case *v1alpha6.BuildPlan:
		return bp.Spec.Disabled
	case *v1alpha5.BuildPlan:
		return bp.Spec.Disabled
	}
	return false
}

// declaredPaths returns the final artifact paths a BuildPlan declares, none
// when it is disabled.
func declaredPaths(bp any) []string {
	if disabled(bp) {
		return nil
	}
	var paths []string
	switch bp := bp.(type) {
	case *v1alpha6.BuildPlan:
		for _, a := range bp.Spec.Artifacts {
			paths = append(paths, string(a.Artifact))
		}
	case *v1alpha5.BuildPlan:
		for _, a := range bp.Spec.Artifacts {
			paths = append(paths, string(a.Artifact))
		}
	}
	return slices.DeleteFunc(paths, func(p string) bool { return p == "" })
}

// declarer is a node declaring a final artifact path: a v1beta1 Artifact
// sink, by canonical task ID, or the opaque node of a v1alpha5 or v1alpha6
// component.
type declarer struct {
	name string
	// legacy is set for an opaque node.
	legacy bool
}

// exclusive reports whether two declarations of one path, or of a path and
// a path under it, collide.  Two or more opaque nodes may share a path:
// their files are checked as they are written instead.
func exclusive(a, b declarer) bool {
	return !a.legacy || !b.legacy
}

// addSink enters a final artifact path into the platform-wide check: final
// paths are not namespaced, so a v1beta1 sink declaring a path another node
// declares is an error naming both (rendering.md step 2).
func (m *merger) addSink(path string, d declarer) error {
	path = filepath.Clean(path)
	for _, prev := range m.sinks[path] {
		if exclusive(prev, d) {
			return errors.Format("duplicate artifact path %s: declared by %s and %s", path, prev.name, d.name)
		}
	}
	m.sinks[path] = append(m.sinks[path], d)
	return nil
}

// checkSinks rejects a final artifact path under another: a directory sink
// and a file sink under it would write the same file nondeterministically.
// Two opaque nodes may declare overlapping paths.
func (m *merger) checkSinks() error {
	paths := slices.Sorted(maps.Keys(m.sinks))
	for idx, path := range paths {
		for _, other := range paths[idx+1:] {
			if !strings.HasPrefix(other, path) {
				// Sorted, so no later path has path as a prefix.
				break
			}
			if !strings.HasPrefix(other, path+"/") {
				continue
			}
			for _, a := range m.sinks[path] {
				for _, b := range m.sinks[other] {
					if exclusive(a, b) {
						return errors.Format("artifact path %s declared by %s overlaps artifact path %s declared by %s", other, b.name, path, a.name)
					}
				}
			}
		}
	}
	return nil
}

// addExternal adds the cross-component edges of dependsOn keys holding a
// colon, canonical IDs per schema.md D3.  The target must be a task of a
// selected v1beta1 component.
func (m *merger) addExternal() error {
	for _, id := range slices.Sorted(maps.Keys(m.external)) {
		for _, target := range m.external[id] {
			if m.opaque[target] {
				return errors.Format("task %s: dependsOn target %s: component %s is a v1alpha5 or v1alpha6 component, one opaque node with no task IDs; a task cannot depend on it", id, target, target)
			}
			if !m.graph.Has(target) {
				return errors.Format("task %s: dependsOn target %s: no such task in the platform", id, target)
			}
			if err := m.graph.Edge(target, id); err != nil {
				return errors.Format("task %s: dependsOn target %s: %w", id, target, err)
			}
		}
	}
	return nil
}
