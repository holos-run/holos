// Package v1beta1 loads a v1beta1 platform.  It shares no code with the
// v1alpha6 platform loader, so v1beta1 platform behavior can diverge from
// v1alpha6 without changing it.  See doc/design/v1beta1/README.md.
package v1beta1

import (
	"cuelang.org/go/cue"
	core "github.com/holos-run/holos/api/core/v1beta1"
	component "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
)

var _ holos.Platform = &Platform{}

// Platform represents a v1beta1 platform builder.
type Platform struct {
	Platform core.Platform
}

// Load loads the platform from a cue value.
func (p *Platform) Load(v cue.Value) error {
	// Validate first to get better error messages.
	if err := v.Validate(cue.Concrete(true)); err != nil {
		return err
	}

	if err := v.Decode(&p.Platform); err != nil {
		// Return a CUE error unwrapped to preserve CUE's error formatting.
		if v.Err() != nil {
			return v.Err()
		}
		return errors.Wrap(err)
	}
	return nil
}

// Export encodes the platform resource.
func (p *Platform) Export(encoder holos.Encoder) error {
	if err := encoder.Encode(&p.Platform); err != nil {
		return errors.Wrap(err)
	}
	return nil
}

// Select returns the platform components matching all selectors, in platform
// order.
func (p *Platform) Select(selectors ...holos.Selector) []holos.Component {
	components := make([]holos.Component, 0, len(p.Platform.Spec.Components))
	for _, com := range p.Platform.Spec.Components {
		if holos.IsSelected(com.Labels, selectors...) {
			components = append(components, &component.Component{Component: com})
		}
	}
	return components
}
