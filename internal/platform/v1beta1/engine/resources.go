package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/policy"
)

// Resources runs the tasks of the components as [Render] does and stops before
// the policy.  It returns what the policy of each component is unified with, by
// component key (resources.md V5).  It writes nothing to the write-to directory
// or to a component's directory, so it takes no lock.  It checks no policyMode,
// since a site shows its resources before it has a policy.
//
// A v1alpha5 or v1alpha6 component has no policy, so Resources leaves it out with
// a warning.
func Resources(ctx context.Context, cfg Config, components []holos.Component) (map[string]policy.Resources, error) {
	e, err := newEngine(cfg)
	if err != nil {
		return nil, err
	}
	e.tempCharts = true
	defer e.cleanup(ctx)

	units, err := e.compile(ctx, components)
	if err != nil {
		return nil, err
	}
	log := logger.FromContext(ctx)
	units = slices.DeleteFunc(units, func(u *unit) bool {
		if u.taskSet != nil {
			return false
		}
		log.WarnContext(ctx, fmt.Sprintf("component %s: left out: only a v1beta1 TaskSet can have a policy", u.key))
		return true
	})
	g, err := e.merge(ctx, units)
	if err != nil {
		return nil, err
	}
	if err := e.run(ctx, g, units); err != nil {
		return nil, err
	}

	resources := make(map[string]policy.Resources, len(units))
	var problems []policy.Problem
	for _, u := range units {
		r, found, unread := u.taskSet.Resources()
		for _, p := range found {
			p.Component = u.key
			problems = append(problems, p)
		}
		for _, p := range unread {
			p.Component = u.key
			log.WarnContext(ctx, fmt.Sprintf("%s: shown without its data, and a rule that selects it stops the render", p))
		}
		resources[u.key] = r
	}
	if err := policy.ResourcesError(problems); err != nil {
		return nil, surface(err)
	}
	return resources, nil
}
