package v1beta1

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/token"
	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
)

var _ holos.Component = &Component{}

// The values of policyMode (resources.md V3).
const (
	policyRequired = "Required"
	policyOptional = "Optional"
)

// Component is one component of a v1beta1 platform.  The component it names
// may be of any api version; its typemeta.yaml decides how it renders.
type Component struct {
	// Key is the key of the component in the platform spec.components struct,
	// unique within the platform.  Injected as the tag variable
	// "holos_component_key" when the component declares it.
	Key       string         `json:"key,omitempty" yaml:"key,omitempty"`
	Component core.Component `json:"component,omitempty" yaml:"component,omitempty"`
	// PolicyModeLine is the line of the platform that sets the policyMode of
	// Component, as " (file:line:column)", or "".
	PolicyModeLine string `json:"-" yaml:"-"`
}

// CheckComponent checks v, a component of the platform at root.  It fails on a
// field that core.Component does not have, which the decode ignores, and on an
// unknown policyMode.  It returns the PolicyModeLine.
func CheckComponent(v cue.Value, root string) (policyModeLine string, err error) {
	v, _ = v.Default()
	if err := v.Err(); err != nil {
		return "", errors.Wrap(err)
	}
	if err := checkFields(v, reflect.TypeFor[core.Component](), root); err != nil {
		return "", errors.Wrap(err)
	}
	mode := v.LookupPath(cue.ParsePath("policyMode"))
	if !mode.Exists() {
		return "", nil
	}
	line := position(sourcePos(mode), root)
	s, err := mode.String()
	if err != nil {
		return "", errors.Wrap(err)
	}
	if s != policyRequired && s != policyOptional {
		return "", errors.Format("%s: unknown value %q%s: want %q or %q", mode.Path(), s, line, policyRequired, policyOptional)
	}
	return line, nil
}

// sourcePos returns the position that gives v its value.  Several fields can
// make v, such as one of a schema, which says string only, and one of a pattern,
// which has a default.
func sourcePos(v cue.Value) token.Pos {
	var fixed, defaults []token.Pos
	var visit func(v cue.Value)
	visit = func(v cue.Value) {
		if op, args := v.Expr(); op == cue.AndOp {
			for _, arg := range args {
				visit(arg)
			}
			return
		}
		if _, ok := v.Default(); ok {
			defaults = append(defaults, v.Pos())
		} else if v.IsConcrete() {
			fixed = append(fixed, v.Pos())
		}
	}
	visit(v)
	for _, pos := range append(fixed, defaults...) {
		if pos.IsValid() {
			return pos
		}
	}
	return v.Pos()
}

// PolicyRequired reports whether the platform requires a policy of the
// component.
func (c *Component) PolicyRequired() bool { return c.Component.PolicyMode == policyRequired }

// Describe returns the app.holos.run/description annotation, or the component
// name when the annotation is not set.
func (c *Component) Describe() string {
	if val, ok := c.Component.Annotations["app.holos.run/description"]; ok {
		return val
	}
	return c.Component.Name
}

// Path returns the component path relative to the platform root.
func (c *Component) Path() string {
	return filepath.Clean(c.Component.Path)
}

// ComponentKeyer is a component with a key in the platform spec.components
// struct, which only a component of a v1beta1 platform has.
type ComponentKeyer interface {
	ComponentKey() string
}

var _ ComponentKeyer = &Component{}

// ComponentKey returns the key of the component in the platform
// spec.components struct.  The platform engine offers it as the cue tag
// variable holos_component_key, not as a tag, so a component that does not
// declare the holos_component_key tag still renders.
func (c *Component) ComponentKey() string {
	return c.Key
}

// Tags returns the component parameters, name, path, labels and annotations as
// cue tags.  Parameters are sorted by name so the tags are deterministic.  The
// component key is not among them, see [Component.ComponentKey].
func (c *Component) Tags() ([]string, error) {
	size := 2 +
		len(c.Component.Parameters) +
		len(c.Component.Labels) +
		len(c.Component.Annotations)

	tags := make([]string, 0, size)
	keys := make([]string, 0, len(c.Component.Parameters))
	for k := range c.Component.Parameters {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		tags = append(tags, k+"="+c.Component.Parameters[k])
	}
	// Inject holos component metadata tags.
	tags = append(tags, fmt.Sprintf("%s=%s", core.ComponentNameTag, c.Component.Name))
	tags = append(tags, fmt.Sprintf("%s=%s", core.ComponentPathTag, c.Path()))

	if len(c.Component.Labels) > 0 {
		labels, err := json.Marshal(c.Component.Labels)
		if err != nil {
			return nil, errors.Wrap(err)
		}
		tags = append(tags, fmt.Sprintf("%s=%s", core.ComponentLabelsTag, labels))
	}

	if len(c.Component.Annotations) > 0 {
		annotations, err := json.Marshal(c.Component.Annotations)
		if err != nil {
			return nil, errors.Wrap(err)
		}
		tags = append(tags, fmt.Sprintf("%s=%s", core.ComponentAnnotationsTag, annotations))
	}

	return tags, nil
}
