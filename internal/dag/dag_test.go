package dag

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/holos-run/holos/internal/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func noop(context.Context) error { return nil }

// recorder records the order nodes start in.
type recorder struct {
	mu    sync.Mutex
	order []string
}

func (r *recorder) dispatch(ctx context.Context, id string, run RunFunc) error {
	r.mu.Lock()
	r.order = append(r.order, id)
	r.mu.Unlock()
	return run(ctx)
}

func newGraph(t *testing.T, ids ...string) *Graph {
	t.Helper()
	g := New()
	for _, id := range ids {
		require.NoError(t, g.Add(id, noop))
	}
	return g
}

func TestAddDuplicate(t *testing.T) {
	g := newGraph(t, "a")
	assert.ErrorContains(t, g.Add("a", noop), "duplicate node a")
}

func TestEdgeErrors(t *testing.T) {
	g := newGraph(t, "a")
	assert.ErrorContains(t, g.Edge("a", "b"), "no such node b")
	assert.ErrorContains(t, g.Edge("b", "a"), "no such node b")
	assert.ErrorContains(t, g.Edge("a", "a"), "depends on itself")
}

func TestOrderByCanonicalID(t *testing.T) {
	// Byte-wise order: upper case sorts before lower case, and a component key
	// holding a colon sorts by bytes too.
	ids := []string{"holos.internal:pull-x", "b:deploy", "a:z", "a:a", "B:x", "east:app:helm"}
	for range 5 {
		g := newGraph(t, ids...)
		r := &recorder{}
		require.NoError(t, g.Run(t.Context(), Options{Concurrency: 1, Dispatch: r.dispatch}))
		assert.Equal(t, []string{"B:x", "a:a", "a:z", "b:deploy", "east:app:helm", "holos.internal:pull-x"}, r.order)
	}
}

func TestOrderFollowsCompletion(t *testing.T) {
	// The worked example of rendering.md: two pulls feed three helm tasks.
	g := newGraph(t,
		"holos.internal:pull-argo", "holos.internal:pull-valkey",
		"argocd:helm", "argocd:deploy",
		"valkey-cache:helm", "valkey-cache:deploy",
		"valkey-sessions:helm", "valkey-sessions:deploy",
	)
	for _, e := range [][2]string{
		{"holos.internal:pull-argo", "argocd:helm"},
		{"holos.internal:pull-valkey", "valkey-cache:helm"},
		{"holos.internal:pull-valkey", "valkey-sessions:helm"},
		{"argocd:helm", "argocd:deploy"},
		{"valkey-cache:helm", "valkey-cache:deploy"},
		{"valkey-sessions:helm", "valkey-sessions:deploy"},
	} {
		require.NoError(t, g.Edge(e[0], e[1]))
	}
	r := &recorder{}
	require.NoError(t, g.Run(t.Context(), Options{Concurrency: 1, Dispatch: r.dispatch}))
	assert.Equal(t, []string{
		"holos.internal:pull-argo",
		"argocd:helm",
		"argocd:deploy",
		"holos.internal:pull-valkey",
		"valkey-cache:helm",
		"valkey-cache:deploy",
		"valkey-sessions:helm",
		"valkey-sessions:deploy",
	}, r.order)
}

func TestConcurrencyBound(t *testing.T) {
	for _, tc := range []struct {
		name        string
		concurrency int
		want        int
	}{
		{name: "Bounded", concurrency: 3, want: 3},
		{name: "Sequential", concurrency: 1, want: 1},
		{name: "ZeroMeansOne", concurrency: 0, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGraph(t, "a", "b", "c", "d", "e", "f", "g", "h")
			var current, maxSeen atomic.Int32
			dispatch := func(ctx context.Context, id string, run RunFunc) error {
				n := current.Add(1)
				for {
					m := maxSeen.Load()
					if n <= m || maxSeen.CompareAndSwap(m, n) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				current.Add(-1)
				return nil
			}
			require.NoError(t, g.Run(t.Context(), Options{Concurrency: tc.concurrency, Dispatch: dispatch}))
			assert.Equal(t, int32(tc.want), maxSeen.Load())
		})
	}
}

func TestFailFast(t *testing.T) {
	g := New()
	var ran sync.Map
	run := func(id string, err error) RunFunc {
		return func(context.Context) error {
			ran.Store(id, true)
			return err
		}
	}
	require.NoError(t, g.Add("a:gen", run("a:gen", errors.New("boom"))))
	require.NoError(t, g.Add("a:deploy", run("a:deploy", nil)))
	require.NoError(t, g.Add("b:gen", run("b:gen", nil)))
	require.NoError(t, g.Edge("a:gen", "a:deploy"))
	require.NoError(t, g.Edge("a:gen", "b:gen"))

	err := g.Run(t.Context(), Options{Concurrency: 4})
	require.Error(t, err)
	var taskErr *TaskError
	require.True(t, errors.As(err, &taskErr))
	assert.Equal(t, "a:gen", taskErr.ID)
	assert.EqualError(t, err, "task a:gen failed: boom")
	_, ok := ran.Load("a:deploy")
	assert.False(t, ok, "a successor of a failed node must not run")
	_, ok = ran.Load("b:gen")
	assert.False(t, ok, "a successor of a failed node must not run")
}

func TestFailFastCancelsRunning(t *testing.T) {
	g := New()
	started := make(chan struct{})
	var cancelled atomic.Bool
	require.NoError(t, g.Add("a:slow", func(ctx context.Context) error {
		close(started)
		select {
		case <-ctx.Done():
			cancelled.Store(true)
			return ctx.Err()
		case <-time.After(10 * time.Second):
			return nil
		}
	}))
	require.NoError(t, g.Add("b:fail", func(context.Context) error {
		<-started
		return errors.New("boom")
	}))
	require.NoError(t, g.Add("c:never", noop))
	require.NoError(t, g.Edge("b:fail", "c:never"))

	err := g.Run(t.Context(), Options{Concurrency: 2})
	var taskErr *TaskError
	require.True(t, errors.As(err, &taskErr))
	assert.Equal(t, "b:fail", taskErr.ID)
	assert.True(t, cancelled.Load(), "expected the running node to see cancellation")
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	g := New()
	var ran atomic.Int32
	require.NoError(t, g.Add("a", func(context.Context) error {
		ran.Add(1)
		cancel()
		return nil
	}))
	require.NoError(t, g.Add("b", func(context.Context) error {
		ran.Add(1)
		return nil
	}))
	require.NoError(t, g.Edge("a", "b"))

	err := g.Run(ctx, Options{Concurrency: 1})
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, int32(1), ran.Load(), "no node dispatches after cancellation")
}

func TestCycle(t *testing.T) {
	g := newGraph(t, "a:x", "b:y", "c:z", "d:w")
	require.NoError(t, g.Edge("a:x", "b:y"))
	require.NoError(t, g.Edge("b:y", "c:z"))
	require.NoError(t, g.Edge("c:z", "a:x"))
	require.NoError(t, g.Edge("c:z", "d:w"))
	var ran atomic.Bool
	err := g.Run(t.Context(), Options{Dispatch: func(context.Context, string, RunFunc) error {
		ran.Store(true)
		return nil
	}})
	assert.ErrorContains(t, err, "cycle detected: a:x -> b:y -> c:z -> a:x")
	assert.False(t, ran.Load(), "a cycle fails before any node runs")
}

func TestEmpty(t *testing.T) {
	require.NoError(t, New().Run(t.Context(), Options{}))
}

func TestCancellationIsNotATaskError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	g := New()
	started := make(chan struct{})
	require.NoError(t, g.Add("a", func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return errors.Wrap(ctx.Err())
	}))
	go func() {
		<-started
		cancel()
	}()
	err := g.Run(ctx, Options{Concurrency: 1})
	assert.Equal(t, context.Canceled, err)
	var taskErr *TaskError
	assert.False(t, errors.As(err, &taskErr))
}
