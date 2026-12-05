// Package dag holds the task graph and scheduler of v1beta1 rendering.  A
// [Graph] is a set of nodes keyed by ID with directed edges between them.
// [Graph.Check] rejects cycles with the full cycle path, and [Graph.Run]
// executes the nodes with Kahn's algorithm over a min-heap ready queue ordered
// by ID, at most a bounded number at a time, failing fast on the first error.
//
// The package knows nothing of components or tasks.  A v1beta1 component
// builds a graph of its own tasks keyed by task name, and the platform engine
// builds one graph for the whole platform keyed by canonical task ID.  See
// doc/design/v1beta1/rendering.md steps 4 and 5, R7 and R8.
package dag

import (
	"context"
	"slices"
	"strings"

	"github.com/holos-run/holos/internal/errors"
)

// RunFunc runs one node of the graph.
type RunFunc func(ctx context.Context) error

// Graph represents a directed graph of nodes keyed by ID.  The zero value is
// not usable; use [New].  A Graph is not safe for concurrent mutation.
type Graph struct {
	nodes map[string]*node
}

type node struct {
	id   string
	run  RunFunc
	succ map[string]struct{}
	pred map[string]struct{}
}

// New returns an empty graph.
func New() *Graph {
	return &Graph{nodes: make(map[string]*node)}
}

// Add adds a node.  Adding an ID twice is an error.
func (g *Graph) Add(id string, run RunFunc) error {
	if _, ok := g.nodes[id]; ok {
		return errors.Format("duplicate node %s", id)
	}
	g.nodes[id] = &node{
		id:   id,
		run:  run,
		succ: make(map[string]struct{}),
		pred: make(map[string]struct{}),
	}
	return nil
}

// Has reports whether the graph holds a node with id.
func (g *Graph) Has(id string) bool {
	_, ok := g.nodes[id]
	return ok
}

// Len returns the number of nodes.
func (g *Graph) Len() int {
	return len(g.nodes)
}

// IDs returns every node ID in byte-wise lexicographic order.
func (g *Graph) IDs() []string {
	ids := make([]string, 0, len(g.nodes))
	for id := range g.nodes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// Edge adds the edge from -> to, so to runs only after from succeeds.  Both
// nodes must exist.  A duplicate edge is harmless.  A self edge is an error.
func (g *Graph) Edge(from, to string) error {
	src, ok := g.nodes[from]
	if !ok {
		return errors.Format("edge %s -> %s: no such node %s", from, to, from)
	}
	dst, ok := g.nodes[to]
	if !ok {
		return errors.Format("edge %s -> %s: no such node %s", from, to, to)
	}
	if from == to {
		return errors.Format("edge %s -> %s: node depends on itself", from, to)
	}
	src.succ[to] = struct{}{}
	dst.pred[from] = struct{}{}
	return nil
}

// Successors returns the IDs of the nodes depending on id, sorted.
func (g *Graph) Successors(id string) []string {
	return sortedKeys(g.nodes[id].succ)
}

// Predecessors returns the IDs of the nodes id depends on, sorted.
func (g *Graph) Predecessors(id string) []string {
	return sortedKeys(g.nodes[id].pred)
}

func sortedKeys(m map[string]struct{}) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// Check runs Kahn's algorithm over the graph.  A cycle is an error naming the
// full cycle path in execution order, for example "cycle detected: a -> b ->
// a".  The cycle reported is a deterministic function of the graph.
func (g *Graph) Check() error {
	ids := g.IDs()
	indegree := make(map[string]int, len(ids))
	queue := make([]string, 0, len(ids))
	for _, id := range ids {
		indegree[id] = len(g.nodes[id].pred)
		if indegree[id] == 0 {
			queue = append(queue, id)
		}
	}
	processed := 0
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		processed++
		for succ := range g.nodes[id].succ {
			indegree[succ]--
			if indegree[succ] == 0 {
				queue = append(queue, succ)
			}
		}
	}
	if processed == len(ids) {
		return nil
	}
	return g.cycleError(ids, indegree)
}

// cycleError walks predecessors from the smallest node left over by Kahn's
// algorithm until one repeats.  Every node left over participates in or
// depends on a cycle, so the walk always finds one.
func (g *Graph) cycleError(ids []string, indegree map[string]int) error {
	remaining := make(map[string]bool)
	var start string
	for _, id := range ids {
		if indegree[id] > 0 {
			remaining[id] = true
			if start == "" {
				start = id
			}
		}
	}
	seen := make(map[string]int)
	path := make([]string, 0, len(remaining))
	cur := start
	for {
		if idx, ok := seen[cur]; ok {
			cycle := path[idx:]
			// The predecessor walk yields the cycle in reverse execution order.
			slices.Reverse(cycle)
			// Start the report at the smallest ID in the cycle.
			first := slices.Index(cycle, slices.Min(cycle))
			cycle = slices.Concat(cycle[first:], cycle[:first])
			return errors.Format("cycle detected: %s -> %s", strings.Join(cycle, " -> "), cycle[0])
		}
		seen[cur] = len(path)
		path = append(path, cur)
		// Deterministically choose the smallest remaining predecessor.
		next := ""
		for pred := range g.nodes[cur].pred {
			if remaining[pred] && (next == "" || pred < next) {
				next = pred
			}
		}
		cur = next
	}
}
