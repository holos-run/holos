package engine

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/logger"
)

// memo shares one run among the tasks of a render that have the same
// identity (identity.md I5), keyed by the computed identity or by the kind
// and user identity (I9).  It keeps each run until the render ends, so a
// task dispatched after a run finished still finds it: a singleflight in the
// general sense, not golang.org/x/sync/singleflight, which forgets a key when
// its call returns.
type memo struct {
	mu   sync.Mutex
	runs map[string]*sharedRun
	// dispatched counts every node the graph ran or shared; reused counts
	// the tasks that took the output of another task's run.
	dispatched atomic.Int64
	reused     atomic.Int64
}

func newMemo() *memo {
	return &memo{runs: make(map[string]*sharedRun)}
}

// sharedRun is the run of the first task with an identity.
type sharedRun struct {
	// owner is the canonical ID of the task that ran.
	owner string
	// done is closed when the run ends; err and files are set before.
	done chan struct{}
	err  error
	// files holds a copy of the output by path relative to the output store
	// path, "" for a file output.  A copy, so that nothing the owner's
	// component does to its own bytes reaches a task that shares the run
	// later.
	files map[string][]byte
}

// dispatch runs one node of the platform graph, counting it for the info
// line of the render.  It is wired to dag.Options.Dispatch.
func (e *engine) dispatch(ctx context.Context, _ string, run dag.RunFunc) error {
	e.memo.dispatched.Add(1)
	return run(ctx)
}

// dedupe returns the run of a v1beta1 task that shares one run among the
// tasks with its identity (identity.md I5).  A task shares only when dedupe
// is true.  The identity is a user string, or computed when the task runs,
// from the actual input bytes, after the chart pull.  A task that runs alone
// (I6) runs as before.  A task that sets dedupe but is not hermetic, with no
// user identity, fails.
//
// The run must get a context that is cancelled on the first error of the
// render, as [dag.Graph.Run] gives it: a task that waits on a failed run
// returns only once its context is done, so the render names the task that
// ran.
func (e *engine) dedupe(t *task, run dag.RunFunc) dag.RunFunc {
	return func(ctx context.Context) error {
		log := logger.FromContext(ctx)
		ident, key, err := t.identity()
		if err != nil {
			var notHermetic *notHermeticError
			if errors.As(err, &notHermetic) {
				return err
			}
			if alone, ok := errAlone(err); ok {
				log.DebugContext(ctx, fmt.Sprintf("task %s runs alone: %s", t.id, alone.Reason), "task", t.id)
			} else {
				log.DebugContext(ctx, fmt.Sprintf("task %s runs alone: could not compute its identity: %s", t.id, err), "task", t.id)
			}
			return run(ctx)
		}
		e.recordIdentity(t.id, ident)

		e.memo.mu.Lock()
		r, ok := e.memo.runs[key]
		if !ok {
			r = &sharedRun{owner: t.id, done: make(chan struct{})}
			e.memo.runs[key] = r
		}
		e.memo.mu.Unlock()

		if !ok {
			err := run(ctx)
			if err == nil {
				r.files, err = t.captureOutput()
			}
			r.err = err
			close(r.done)
			return err
		}
		return e.reuse(ctx, t, r, ident)
	}
}

// reuse waits for the run r, then copies its output into the store key of
// task t.  A failed run fails t too.
func (e *engine) reuse(ctx context.Context, t *task, r *sharedRun, ident string) error {
	select {
	case <-r.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	if r.err != nil {
		// The task that ran returns its error to the scheduler, which
		// cancels ctx.  Waiting for that keeps the error of the task that
		// ran first, so the render names it (rendering.md R8).
		<-ctx.Done()
		return errors.Format("the run of task %s, which this task shares, failed: %w", r.owner, r.err)
	}
	store := t.unit.opts.Store
	output := string(t.task.Output)
	for rel, data := range r.files {
		key := output
		if rel != "" {
			key = output + "/" + rel
		}
		// Each task gets its own copy: the store shares []byte, and a later
		// task must not change the bytes of another component.
		if err := store.Set(key, bytes.Clone(data)); err != nil {
			return errors.Format("could not copy the output of task %s: %w", r.owner, err)
		}
	}
	e.memo.reused.Add(1)
	logger.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("task %s reused the run of task %s", t.id, r.owner), "task", t.id, "ran", r.owner, "identity", ident)
	return nil
}

// captureOutput returns the output of a task from its store, by path
// relative to the output store path: "" for a file, each file under it for a
// directory, each a copy.
func (t *task) captureOutput() (map[string][]byte, error) {
	store := t.unit.opts.Store
	output := string(t.task.Output)
	if data, ok := store.Get(output); ok {
		return map[string][]byte{"": bytes.Clone(data)}, nil
	}
	tree, err := storeTree(store, output)
	if err != nil {
		return nil, errors.Format("could not share the output %s: %w", output, err)
	}
	for rel, data := range tree {
		tree[rel] = bytes.Clone(data)
	}
	return tree, nil
}
