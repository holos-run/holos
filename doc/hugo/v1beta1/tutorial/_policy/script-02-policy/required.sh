cat <<'EOF' > platform/policy-mode.cue
package holos

holos: spec: components: [string]: policyMode: *"Required" | "Optional"
EOF

rm components/books/policy.cue
