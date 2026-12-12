package holos

import "github.com/holos-run/holos/api/author/v1alpha5:author"

#ComponentConfig: author.#ComponentConfig & {
	Name:      _Tags.component.name
	Path:      _Tags.component.path
	Resources: #Resources

	// labels is an optional field, guard references to it.
	if _Tags.component.labels != _|_ {
		Labels: _Tags.component.labels
	}

	// annotations is an optional field, guard references to it.
	if _Tags.component.annotations != _|_ {
		Annotations: _Tags.component.annotations
	}
}

// https://holos.run/docs/holos/v1alpha5/api/author/#type-kubernetes
#Kubernetes: close({
	#ComponentConfig
	author.#Kubernetes
})

// https://holos.run/docs/holos/v1alpha5/api/author/#type-kustomize
#Kustomize: close({
	#ComponentConfig
	author.#Kustomize
})

// https://holos.run/docs/holos/v1alpha5/api/author/#type-helm
#Helm: close({
	#ComponentConfig
	author.#Helm
})
