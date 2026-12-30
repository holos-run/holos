cat <<'EOF' > components/books/books.json
{
  "name": "books",
  "owner": "library-team"
}
EOF

cat <<'EOF' > components/books/books.cue
package holos

import "github.com/holos-run/holos/api/core/v1beta1:core"

holos: core.#TaskSet & {
	metadata: name: "books"
	spec: tasks: {
		read: {
			kind:   "File"
			output: "books.json"
			file: source: "books.json"
		}
		deploy: {
			kind:     "Artifact"
			inputs:   ["books.json"]
			artifact: {path: "projects/books.json", type: "settings"}
		}
	}
}
EOF
