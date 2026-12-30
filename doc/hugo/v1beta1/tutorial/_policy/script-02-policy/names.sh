cat <<'EOF' > names.cue
package holos

_policy: {
	object: {
		["apps/v1/Deployment"]: ["default/wbe"]: spec: replicas: 4
		["apps/v1/Deploymnt"]: [_]: spec: replicas:              4
	}
	setings: ["projects/books.json"]: data: name: string
}
EOF
