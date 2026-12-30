holos render platform --log-level debug 2>&1 | grep -c swordfish || true
holos render component components/web --log-level debug 2>&1 | grep -c swordfish || true
