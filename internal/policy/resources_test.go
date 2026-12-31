package policy

import (
	"bytes"
	"encoding/json"
	"testing"

	"cuelang.org/go/cue/cuecontext"
	cueyaml "cuelang.org/go/encoding/yaml"
	"github.com/holos-run/holos/internal/holos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewResources(t *testing.T) {
	cm := func(name, data string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + name + "}\ndata: {k: " + data + "}\n"
	}
	for _, tt := range []struct {
		name  string
		files []File
		// want is JSON.
		want             string
		problems, unread []string
	}{
		{name: "no file", want: `{}`},
		{
			name: "objects by kind and name",
			files: []File{{Path: "a.yaml", Data: []byte(`
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: prod, labels: null}
spec: {replicas: 2}
---
# An empty document.
---
apiVersion: v1
kind: Secret
metadata: {name: web}
data: {key: c2VjcmV0}
`)}},
			want: `{"object": {
				"apps/v1/Deployment": {"prod/web": {"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "web", "namespace": "prod"}, "spec": {"replicas": 2}}},
				"v1/Secret": {"web": {"apiVersion": "v1", "kind": "Secret", "metadata": {"name": "web"}, "data": {"key": "c2VjcmV0"}}}
			}}`,
		},
		{
			name:  "the items of a list",
			files: []File{{Path: "a.json", Type: "object", Data: []byte(`{"apiVersion": "v1", "kind": "SecretList", "items": [{"metadata": {"name": "a"}}]}`)}},
			want:  `{"object": {"v1/Secret": {"a": {"apiVersion": "v1", "kind": "Secret", "metadata": {"name": "a"}}}}}`,
		},
		{
			name: "data files by path",
			files: []File{
				{Path: "p/books.json", Type: "settings", Data: []byte(`{"n": 1.50}`)},
				{Path: "p/null.json", Type: "settings", Data: []byte(`null`)},
				{Path: "p/a.conf", Type: "settings", Format: "yaml", Data: []byte("on: 2001-01-01\n")},
				{Path: "run.sh", Type: "script", Data: []byte("echo: [")},
			},
			want: `{
				"settings": {
					"p/books.json": {"path": "p/books.json", "format": "json", "data": {"n": 1.50}},
					"p/null.json": {"path": "p/null.json", "format": "json", "data": null},
					"p/a.conf": {"path": "p/a.conf", "format": "yaml", "data": {"on": "2001-01-01"}}
				},
				"script": {"run.sh": {"path": "run.sh"}}
			}`,
		},
		{
			name: "a data file that holos cannot read",
			files: []File{
				{Path: "a.yaml", Type: "settings", Data: []byte("a: 1\n---\na: 2\n")},
				{Path: "b.json", Type: "settings", Data: []byte(`{}`)},
			},
			want:   `{"settings": {"a.yaml": {"path": "a.yaml", "format": "yaml"}, "b.json": {"path": "b.json", "format": "json", "data": {}}}}`,
			unread: []string{"component : a.yaml: "},
		},
		{
			name:  "equal objects in two files",
			files: []File{{Path: "a.yaml", Data: []byte(cm("x", "a"))}, {Path: "b.yaml", Data: []byte(cm("x", "a"))}},
			want:  `{"object": {"v1/ConfigMap": {"x": {"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "x"}, "data": {"k": "a"}}}}}`,
		},
		{
			name: "every problem",
			files: []File{
				{Path: "a.yaml", Data: []byte(cm("x", "a"))},
				{Path: "b.yaml", Data: []byte(cm("x", "b"))},
				{Path: "c.yaml", Task: "copy", Data: []byte("a: 1\n")},
				{Path: "d.yaml", Data: []byte(cm("z", "a") + "---\n" + cm("z", "a"))},
			},
			problems: []string{
				"component : b.yaml: v1/ConfigMap x: the file a.yaml has the object too, with other content",
				"component : c.yaml: document 1 is not a Kubernetes object: set artifact: type: on the task copy",
				"component : d.yaml: v1/ConfigMap z: document 2 duplicates document 1",
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, problems, unread := NewResources(tt.files)
			contain := func(want []string, got []Problem) {
				t.Helper()
				require.Len(t, got, len(want))
				for i := range want {
					assert.Contains(t, got[i].String(), want[i])
				}
			}
			contain(tt.problems, problems)
			contain(tt.unread, unread)
			if tt.problems != nil {
				assert.Nil(t, got)
				return
			}
			data, err := json.Marshal(got)
			require.NoError(t, err)
			assert.JSONEq(t, tt.want, string(data))
		})
	}
}

// TestResourcesYAML checks that cue reads the same values from the YAML and the
// JSON of the resources.
func TestResourcesYAML(t *testing.T) {
	r, problems, unread := NewResources([]File{{Path: "a.json", Type: "settings", Data: []byte(`{
		"numbers": [0, -1, 1.50, 1e3, 1E-7, 9007199254740993, 18446744073709551615],
		"strings": ["", "~", "null", "on", "yes", "true", "010", "0x1F", "0o17", "0b1", "1_000", "1.5", "1e3", ".inf",
			"2001-01-01", "12:30:45", "a: b", "- a", "# a", "!a", "&a", "*a", "<<", "=", " a ", "\na\n", "a\n\n", "\n\na\nb", "\n  a\nb", " a\nb", "\ta\nb", "\u0085a\nb", "\u2028a\nb", "a\n\tb", "a\r\nb", "a\tb", "\u007f", "é", "\"'"],
		"on": null, "010": true, "": []
	}`)}})
	require.Empty(t, problems)
	require.Empty(t, unread)

	encode := func(format string) []byte {
		var buf bytes.Buffer
		e, err := holos.NewEncoder(format, &buf)
		require.NoError(t, err)
		require.NoError(t, e.Encode(r))
		require.NoError(t, e.Close())
		return buf.Bytes()
	}
	text := encode("yaml")
	assert.Contains(t, string(text), "- 1.50\n")
	file, err := cueyaml.Extract("resources.yaml", text)
	require.NoError(t, err)
	got, err := cuecontext.New().BuildFile(file).MarshalJSON()
	require.NoError(t, err)
	assert.JSONEq(t, string(encode("json")), string(got))
}
