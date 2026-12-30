mkdir -p components/web components/books

cat <<'EOF' > components/web/typemeta.yaml
apiVersion: v1beta1
kind: TaskSet
EOF

cat <<'EOF' > components/web/typemeta.cue
@extern(embed)
package holos

import "encoding/json"

holos: _ @embed(file=typemeta.yaml)

holos: {
	_buildContext: string | *"{}" @tag(holos_build_context, type=string)
	buildContext:  json.Unmarshal(_buildContext)
}
EOF

cp components/web/typemeta.* components/books/
