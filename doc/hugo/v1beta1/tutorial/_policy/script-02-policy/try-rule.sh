cat <<'EOF' > secrets.cue
package holos

_policy: object: ["v1/Secret"]: [_]: stringData?: error("use an ExternalSecret")
EOF
