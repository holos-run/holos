package engine

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/holos-run/holos/internal/component/v1alpha5"
	"github.com/holos-run/holos/internal/component/v1alpha6"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/errors"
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
	// duration is the time from start until the last node completed.
	duration time.Duration

	// taskSet is set for a v1beta1 component.
	taskSet *v1beta1.TaskSet
	// exported holds the JSON cue exported for each task of taskSet, by task
	// name, decoded with UseNumber (identity.md I4).
	exported map[string]map[string]any
	// buildPlan is set for a v1alpha5 or v1alpha6 component, an opaque node.
	buildPlan holos.BuildPlan

	// policyRequired is set when the platform requires a policy, at the line
	// policyModeLine.
	policyRequired bool
	policyModeLine string

	// noTypeMeta is set for a component without typemeta.yaml, which
	// renders as v1alpha5.
	noTypeMeta bool

	// disabled is set when the TaskSet or BuildPlan is disabled: the
	// component renders nothing and is not reported rendered.
	disabled bool

	// sinks holds the absolute final paths of the component's Artifact sinks.
	sinks []string
	// outputs maps each store output path to the name of the task producing
	// it, so a manifest entry names the producer of the file a sink wrote
	// (manifest.md F4).
	outputs map[string]string
	// nodes counts the component's nodes in the graph; remaining counts the
	// ones not yet completed.
	nodes     int
	remaining atomic.Int64

	mu sync.Mutex
	// held holds the final artifact files of an opaque node, by path relative
	// to the write-to directory, until every task of the render succeeded.
	// The taskSet holds those of a v1beta1 component.
	held map[string][]byte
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

// hold holds final artifact files of an opaque node until [unit.write].  An
// opaque node may save a file twice, with the same bytes.
func (u *unit) hold(files map[string][]byte) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.held == nil {
		u.held = make(map[string][]byte)
	}
	maps.Copy(u.held, files)
}

// write writes the artifacts the component holds, then logs that it rendered,
// unless it is disabled or has no nodes: a component that ran nothing is not
// reported rendered.  Call it only after every task of the render succeeded.
func (u *unit) write(ctx context.Context) error {
	var err error
	if u.taskSet != nil {
		err = u.taskSet.WriteHeld(ctx)
	} else {
		err = writeLegacy(u.opts.AbsWriteTo(), u.held)
	}
	if err != nil {
		return errors.Format("component %s: %w", u.key, err)
	}
	if u.disabled || u.nodes == 0 {
		return nil
	}
	msg := fmt.Sprintf("rendered %s in %s", u.describe, u.duration)
	logger.FromContext(ctx).InfoContext(ctx, msg, "key", u.key, "duration", u.duration)
	return nil
}

// node wraps the run of one of the unit's graph nodes, so the unit flushes its
// stderr and takes its duration when its last node completes.
func (u *unit) node(run dag.RunFunc) dag.RunFunc {
	u.nodes++
	u.remaining.Add(1)
	return func(ctx context.Context) error {
		u.startOnce.Do(func() { u.start = time.Now() })
		if err := run(ctx); err != nil {
			return err
		}
		if u.remaining.Add(-1) == 0 {
			u.stderr.Flush()
			u.duration = time.Since(u.start)
		}
		return nil
	}
}
