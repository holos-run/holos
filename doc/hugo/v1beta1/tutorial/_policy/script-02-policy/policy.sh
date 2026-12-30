cat <<'EOF' > policy.cue
package holos

_policy: {
	object: ["apps/v1/Deployment"]: [_]: {
		metadata: labels: team: *"platform" | string
		spec: replicas: *3 | >=3
	}
	settings: ["projects/books.json"]: data: owner: string
}
EOF

cat <<'EOF' > components/web/policy.cue
package holos

holos: spec: policy: _policy
EOF

cp components/web/policy.cue components/books/policy.cue
