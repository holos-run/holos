cat <<'EOF' > components/web/secret.cue
package holos

Component: Resources: Secret: login: {
	apiVersion: "v1"
	metadata: namespace:  "default"
	stringData: password: "swordfish"
}
EOF

cat <<'EOF' > secrets.cue
package holos

_policy: object: ["v1/Secret"]: [_]: kind: error("use an ExternalSecret")
EOF
