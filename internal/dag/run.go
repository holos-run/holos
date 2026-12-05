package dag

import (
	"container/heap"
	"context"
	"fmt"

	"github.com/holos-run/holos/internal/errors"
	"golang.org/x/sync/errgroup"
)

// DispatchFunc wraps the run of one node.  The scheduler calls it in place of
// the node's RunFunc, so a caller may observe, share or replace a run.  It is
// the seam where task identity and the singleflight of
// doc/design/v1beta1/identity.md I5 attach: a dispatch computes the identity
// of the node about to run and joins a run with the same identity.
type DispatchFunc func(ctx context.Context, id string, run RunFunc) error

// Options configures [Graph.Run].
type Options struct {
	// Concurrency bounds the number of nodes running at once.  Values below 1
	// mean 1.
	Concurrency int
	// Dispatch wraps each node run when not nil.
	Dispatch DispatchFunc
}

// TaskError reports the failure of one node, naming it by ID (rendering.md
// R8).
type TaskError struct {
	// ID is the ID of the node that failed.
	ID string
	// Err is the error the node returned.
	Err error
}

// Error returns the node ID and its error message.  When Err carries a holos
// source location the location is left out, so the message reads as one line
// naming the node first.
func (e *TaskError) Error() string {
	var errAt *errors.ErrorAt
	if errors.As(e.Err, &errAt) && errAt == e.Err {
		return fmt.Sprintf("task %s failed: %s", e.ID, errAt.Err)
	}
	return fmt.Sprintf("task %s failed: %s", e.ID, e.Err)
}

// Unwrap returns the node's error.
func (e *TaskError) Unwrap() error {
	return e.Err
}

// Run executes every node once all of its predecessors succeed.  Run checks
// the graph for cycles first, so a cycle fails before any node runs.
//
// Run follows Kahn's algorithm: the ready queue holds the nodes whose
// predecessors have all completed, and is a min-heap ordered by ID, byte-wise
// lexicographic (rendering.md R7), so the dispatch order is a deterministic
// function of the completion order.  At most opts.Concurrency nodes run at
// once on an errgroup.  The first failure cancels the context shared by every
// running node, no new node dispatches, and Run returns a [*TaskError] naming
// the failed node (rendering.md R8).
func (g *Graph) Run(ctx context.Context, opts Options) error {
	if err := g.Check(); err != nil {
		return err
	}
	dispatch := opts.Dispatch
	if dispatch == nil {
		dispatch = func(ctx context.Context, _ string, run RunFunc) error { return run(ctx) }
	}

	limit := max(1, opts.Concurrency)
	eg, egctx := errgroup.WithContext(ctx)

	indegree := make(map[string]int, len(g.nodes))
	ready := &minHeap{}
	for _, id := range g.IDs() {
		indegree[id] = len(g.nodes[id].pred)
		if indegree[id] == 0 {
			heap.Push(ready, id)
		}
	}

	// completions is buffered for every node so workers never block sending.
	completions := make(chan string, len(g.nodes))
	pending := len(g.nodes)
	running := 0

	for pending > 0 {
		// Dispatch the smallest ready node while a worker is free.  The loop
		// never blocks on a full pool, so a node that becomes ready when a
		// worker completes competes with every other ready node by ID.
		for running < limit && ready.Len() > 0 && egctx.Err() == nil {
			id := heap.Pop(ready).(string)
			run := g.nodes[id].run
			running++
			eg.Go(func() error {
				if err := egctx.Err(); err != nil {
					return err
				}
				if err := dispatch(egctx, id, run); err != nil {
					return &TaskError{ID: id, Err: err}
				}
				completions <- id
				return nil
			})
		}

		select {
		case id := <-completions:
			running--
			pending--
			for succ := range g.nodes[id].succ {
				indegree[succ]--
				if indegree[succ] == 0 {
					heap.Push(ready, succ)
				}
			}
		case <-egctx.Done():
			return g.wait(ctx, eg)
		}
	}
	return g.wait(ctx, eg)
}

// wait waits for the running nodes and returns the first failure.  When the
// caller's context ended, wait returns the context error itself: a node that
// failed only because it was cancelled is not the cause, so naming it in a
// [TaskError] would mislead.
func (g *Graph) wait(ctx context.Context, eg *errgroup.Group) error {
	err := eg.Wait()
	if ctxErr := ctx.Err(); ctxErr != nil {
		if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ctxErr
		}
	}
	return err
}

// minHeap is a min-heap of node IDs implementing [heap.Interface].
type minHeap []string

func (h minHeap) Len() int           { return len(h) }
func (h minHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h minHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }

func (h *minHeap) Push(x any) { *h = append(*h, x.(string)) }

func (h *minHeap) Pop() any {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}
