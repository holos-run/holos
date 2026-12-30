cat <<'EOF' > platform/components.cue
package holos

platform: components: {
	books: {name: "books", path: "components/books"}
	web:   {name: "web", path: "components/web"}
}
EOF
