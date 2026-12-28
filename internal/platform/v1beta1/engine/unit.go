package engine

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/holos-run/holos/internal/component/v1alpha5"
	"github.com/holos-run/holos/internal/component/v1alpha6"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/logger"
)

// unit is one compiled component of the platform.
type unit struct {
	// key is the component key in the platform spec.components struct.
	key      string
	path     string
	describe string
	opts     holos.BuildOpts
	stderr   *lineWriter

	// startOnce sets start when the first of the unit's nodes runs, so the
	// time the unit reports is its own work, not the shared compile phase or
	// the wait for a worker.
	startOnce sync.Once
	start     time.Time

	// taskSet is set for a v1beta1 component.
	taskSet *v1beta1.TaskSet
	// exported holds the JSON cue exported for each task of taskSet, by task
	// name, decoded with UseNumber (identity.md I4).
	exported map[string]map[string]any
	// buildPlan is set for a v1alpha5 or v1alpha6 component, an opaque node.
	buildPlan holos.BuildPlan

	// noTypeMeta is set for a component without typemeta.yaml, which
	// renders as v1alpha5.
	noTypeMeta bool

	// disabled is set when the TaskSet or BuildPlan is disabled: the
	// component renders nothing and is not reported rendered.
	disabled bool

	// sinks holds the absolute final paths of the component's Artifact sinks.
	sinks []string
	// artifacts describes each Artifact sink by its absolute final path.
	artifacts map[string]sinkInfo
	// outputs maps each store output path to the name of the task producing
	// it, so a manifest entry names the producer of the file a sink wrote
	// (manifest.md F4).
	outputs map[string]string
	// nodes counts the component's nodes in the graph; remaining counts the
	// ones not yet completed.
	nodes     int
	remaining atomic.Int64

	mu sync.Mutex
	// written records the absolute final path of every artifact the
	// component wrote: the path of each v1beta1 Artifact sink, and each
	// file an opaque node wrote.  It is the seam for holos.manifest.json and
	// pruning (manifest.md F4, F7).
	written []string
}

// name returns the metadata.name of the TaskSet or BuildPlan, which names the
// directory of the component's output.
func (u *unit) name() string {
	if u.taskSet != nil {
		return u.taskSet.Metadata.Name
	}
	switch bp := u.buildPlan.(type) {
	case *v1alpha6.BuildPlan:
		return bp.Metadata.Name
	case *v1alpha5.BuildPlan:
		return bp.Metadata.Name
	}
	return ""
}

// Written returns the absolute final paths the component wrote, sorted, each
// once.
func (u *unit) Written() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Compact(slices.Sorted(slices.Values(u.written)))
}

// recordWrite records a final artifact path written by a sink or a file
// written by an opaque node.  An opaque node that saves a file twice records
// it twice; [unit.Written] removes the duplicates.
func (u *unit) recordWrite(path string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.written = append(u.written, path)
}

// node wraps the run of one of the unit's graph nodes, so the unit reports
// itself rendered when its last node completes.
func (u *unit) node(run dag.RunFunc) dag.RunFunc {
	u.nodes++
	u.remaining.Add(1)
	return func(ctx context.Context) error {
		u.startOnce.Do(func() { u.start = time.Now() })
		if err := run(ctx); err != nil {
			return err
		}
		if u.remaining.Add(-1) == 0 {
			u.finish(ctx)
		}
		return nil
	}
}

// finish flushes the unit's stderr and logs that the component rendered,
// unless it is disabled or has no nodes: a component that ran nothing is not
// reported rendered.
func (u *unit) finish(ctx context.Context) {
	u.stderr.Flush()
	if u.disabled || u.start.IsZero() {
		return
	}
	duration := time.Since(u.start)
	msg := fmt.Sprintf("rendered %s in %s", u.describe, duration)
	logger.FromContext(ctx).InfoContext(ctx, msg, "key", u.key, "duration", duration)
}
