package v1beta1

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/errors"
)

// Graph represents the task DAG of one TaskSet, derived per schema.md D1.
// Task names key every field.  The platform engine namespaces the names into
// canonical IDs; see doc/design/v1beta1/rendering.md step 2.
type Graph struct {
	// Names holds every task name, sorted for deterministic iteration.
	Names []string
	// Succ maps a task to the set of tasks depending on it.
	Succ map[string]map[string]struct{}
	// Pred maps a task to the set of tasks it depends on.
	Pred map[string]map[string]struct{}
	// External maps a task to the canonical IDs of other components' tasks it
	// depends on, sorted.  Only [TaskSet.Graph] with allowCanonical set fills
	// it; the platform engine resolves the IDs.
	External map[string][]string
	// Files holds input paths read from the component directory, sorted.
	Files []string
	// Sinks maps each final artifact path, relative to the write-to
	// directory, to the name of the Artifact task writing it.
	Sinks map[string]string
}

// addEdge adds edge from -> to, ignoring duplicates (a duplicate edge is
// harmless and legal per schema.md D1).
func (g *Graph) addEdge(from, to string) {
	g.Succ[from][to] = struct{}{}
	g.Pred[to][from] = struct{}{}
}

// SinkPath returns the final artifact path of an Artifact task: its path, or
// its single input when the path is empty.
func SinkPath(task core.Task) string {
	if path := string(task.Artifact.Path); path != "" {
		return path
	}
	return string(task.Inputs[0])
}

// Graph validates the task set and derives DAG edges per schema.md D1:
// inputs/output matching plus explicit dependsOn edges, unioned.  Cycles and
// unknown references are errors naming the tasks involved.
//
// A dependsOn key holding a colon is a canonical task ID of another component
// (schema.md D3).  With allowCanonical false, as when holos render component
// builds one component on its own, such a key is an error.  With
// allowCanonical true the key is recorded in [Graph.External] for the
// platform engine to resolve.
func (b *TaskSet) Graph(allowCanonical bool) (*Graph, error) {
	g := newGraph(b.Spec.Tasks)
	producers, err := g.index(b.Spec.Tasks)
	if err != nil {
		return nil, err
	}
	if err := g.dataEdges(b.Spec.Tasks, producers, b.Opts.AbsLeaf()); err != nil {
		return nil, err
	}
	if err := g.dependsOnEdges(b.Spec.Tasks, allowCanonical); err != nil {
		return nil, err
	}
	if err := g.checkCycles(); err != nil {
		return nil, err
	}
	return g, nil
}

func newGraph(tasks map[string]core.Task) *Graph {
	g := &Graph{
		Names:    make([]string, 0, len(tasks)),
		Succ:     make(map[string]map[string]struct{}, len(tasks)),
		Pred:     make(map[string]map[string]struct{}, len(tasks)),
		External: make(map[string][]string),
		Sinks:    make(map[string]string),
	}
	for name := range tasks {
		g.Names = append(g.Names, name)
		g.Succ[name] = make(map[string]struct{})
		g.Pred[name] = make(map[string]struct{})
	}
	sort.Strings(g.Names)
	return g
}

// index validates each task and indexes the producer of each output.
// Outputs are write-once: a second task declaring an already-declared output
// is an error naming both tasks.  Final artifact paths are write-once for the
// same reason: two sinks declaring the same path is an error naming both
// tasks.  Outputs and final artifact paths must also be prefix-free.
func (g *Graph) index(tasks map[string]core.Task) (map[string]string, error) {
	producers := make(map[string]string, len(tasks))
	for _, name := range g.Names {
		task := tasks[name]
		if err := validateTask(name, task); err != nil {
			return nil, err
		}
		if output := string(task.Output); output != "" {
			if prev, ok := producers[output]; ok {
				return nil, errors.Format("duplicate output %s: declared by tasks %s and %s", output, prev, name)
			}
			producers[output] = name
		}
		if task.Kind == "Artifact" {
			path := SinkPath(task)
			if prev, ok := g.Sinks[path]; ok {
				return nil, errors.Format("duplicate artifact path %s: declared by tasks %s and %s", path, prev, name)
			}
			g.Sinks[path] = name
		}
	}
	// Final artifact paths must be prefix-free: a directory sink and a file
	// sink under it write the same final file nondeterministically.
	if err := checkPrefixFree("artifact path", g.Sinks, sortedKeys(g.Sinks)); err != nil {
		return nil, err
	}
	if err := checkPrefixFree("output", producers, sortedKeys(producers)); err != nil {
		return nil, err
	}
	return producers, nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// dataEdges derives an edge from the producer of each task input.  An input
// no task produces must exist in the component directory leaf.
func (g *Graph) dataEdges(tasks map[string]core.Task, producers map[string]string, leaf string) error {
	outputs := sortedKeys(producers)
	files := make(map[string]struct{})
	for _, name := range g.Names {
		for _, input := range tasks[name].Inputs {
			path := string(input)
			matches := matchProducers(path, producers, outputs)
			if len(matches) == 0 {
				if _, err := os.Stat(filepath.Join(leaf, path)); err != nil {
					return errors.Format("task %s: input %s matches no task output and does not exist in the component directory", name, path)
				}
				files[path] = struct{}{}
				continue
			}
			for _, producer := range matches {
				if producer == name {
					return errors.Format("task %s: input %s matches its own output", name, path)
				}
				g.addEdge(producer, name)
			}
		}
	}
	g.Files = make([]string, 0, len(files))
	for path := range files {
		g.Files = append(g.Files, path)
	}
	sort.Strings(g.Files)
	return nil
}

// dependsOnEdges adds explicit edges by task name for ordering constraints
// with no data flow.  A key holding a colon is a canonical ID; see
// [TaskSet.Graph].
func (g *Graph) dependsOnEdges(tasks map[string]core.Task, allowCanonical bool) error {
	for _, name := range g.Names {
		task := tasks[name]
		targets := make([]string, 0, len(task.DependsOn))
		for target := range task.DependsOn {
			targets = append(targets, target)
		}
		sort.Strings(targets)
		for _, target := range targets {
			if _, ok := tasks[target]; !ok {
				if strings.Contains(target, ":") {
					if !allowCanonical {
						return errors.Format("task %s: dependsOn target %s: canonical task ids are not supported by intra-component execution", name, target)
					}
					g.External[name] = append(g.External[name], target)
					continue
				}
				return errors.Format("task %s: dependsOn target %s: no such task", name, target)
			}
			if target == name {
				return errors.Format("task %s: dependsOn target %s: task depends on itself", name, target)
			}
			g.addEdge(target, name)
		}
	}
	return nil
}

// checkCycles rejects a cycle among the tasks with the full cycle path per
// schema.md D1, using the scheduler's own check.
func (g *Graph) checkCycles() error {
	d := dag.New()
	for _, name := range g.Names {
		if err := d.Add(name, nil); err != nil {
			return errors.Wrap(err)
		}
	}
	for from, succ := range g.Succ {
		for to := range succ {
			if err := d.Edge(from, to); err != nil {
				return errors.Wrap(err)
			}
		}
	}
	return d.Check()
}

// LoadFiles loads the inputs a task reads from the component directory into
// the artifact store, so tasks consume them uniformly (schema.md D1: an input
// matching no output must exist in the component directory).  Paths covered
// by an already loaded directory are skipped: the store is write-once, so
// loading base and base/patch.yaml independently would fail on the second
// load.  g.Files is sorted, so a directory sorts before the paths under it.
func (b *TaskSet) LoadFiles(g *Graph) error {
	loaded := make([]string, 0, len(g.Files))
outer:
	for _, path := range g.Files {
		for _, dir := range loaded {
			if strings.HasPrefix(path, dir+"/") {
				continue outer
			}
		}
		if err := b.Opts.Store.Load(b.Opts.AbsLeaf(), path); err != nil {
			return errors.Format("could not load %s from component directory: %w", path, err)
		}
		loaded = append(loaded, path)
	}
	return nil
}

// Schedule adds every task of the graph to d as a node with id(name) as its
// ID, and every edge between them.  run returns the run of a task.
func (g *Graph) Schedule(d *dag.Graph, id func(string) string, run func(string) dag.RunFunc) error {
	for _, name := range g.Names {
		if err := d.Add(id(name), run(name)); err != nil {
			return errors.Wrap(err)
		}
	}
	for _, from := range g.Names {
		for _, to := range sortedSet(g.Succ[from]) {
			if err := d.Edge(id(from), id(to)); err != nil {
				return errors.Wrap(err)
			}
		}
	}
	return nil
}

func sortedSet(m map[string]struct{}) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// checkPrefixFree rejects path sets where one declared path contains another.
// Outputs and final artifact paths must be prefix-free so a directory producer
// cannot overlap a nested file producer without a deterministic dependency.
func checkPrefixFree(kind string, owners map[string]string, paths []string) error {
	for idx, path := range paths {
		for _, other := range paths[idx+1:] {
			if strings.HasPrefix(other, path+"/") {
				return errors.Format("%s %s declared by task %s overlaps %s %s declared by task %s", kind, other, owners[other], kind, path, owners[path])
			}
		}
	}
	return nil
}

// matchProducers finds the tasks producing input path per schema.md D1.
// Three rules are tried in order; the first rule yielding matches wins.
func matchProducers(path string, producers map[string]string, outputs []string) []string {
	// Rule 1: exact match.
	if producer, ok := producers[path]; ok {
		return []string{producer}
	}
	// Rule 2: directory input.  A directory input may legitimately match
	// several producers and gains an edge from each.
	var matches []string
	prefix := path + "/"
	for _, output := range outputs {
		if strings.HasPrefix(output, prefix) {
			matches = append(matches, producers[output])
		}
	}
	if len(matches) > 0 {
		return matches
	}
	// Rule 3: directory output.  The input falls under a produced directory.
	for _, output := range outputs {
		if strings.HasPrefix(path, output+"/") {
			matches = append(matches, producers[output])
		}
	}
	return matches
}

// validateTask revalidates the per-kind constraints of schema.md at execution
// time: task name pattern (D3), the inputs/output requiredness and cardinality
// table (Task kinds), and path containment.  Every declared path must stay
// local to its root directory: store paths resolve under the build temp dir,
// file sources under the component directory, and artifact paths under the
// write-to directory.
func validateTask(name string, task core.Task) error {
	if !taskNamePattern.MatchString(name) {
		return errors.Format("invalid task name %q: must match %s", name, taskNamePattern)
	}
	if output := string(task.Output); output != "" && !validLocalPath(output) {
		return errors.Format("task %s: output %s: path must be relative, must not traverse outside the build directory, and must not resolve to the build directory", name, output)
	}
	for _, input := range task.Inputs {
		if !validLocalPath(string(input)) {
			return errors.Format("task %s: input %s: path must be relative, must not traverse outside the build directory, and must not resolve to the build directory", name, input)
		}
	}
	switch task.Kind {
	case "Resources", "Data", "Helm", "File":
		if len(task.Inputs) != 0 {
			return errors.Format("task %s: kind %s must not declare inputs", name, task.Kind)
		}
		if task.Output == "" {
			return errors.Format("task %s: kind %s requires an output", name, task.Kind)
		}
		if task.Kind == "Data" {
			if f := task.Data.Format; f != "json" && f != "yaml" {
				return errors.Format("task %s: data format %q: format must be json or yaml", name, f)
			}
			if task.Data.Value == nil {
				return errors.Format("task %s: kind Data requires a data value that is not null", name)
			}
		}
		if task.Kind == "File" && !validLocalPath(string(task.File.Source)) {
			return errors.Format("task %s: file source %s: path must be relative, must not traverse outside the component directory, and must not resolve to the component directory", name, task.File.Source)
		}
	case "Kustomize", "Join":
		if len(task.Inputs) < 1 {
			return errors.Format("task %s: kind %s requires at least one input", name, task.Kind)
		}
		if task.Output == "" {
			return errors.Format("task %s: kind %s requires an output", name, task.Kind)
		}
		for path := range task.Kustomize.Files {
			if !validLocalPath(string(path)) {
				return errors.Format("task %s: kustomize file %s: path must be relative, must not traverse outside the kustomize directory, and must not resolve to the kustomize directory", name, path)
			}
		}
	case "Command":
		if len(task.Command.Args) < 1 {
			return errors.Format("task %s: command args length must be at least 1", name)
		}
		if task.Command.IsStdoutOutput && task.Output == "" {
			return errors.Format("task %s: kind Command requires an output when isStdoutOutput is true", name)
		}
		if stdin := task.Command.Stdin; stdin != "" {
			if !slices.Contains(task.Inputs, stdin) {
				return errors.Format("task %s: command stdin %s must be one of the task inputs", name, stdin)
			}
		}
		// A command is not hermetic, so holos cannot compute its identity
		// (identity.md I6).  It shares a run only under a user identity.
		if task.Dedupe && task.Identity == "" {
			return errors.Format("task %s: dedupe is true, but kind Command is not hermetic: set identity to share its run, or set dedupe to false", name)
		}
	case "Artifact":
		if len(task.Inputs) != 1 {
			return errors.Format("task %s: kind Artifact requires exactly one input", name)
		}
		if task.Output != "" {
			return errors.Format("task %s: kind Artifact must not declare an output", name)
		}
		if path := string(task.Artifact.Path); path != "" && !validLocalPath(path) {
			return errors.Format("task %s: artifact path %s: path must be relative, must not traverse outside the write-to directory, and must not resolve to the write-to directory", name, path)
		}
		if f := task.Artifact.Format; f != "" && f != "json" && f != "yaml" {
			return errors.Format("task %s: artifact format %s: format must be json or yaml", name, f)
		}
	default:
		return errors.Format("task %s: unsupported kind %s", name, task.Kind)
	}
	return nil
}

func validLocalPath(path string) bool {
	return filepath.IsLocal(path) && filepath.Clean(path) != "."
}
