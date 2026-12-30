cat <<'EOF' > components/web/web.cue
package holos

holos: Component.TaskSet

Component: #Kubernetes & {
	Name: "web"
	Resources: Deployment: {
		[NAME=string]: {
			metadata: namespace: "default"
			spec: {
				selector: matchLabels: app: NAME
				template: {
					metadata: labels: app: NAME
					spec: containers: [{
						name:  "podinfo"
						image: "ghcr.io/stefanprodan/podinfo:6.6.2"
					}]
				}
			}
		}
		web: {}
		worker: spec: replicas: 5
	}
}
EOF

cat <<'EOF' > components/web/patch.cue
package holos

Component: KustomizeConfig: Kustomization: patches: [{
	target: {kind: "Deployment", name: "web"}
	patch: """
		- op: add
		  path: /spec/minReadySeconds
		  value: 10
		"""
}]
EOF
