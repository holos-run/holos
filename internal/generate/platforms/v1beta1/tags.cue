package holos

import (
	"encoding/json"

	"github.com/holos-run/holos/api/core/v1beta1:core"
)

// Note: tags should have a reasonable default value for cue export.
_Tags: {
	// key is the component key, which names this component instance in the
	// platform spec.components struct.  Unlike the component path, the key is
	// unique within the platform.
	// holos render platform sets it as a tag variable, so a platform that does
	// not declare it still renders.
	key: string | *"no-key" @tag(holos_component_key, type=string, var=holos_component_key)

	// Standardized parameters
	component: core.#Component & {
		name: string | *"no-name" @tag(holos_component_name, type=string)
		path: string | *"no-path" @tag(holos_component_path, type=string)

		_labels_json: string | *"" @tag(holos_component_labels, type=string)
		_labels: {}
		if _labels_json != "" {
			_labels: json.Unmarshal(_labels_json)
		}
		for k, v in _labels {
			labels: (k): v
		}

		_annotations_json: string | *"" @tag(holos_component_annotations, type=string)
		_annotations: {}
		if _annotations_json != "" {
			_annotations: json.Unmarshal(_annotations_json)
		}
		for k, v in _annotations {
			annotations: (k): v
		}
	}
}
