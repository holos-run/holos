package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/policy"
	"golang.org/x/sync/errgroup"
)

// applyPolicies unifies the artifacts that each component holds with the policy
// of that component (resources.md V3).  It fails with the problems of all
// components, sorted by component, as units are.
func (e *engine) applyPolicies(ctx context.Context, units []*unit) error {
	problems := make([][]policy.Problem, len(units))
	var eg errgroup.Group
	eg.SetLimit(max(1, e.cfg.Concurrency))
	for idx, u := range units {
		if u.taskSet == nil {
			continue // a v1alpha5 or v1alpha6 component has no policy
		}
		eg.Go(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			found, err := u.taskSet.ApplyPolicy()
			if err != nil {
				return errors.Format("component %s: %w", u.key, err)
			}
			for i := range found {
				found[i].Component = u.key
			}
			problems[idx] = found
			return nil
		})
	}
	if err := eg.Wait(); err != nil {
		return surface(err)
	}
	if err := policy.Error(slices.Concat(problems...)); err != nil {
		return surface(err)
	}
	e.reportPolicies(ctx, units)
	return nil
}

// reportPolicies logs the names in the policies that select nothing in the
// platform, unless a selector chose the components, and the data files that hold
// a Kubernetes object.
func (e *engine) reportPolicies(ctx context.Context, units []*unit) {
	log := logger.FromContext(ctx)
	var policies []*policy.Policy
	for _, u := range units {
		if u.disabled || u.taskSet == nil || u.taskSet.Policy() == nil {
			continue
		}
		p := u.taskSet.Policy()
		policies = append(policies, p)
		for _, f := range p.ObjectFiles() {
			log.InfoContext(ctx, fmt.Sprintf("policy: component %s: %s holds a Kubernetes object and has the type %s from the task %s, so no rule for object selects it", u.key, f.Path, f.Type, f.Task))
		}
	}
	if e.cfg.Subset {
		return
	}
	warnings, kinds := policy.Unused(policies)
	for _, warning := range warnings {
		log.WarnContext(ctx, "policy: "+warning)
	}
	if len(kinds) > 0 {
		log.InfoContext(ctx, "policy: no object of these kinds: "+strings.Join(kinds, ", "))
	}
}

// checkRequired fails when the platform requires a policy of components that have
// none, and names each of them.  A disabled component needs none.
func checkRequired(units []*unit) error {
	var missing []string
	for _, u := range units {
		if !u.policyRequired {
			continue
		}
		switch {
		case u.taskSet == nil && !disabled(u.buildPlan):
			missing = append(missing, fmt.Sprintf("component %s: only a v1beta1 TaskSet can have a policy%s", u.key, u.policyModeLine))
		case u.taskSet != nil && !u.taskSet.Spec.Disabled && u.taskSet.Policy() == nil:
			missing = append(missing, fmt.Sprintf("component %s: spec.policy has no rule%s", u.key, u.policyModeLine))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return surface(errors.Format("the platform requires a policy, so no task ran:\n%s", strings.Join(missing, "\n")))
}
