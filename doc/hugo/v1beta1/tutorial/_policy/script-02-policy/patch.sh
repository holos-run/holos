cat <<'EOF' > components/web/patch.cue
package holos

Component: KustomizeConfig: Kustomization: patches: [{
	target: {kind: "Deployment", name: "web"}
	patch: """
		- op: add
		  path: /spec/replicas
		  value: 2
		"""
}]
EOF
