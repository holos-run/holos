package holos

// Configure all component kinds to validate against the policy directory.
#ComponentConfig: {
	Name: _
	Tasks: {
		// The validate task runs holos cue vet on the rendered manifest.
		validate: {
			kind: "Command"
			// The manifest the component renders.
			inputs: ["\(Name).gen.yaml"]
			// Note --path maps each resource to a top level field named by the kind.
			command: args: [
				holos.buildContext.holosExecutable,
				"cue",
				"vet",
				"./policy",
				"--path=\"namespace\"",
				"--path=metadata.namespace",
				"--path=strings.ToLower(kind)",
				"--path=metadata.name",
				"\(holos.buildContext.tempDir)/\(Name).gen.yaml",
			]
		}
		// Write the deployed file only after the validate task passes.
		deploy: dependsOn: validate: {}
	}
}
