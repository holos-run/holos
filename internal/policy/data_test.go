package policy

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const books = `{"name": "books", "n": 12345678901234567890, "note": "<&>"}` + "\n"

// TestData holds the rules for a data file of the type settings.
func TestData(t *testing.T) {
	const added = "{\n  \"n\": 12345678901234567890,\n  \"name\": \"books\",\n  \"note\": \"<&>\",\n  \"owner\": \"web\"\n}\n"
	for _, tt := range []struct{ name, src, path, format, file, want, problem string }{
		{name: "added", src: `policy: settings: ["projects/books.json"]: data: owner: "web"`, want: added},
		{name: "plain keys", src: `policy: settings: "projects/books.json": data: owner: "web"`, want: added},
		{name: "directory", src: `policy: settings: [=~"^projects/"]: data: owner: *"web" | string`, want: added},
		{name: "every other type", src: `policy: [!="object"]: [_]: data: owner: "web"`, want: added},
		{name: "one of two types", src: `policy: ["tool" | "settings"]: [_]: data: owner: "web"`, want: added},
		{name: "checked", src: `policy: settings: [_]: {path: =~"^projects/", format: "json", data: name: string}`},
		{name: "field from a fact", src: `policy: settings: [_]: {path: string, format: string, data: {source: path, as: format}}`, file: "{}",
			want: "{\n  \"as\": \"json\",\n  \"source\": \"projects/books.json\"\n}\n"},
		{name: "default struct", src: `policy: settings: [_]: *{data: owner: "web"} | {data: owner: "db"}`, want: added},
		{name: "hidden field and definition", src: `policy: settings: [_]: {_x: 1, #y: 2, data: z?: 3}`},
		{name: "missing", src: `policy: settings: [_]: data: owner: string`, problem: "projects/books.json: data.owner: is missing, and the policy needs string:\n    ./policy.cue:3:"},
		{name: "required", src: `policy: settings: [_]: data: owner!: string`, problem: "data.owner: is missing, and the policy needs it"},
		{name: "conflict", src: `policy: settings: [_]: data: name: "web"`, problem: `data.name: conflicting values "books" and "web"`},
		{name: "error", src: `policy: settings: [_]: data: name: error("no name")`, problem: "data.name: no name"},
		{name: "whole entry", src: `policy: settings: ["projects/books.json"]: error("not here")`, problem: "projects/books.json: not here"},
		{name: "two defaults", src: `policy: settings: [_]: data: x: *"1" | string
policy: settings: [=~"json$"]: data: x: *"2" | string`, problem: "data.x: the policy has more than one default for it:\n    ./policy.cue:3:30\n    ./policy.cue:4:38"},
		{name: "path changed", src: `policy: settings: [_]: path: "x.json"`, problem: `path: conflicting values "projects/books.json" and "x.json"`},
		{name: "format changed", src: `policy: settings: [_]: format: "yaml"`, problem: `format: conflicting values "json" and "yaml"`},
		{name: "field beside data", src: `policy: settings: [_]: owner: "web"`, problem: "owner: is not a field of a data file, which has path, format and data:\n    ./policy.cue:3:"},
		{name: "optional field beside data", src: `policy: settings: [_]: owner?: "web"`, problem: "owner: is not a field of a data file"},

		{name: "another path", src: `policy: settings: ["books.json"]: data: owner: "web"`, file: "broken"},
		{name: "another type", src: `policy: tool: [_]: data: owner: "web"`, file: "broken"},
		{name: "rules for objects", src: `policy: object: [_]: [_]: x: 1`, file: `{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "a"}}`},
		{name: "open type", src: `policy: settings: {["books.json"]: data: owner: "web", ...}`, file: "broken"},

		{name: "list", src: `policy: settings: [_]: data: [...{x: 1, ...}]`, file: `[{"a":1},{"x":1}]`, want: "[\n  {\n    \"a\": 1,\n    \"x\": 1\n  },\n  {\n    \"x\": 1\n  }\n]\n"},
		{name: "null", src: `policy: settings: [_]: data: null`, file: "null"},
		{name: "null labels", src: `policy: settings: [_]: data: metadata: labels: x: "1"`, file: `{"metadata": {"labels": null}}`, problem: "data.metadata.labels: conflicting values "},
		{name: "json stream", src: `policy: settings: [_]: data: x: 1`, file: "{}\n{}\n", problem: "projects/books.json: the file has 2 values"},
		{name: "empty json", src: `policy: settings: [_]: data: x: 1`, file: "\n", problem: "the file has 0 values"},
		{name: "json field twice", src: `policy: settings: [_]: data: x: 1`, file: `{"a": "secretvalue", "a": 1}`, problem: "the JSON has a field twice"},
		{name: "json surrogate", src: `policy: settings: [_]: data: x: 1`, file: `{"a": "\ud800"}`, problem: "not valid Unicode"},
		{name: "broken json", src: `policy: settings: [_]: data: x: 1`, file: "{\nx}", problem: "projects/books.json: not valid JSON at line 2"},

		{name: "yaml", src: `policy: settings: [_]: {format: "yaml", data: owner: "web"}`, path: "a.yaml", file: "---\n# a comment\nz: \"on\"\na: \"\\nb\"\n---\n",
			want: "# a comment\nz: \"on\"\na: \"\\nb\"\nowner: web\n"},
		{name: "yml", src: `policy: settings: [_]: {format: "yaml", data: x: 1}`, path: "a.yml", file: "z: 1.5\n", want: "z: 1.5\nx: 1\n"},
		{name: "yaml unchanged", src: `policy: settings: [_]: data: x: 1`, path: "a.yaml", file: "# a comment\non: yes\nx: 1\n"},
		{name: "yaml stream", src: `policy: settings: [_]: path: string`, path: "a.yaml", file: "a: 1\n---\nb: 1\n", problem: "a.yaml: the file has several documents"},
		{name: "empty yaml", src: `policy: settings: [_]: path: string`, path: "a.yaml", file: "# nothing\n"},
		{name: "format json", src: `policy: settings: [_]: {format: "json", data: x: 1}`, path: "a.conf", format: "json", file: "{}", want: "{\n  \"x\": 1\n}\n"},
		{name: "format yaml", src: `policy: settings: [_]: {format: "yaml", data: x: 1}`, path: "a.json", format: "yaml", file: "{}", want: "{x: 1}\n"},

		{name: "script by path", src: `policy: settings: [=~"^bin/"]: {path: !~" ", data?: x: 1}`, path: "bin/run.sh", file: "secretvalue"},
		{name: "script with data", src: `policy: settings: [_]: data: x: 1`, path: "bin/run.sh", file: "secretvalue", problem: "bin/run.sh: data: the name of the file says neither JSON nor YAML, so it has no data: set artifact: format: on the task deploy, or use a rule for its path alone:\n    ./policy.cue:3:"},
		{name: "script with required data", src: `policy: settings: [_]: data!: _`, path: "bin/run.sh", file: "secretvalue", problem: "so it has no data"},
		{name: "script with format", src: `policy: settings: [_]: format: "json"`, path: "bin/run.sh", file: "secretvalue", problem: "so it has no format"},
		{name: "script by a wrong path", src: `policy: settings: [_]: path: error("no scripts")`, path: "bin/run.sh", problem: "path: no scripts"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.path == "" {
				tt.path = "projects/books.json"
			}
			if tt.file == "" {
				tt.file = books
			}
			if tt.want == "" {
				tt.want = tt.file
			}
			got, problems := apply(t, tt.src, File{Task: "deploy", Path: tt.path, Type: "settings", Format: tt.format, Data: []byte(tt.file)})
			assert.NotContains(t, problems, objectFile)
			assert.NotContains(t, problems, "secretvalue")
			if tt.problem != "" {
				assert.Contains(t, problems, tt.problem)
				return
			}
			assert.Empty(t, problems)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestAlias holds a rule that uses the path, in the syntax of each CUE version.
func TestAlias(t *testing.T) {
	for _, tt := range []struct{ name, version, header, rule string }{
		{"in the brackets", "v0.17.1", "", `[PATH=string]`},
		{"exact name", "v0.17.1", "", `[PATH="projects/books.json"]`},
		{"after the brackets", "v0.18.0", "", `[string]~(PATH,_)`},
		{"exact name after the brackets", "v0.18.0", "", `["projects/books.json"]~(PATH,_)`},
		{"experiment", "v0.17.1", "@experiment(aliasv2)\n", `[string]~(PATH,_)`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			source, root := loadFile(t, tt.version, tt.header+"package p\n\npolicy: settings: "+tt.rule+`: {path: PATH, format: "json", data: source: PATH}`)
			p, err := Load(source, root, func() (Source, error) { return source, nil })
			require.NoError(t, err)
			require.NotNil(t, p)
			assert.Equal(t, tt.header == "", p.copied.Exists())
			for file, want := range map[string]string{
				`{}`:                                "{\n  \"source\": \"projects/books.json\"\n}\n",
				`{"source": "projects/books.json"}`: "",
			} {
				changed, problems, err := p.Apply([]File{{Path: "projects/books.json", Type: "settings", Data: []byte(file)}})
				require.NoError(t, err)
				assert.Empty(t, problems)
				assert.Equal(t, want, string(changed["projects/books.json"]))
			}
			_, problems, err := p.Apply([]File{{Path: "projects/books.json", Type: "settings", Data: []byte(`{"source": "x"}`)}})
			require.NoError(t, err)
			require.Len(t, problems, 1)
			assert.Equal(t, "data.source", problems[0].Field)
			assert.NotEmpty(t, problems[0].Positions)
		})
	}
}

// TestTypes checks which rules each file gets, and what holos says of the
// policy.
func TestTypes(t *testing.T) {
	const configMap = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n"
	p := newPolicy(t, `policy: {
	object: [_]: [_]: x: 1
	settings: [_]: data: y: 2
	empty: {}
	[=~"^t"]: [_]: data: z: 3
}`)
	assert.Equal(t, []string{`[=~"^t"]`, "object", "settings"}, p.Types())
	changed, problems, err := p.Apply([]File{
		{Path: "a.yaml", Data: []byte(configMap)},
		{Path: "b.yaml", Type: "object", Data: []byte(configMap)},
		{Path: "c.yaml", Type: "settings", Data: []byte(configMap)},
		{Path: "d.yaml", Type: "tool", Data: []byte(configMap)},
		{Path: "e.yaml", Type: "other", Data: []byte(configMap)},
		{Path: "f.txt", Type: "object", Format: "json", Data: []byte(`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"}}`)},
	})
	require.NoError(t, err)
	assert.Empty(t, problems)
	got := make(map[string]string)
	for path, data := range changed {
		got[path] = string(data)
	}
	assert.Equal(t, map[string]string{
		"a.yaml": configMap + "x: 1\n",
		"b.yaml": configMap + "x: 1\n",
		"c.yaml": configMap + "\"y\": 2\n",
		"d.yaml": configMap + "z: 3\n",
		"f.txt":  "{\n  \"apiVersion\": \"v1\",\n  \"kind\": \"ConfigMap\",\n  \"metadata\": {\n    \"name\": \"a\"\n  },\n  \"x\": 1\n}\n",
	}, got)

	// A component with a policy says what is not a Kubernetes object, also when
	// its rules are for data files only.
	p = newPolicy(t, `policy: settings: [_]: data: y: 2`)
	_, problems, err = p.Apply([]File{{Task: "deploy", Path: "a.yaml", Data: []byte("a: 1\n")}})
	require.NoError(t, err)
	assert.Contains(t, Error(problems).Error(), "a.yaml: document 1 is not a Kubernetes object: set artifact: type: on the task deploy")
}

// TestSecretInData checks that no error has a value of a Secret that a data
// file holds.
func TestSecretInData(t *testing.T) {
	const value = "c2VjcmV0dmFsdWU="
	const secret = `{"apiVersion": "v1", "kind": "Secret", "metadata": {"name": "a"}, "data": {"key": "` + value + `"}}`
	files := map[string]struct{ data, at string }{
		"object":     {secret, ""},
		"List":       {`{"apiVersion": "v1", "kind": "List", "items": [` + secret + `]}`, "items.0."},
		"SecretList": {`{"apiVersion": "v1", "kind": "SecretList", "items": [{"data": {"key": "` + value + `"}}]}`, "items.0."},
		"field":      {`{"extra": {"manifests": [` + secret + `]}}`, "extra.manifests.0."},
	}
	for _, tt := range []struct{ name, rule, want string }{
		{"string", `data: key: "Forbidden"`, "data.key: conflicts with the policy"},
		{"error", `data: key: error("no data")`, "data.key: no data"},
		{"regular expression", `data: key: !~"^c2"`, "data.key: conflicts with the policy"},
		{"struct", `data: "Forbidden"`, "data: conflicts with the policy"},
		{"missing", `x: string`, "x: is missing"},
	} {
		for name, file := range files {
			t.Run(tt.name+" in "+name, func(t *testing.T) {
				rule := tt.rule
				for _, key := range []string{"items", "manifests"} {
					if strings.Contains(file.at, key) {
						rule = key + ": [...{" + rule + ", ...}]"
					}
				}
				if strings.HasPrefix(file.at, "extra") {
					rule = "extra: " + rule
				}
				_, problems := apply(t, "policy: settings: [_]: data: {"+rule+"}", File{Path: "a.json", Type: "settings", Data: []byte(file.data)})
				assert.Contains(t, problems, "a.json: data."+file.at+tt.want)
				assert.Contains(t, problems, "./policy.cue:3:")
				assert.NotContains(t, problems, value)
			})
		}
	}
	for name, rule := range map[string]string{
		"whole entry":     `"Forbidden"`,
		"copied to path":  `{data: data: key: string, path: data.data.key}`,
		"copied to a new": `{data: _, y: data.data.key}`,
		"whole data":      `{data: "Forbidden"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, problems := apply(t, `policy: settings: [_]: ({_#x: 1} & `+rule+`)`, File{Path: "a.json", Type: "settings", Data: []byte(secret)})
			assert.NotEmpty(t, problems)
			assert.NotContains(t, problems, value)
		})
	}
}

// TestYAML checks what holos reads from a YAML data file, and that a change keeps
// the text of every value.
func TestYAML(t *testing.T) {
	const file = `# a comment
on: {push: null} # another
y: n
point: {x: 1, y: 2}
numbers: [1.20, 1.0, 010, 0o17, 1_000, 1e3, .5, +1, 0.00001, 123456789012345678901]
date: 2026-12-30
time: 1:30
tag: !Ref x
8080: http
folded: >
  a
  b

literal: |

  first
   second
quoted: 'on'
`
	apply := func(t *testing.T, rule, file string) (string, string) {
		return apply(t, `policy: settings: [_]: data: {`+rule+`}`, File{Path: "a.yaml", Type: "settings", Data: []byte(file)})
	}
	got, problems := apply(t, `new: 1`, file)
	assert.Empty(t, problems)
	assert.Equal(t, strings.NewReplacer(">\n  a\n  b\n\n", "|\n  a b\n", "literal: |", "literal: |2").Replace(file)+"new: 1\n", got)

	got, problems = apply(t, `on: push: null, y: "n", date: "2026-12-30", tag: "x", "8080": "http", numbers: [1.2, 1.0, 8, 15, 1000, ...]`, file)
	assert.Empty(t, problems)
	assert.Equal(t, file, got, "a rule reads the text of a word, a date and a key")

	for _, tt := range []struct{ name, rule, file, want, problem string }{
		{"strings", `s: ["on", "y", "1", "", "=", "<<", "2026-12-30", "a b", "a: b", "a #b", " a", "x/y:1", "a\nb", "\u007f"]`, "a: 1\n",
			"a: 1\ns:\n  - \"on\"\n  - \"y\"\n  - \"1\"\n  - \"\"\n  - \"=\"\n  - \"<<\"\n  - \"2026-12-30\"\n  - a b\n  - \"a: b\"\n  - \"a #b\"\n  - \" a\"\n  - \"x/y:1\"\n  - \"a\\nb\"\n  - \"\\x7F\"\n", ""},
		{"values", `"010": {n: null, t: true, f: 1.5, e: 1e-7, "on": [], m: {}}`, "a: 1\n",
			"a: 1\n\"010\":\n  e: 1.0e-7\n  f: 1.5\n  m: {}\n  \"n\": null\n  \"on\": []\n  t: true\n", ""},
		{"nested", `a: b: c: 1`, "a:\n    b: # x\n        d: 1.0\n", "a:\n  b: # x\n    d: 1.0\n    c: 1\n", ""},
		{"list", `l: [...{new: 1, ...}]`, "l:\n- v: 1.0\n- new: 1\n", "l:\n  - v: 1.0\n    new: 1\n  - new: 1\n", ""},
		{"merge key", `b: {x: 1, z: 3}`, "a: &a {x: 1, y: {d: 1}}\nb:\n  <<: *a\n", "a: &a {x: 1, y: {d: 1}}\nb:\n  <<: *a\n  z: 3\n", ""},
		{"below a merge key", `b: "y": e: 2`, "a: &a {x: 1, y: {d: 1}}\nb:\n  <<: *a\n", "", "a.yaml: the policy adds to a value that the mapping at line 3 has from a merge key"},
		{"both of an anchor", `[string]: z: 3`, "a: &a {x: 1}\nb: *a\n", "a: &a {x: 1, z: 3}\nb: *a\n", ""},
		{"one of an anchor", `b: z: 3`, "a: &a {x: 1}\nb: *a\n", "", "a.yaml: the policy changes a value that has an anchor"},
		{"kept by no writer", `z: 3`, "a: 1\nb: [1:30]\n", "", "a.yaml: holos cannot write the YAML of the file so that each value stays as it is, and the policy changes the file: write simpler YAML, or JSON (line 2)"},
		{"key twice as a number", `z: 3`, "1: secretvalue\n0x1: 1\n", "", "a.yaml: the key at line 2 is there twice"},
		{"key twice as a word", `z: 3`, "on: secretvalue\ntrue: 1\n", "", "a.yaml: the key at line 2 is there twice"},
		{"merge key below a key", `z: 3`, "d: &d {a: 2}\ns: {a: 1, <<: *d}\n", "", "a.yaml: the merge key at line 2 is not the first key"},
		{"merge key of a list", `s: z: 3`, "a: &a {x: 1}\nb: &b {x: 2, y: 1}\ns:\n  <<: [*a, *b]\n", "a: &a {x: 1}\nb: &b {x: 2, y: 1}\ns:\n  <<: [*a, *b]\n  z: 3\n", ""},
		{"directive", `z: 3`, "%YAML 1.1\n---\na: on\n", "", "a.yaml: the policy changes the file, and holos cannot keep its directive"},
		{"key twice", `z: 3`, "a: secretvalue\na: 1\n", "", "a.yaml: not valid YAML at its line"},
		{"key twice as text", `z: 3`, "0x1: secretvalue\n\"0x1\": 1\n", "", "a.yaml: not valid YAML at its line"},
		{"list as a key", `z: 3`, "[secretvalue]: 1\n", "", "a.yaml: "},
		{"not a number of JSON", `z: 3`, "a: .inf\n", "", "a.yaml: the number at line 1 is not one that JSON can hold"},
		{"anchor in itself", `z: 3`, "a: &a [*a]\n", "", "a.yaml: not valid YAML"},
		{"broken", `z: 3`, "a: [secretvalue\n", "", "a.yaml: not valid YAML at its line"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, problems := apply(t, tt.rule, tt.file)
			assert.NotContains(t, problems, "secretvalue")
			if tt.problem != "" {
				assert.Contains(t, problems, tt.problem)
				return
			}
			assert.Empty(t, problems)
			assert.Equal(t, tt.want, got)
		})
	}
}
