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
	cueerrors "cuelang.org/go/cue/errors"
	"cuelang.org/go/cue/token"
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
	// policyModeLines holds the line of the policyMode by component key.
	policyModeLines map[string]string
}

// Load loads the platform from a cue value.
func (p *Platform) Load(v cue.Value) error {
	// Validate first to get better error messages.
	if err := v.Validate(cue.Concrete(true)); err != nil {
		return err
	}

	if err := checkComponentsShape(v); err != nil {
		return err
	}

	if err := v.Decode(&p.Platform); err != nil {
		// Return a CUE error unwrapped to preserve CUE's error formatting.
		if v.Err() != nil {
			return v.Err()
		}
		// Keep a short error whole, with its CUE positions.  Go's decode
		// error prints the value it could not decode, so cut a long one.
		if len(err.Error()) <= maxDecodeError {
			return errors.Wrap(err)
		}
		return errors.Format("%s", truncate(err.Error(), maxDecodeError))
	}

	for _, key := range p.keys() {
		if err := ValidateComponentKey(key); err != nil {
			return errors.Wrap(err)
		}
	}
	return nil
}

// maxDecodeError bounds the length of a decode error message.  Go's decode
// error prints the whole value it could not decode, which for a platform can
// be the whole platform.
const maxDecodeError = 512

// truncate shortens s to at most n bytes and appends a marker of the cut.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// Cut on a rune boundary.
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "... (truncated)"
}

// componentsListMsg explains a list-shaped spec.components.
const componentsListMsg = "spec.components is a list, the v1alpha6 author #Platform shape; " +
	"a v1beta1 platform keys each component by its component key: " +
	"import the author/v1beta1 #Platform (see Import the v1beta1 author platform in the v1beta1 upgrade guide)"

// checkComponentsShape fails when spec.components of the platform value v is
// a list.  A list is the shape of the v1alpha6 author #Platform; a v1beta1
// platform keys each component by its component key (schema.md D3).  Without
// this check the decode fails with Go's error, which prints the whole list and
// no CUE position.  The error is a CUE error, so holos prints its positions:
// the field, the conjuncts that make it a list, such as the author #Platform
// definition, and the platform value itself.
func checkComponentsShape(v cue.Value) error {
	components := v.LookupPath(cue.ParsePath("spec.components"))
	if !components.Exists() || components.IncompleteKind() != cue.ListKind {
		return nil
	}
	var positions []token.Pos
	add := func(pos token.Pos) {
		if pos.IsValid() && !slices.Contains(positions, pos) {
			positions = append(positions, pos)
		}
	}
	add(components.Pos())
	if op, args := components.Expr(); op == cue.AndOp {
		for _, arg := range args {
			add(arg.Pos())
		}
	}
	add(v.Pos())
	return &positionsError{msg: componentsListMsg, detail: "spec.components is a list at", positions: positions}
}

// positionsError is a CUE error with a message and the positions that
// contributed to it, so holos prints it like the CUE errors it reports.
// holos logs the message, then prints the CUE details, which head the
// positions with detail rather than the whole message again.
type positionsError struct {
	msg       string
	detail    string
	positions []token.Pos
}

var _ cueerrors.Error = &positionsError{}

func (e *positionsError) Error() string { return e.msg }

func (e *positionsError) Position() token.Pos {
	if len(e.positions) == 0 {
		return token.NoPos
	}
	return e.positions[0]
}

func (e *positionsError) InputPositions() []token.Pos { return e.positions }

func (e *positionsError) Path() []string { return nil }

func (e *positionsError) Msg() (string, []any) { return "%s", []any{e.detail} }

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
	if err := p.checkComponents(holos, root); err != nil {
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

// checkComponents checks each component of the platform value v, which Load
// loaded.  See [component.CheckComponent].  Each struct can be a disjunction with
// a default, which the decode takes and LookupPath does not.
func (p *Platform) checkComponents(v cue.Value, root string) error {
	field := func(v cue.Value, name string) cue.Value {
		v, _ = v.Default()
		return v.LookupPath(cue.MakePath(cue.Str(name)))
	}
	components := field(field(v, "spec"), "components")
	p.policyModeLines = make(map[string]string)
	for _, key := range p.keys() {
		line, err := component.CheckComponent(field(components, key), root)
		if err != nil {
			return errors.Wrap(err)
		}
		p.policyModeLines[key] = line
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
			components = append(components, &component.Component{Key: key, Component: com, PolicyModeLine: p.policyModeLines[key]})
		}
	}
	return components
}
