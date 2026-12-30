package engine

import (
	"context"
	"slices"

	"github.com/holos-run/holos/internal/errors"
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
	return surface(policy.Error(slices.Concat(problems...)))
}
