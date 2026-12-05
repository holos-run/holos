package v1beta1

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
)

var _ holos.Component = &Component{}

// Component is one component of a v1beta1 platform.  The component it names
// may be of any api version; its typemeta.yaml decides how it renders.
type Component struct {
	// Key is the key of the component in the platform spec.components struct,
	// unique within the platform.  Injected as the tag variable
	// "holos_component_key" when the component declares it.
	Key       string         `json:"key,omitempty" yaml:"key,omitempty"`
	Component core.Component `json:"component,omitempty" yaml:"component,omitempty"`
}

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
// spec.components struct.  holos render platform passes it to holos render
// component with the hidden --component-key flag, which offers it as the cue
// tag variable holos_component_key, not as a tag, so a component that does not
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
