// Package v1beta1 loads a v1beta1 platform.  It shares no code with the
// v1alpha6 platform loader, so v1beta1 platform behavior can diverge from
// v1alpha6 without changing it.  See doc/design/v1beta1/README.md.
package v1beta1

import (
	"fmt"
	"slices"
	"unicode"
	"unicode/utf8"

	"cuelang.org/go/cue"
	core "github.com/holos-run/holos/api/core/v1beta1"
	component "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
)

var _ holos.Platform = &Platform{}

// InternalComponentKey is the component key holos reserves for the tasks it
// adds to the platform DAG itself, such as shared vendor tasks.  No platform
// component may use it.  See doc/design/v1beta1/rendering.md R6.
const InternalComponentKey = "holos.internal"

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

	for _, key := range p.keys() {
		if err := ValidateComponentKey(key); err != nil {
			return errors.Wrap(err)
		}
	}
	return nil
}

// LoadDir loads the platform at leaf, relative to the cue module at root, with
// tags.  It is the v1beta1 loader of the platform switch, and shares no code
// with the v1alpha6 loader.
//
// A platform that is bottom fails with CUE's error and its positions, never
// with an empty platform (rendering.md step 1).  LoadDir validates the whole
// instance before it decodes the holos field, so an error anywhere in it
// fails the load, also in a field holos does not export: such a field, read
// by a guard or a comprehension, can otherwise make the platform select no
// component.  Validation reports errors, not incomplete values.  The holos
// field must exist and hold a v1beta1 Platform; the v1alpha5 fallback to the
// root value, which decodes as an empty platform, does not apply.
func (p *Platform) LoadDir(root, leaf string, tags []string) error {
	v, err := component.BuildValue(root, leaf, tags, nil)
	if err != nil {
		return errors.Wrap(err)
	}
	// Hidden(true) extends the check to hidden fields, which Validate skips
	// by default.
	if err := v.Validate(cue.Hidden(true)); err != nil {
		return errors.Wrap(err)
	}
	holos := v.LookupPath(cue.ParsePath("holos"))
	if !holos.Exists() {
		return errors.Format("%s: no holos field: a v1beta1 platform must define holos as its Platform resource", leaf)
	}
	if err := p.Load(holos); err != nil {
		return errors.Wrap(err)
	}
	if kind := p.Platform.Kind; kind != "Platform" {
		return errors.Format("%s: holos field has kind %q, want Platform", leaf, kind)
	}
	if version := p.Platform.APIVersion; version != "v1beta1" {
		return errors.Format("%s: holos field has apiVersion %q, want v1beta1", leaf, version)
	}
	return nil
}

// ValidateComponentKey checks a key of the platform spec.components struct
// against the component key rules of doc/design/v1beta1/schema.md D3: a key is
// non-empty valid UTF-8 without control characters, and is not the reserved
// key holos.internal.  A key may contain colons and slashes.
func ValidateComponentKey(key string) error {
	switch {
	case key == "":
		return errors.Format("invalid component key %q: must not be empty", key)
	case !utf8.ValidString(key):
		return errors.Format("invalid component key %q: must be valid UTF-8", key)
	case key == InternalComponentKey:
		return errors.Format("invalid component key %q: reserved for holos", key)
	}
	for _, r := range key {
		if unicode.IsControl(r) {
			return errors.Format("invalid component key %q: must not contain control character %s", key, fmt.Sprintf("%U", r))
		}
	}
	return nil
}

// keys returns the component keys sorted so iteration is deterministic.
func (p *Platform) keys() []string {
	keys := make([]string, 0, len(p.Platform.Spec.Components))
	for key := range p.Platform.Spec.Components {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// Export encodes the platform resource.
func (p *Platform) Export(encoder holos.Encoder) error {
	if err := encoder.Encode(&p.Platform); err != nil {
		return errors.Wrap(err)
	}
	return nil
}

// Select returns the platform components matching all selectors, sorted by
// component key.
func (p *Platform) Select(selectors ...holos.Selector) []holos.Component {
	components := make([]holos.Component, 0, len(p.Platform.Spec.Components))
	for _, key := range p.keys() {
		com := p.Platform.Spec.Components[key]
		if holos.IsSelected(com.Labels, selectors...) {
			components = append(components, &component.Component{Key: key, Component: com})
		}
	}
	return components
}
