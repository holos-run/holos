cat <<'EOF' > reference.cue
package holos

_limits: ready: 5

_policy: object: ["apps/v1/Deployment"]: [_]: spec: minReadySeconds: >=_limits.raedy
EOF
