package holos

// A mixed platform proving per-component backwards compatibility: one
// v1alpha6 component and one v1beta1 component render in one invocation.
// Holos visits components in component key order, so the v1alpha6 component
// keyed alpha6/simple renders before the v1beta1 component keyed task/command.

holos: {
	"apiVersion": "v1beta1"
	"kind":       "Platform"
	"metadata": {
		"name": "default"
	}
	"spec": {
		"components": {
			"alpha6/simple": {
				"annotations": {
					"app.holos.run/description": "simple command generator"
				}
				"labels": {
					"holos.run/component.name": "simple"
				}
				"name": "simple"
				"path": "fixtures/v1beta1/components/alpha6/simple"
			}
			"task/command": {
				"annotations": {
					"app.holos.run/description": "command command task"
				}
				"labels": {
					"holos.run/component.name": "command"
				}
				"name": "command"
				"path": "fixtures/v1beta1/components/task/command"
			}
		}
	}
}
