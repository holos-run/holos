package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// loadSource returns the policy that src, a CUE file policy.cue, sets.
func loadSource(t testing.TB, src string) (Source, string) {
	t.Helper()
	return loadFile(t, "v0.17.1", "package p\n\n"+src)
}

// loadFile returns the policy of the CUE file policy.cue, in a module with the
// language version.
func loadFile(t testing.TB, version, content string) (Source, string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "cue.mod"), 0o777))
	require.NoError(t, os.WriteFile(filepath.Join(root, "cue.mod", "module.cue"), []byte("module: \"example.com/site\"\nlanguage: version: \""+version+"\"\n"), 0o666))
	require.NoError(t, os.WriteFile(filepath.Join(root, "policy.cue"), []byte(content), 0o666))
	inst := load.Instances([]string{"."}, &load.Config{Dir: root})[0]
	require.NoError(t, inst.Err)
	v := cuecontext.New().BuildInstance(inst)
	return Source{Policy: v.LookupPath(cue.ParsePath("policy")), Files: inst.Files}, root
}

// newPolicy loads the policy that src sets.
func newPolicy(t *testing.T, src string) *Policy {
	t.Helper()
	source, root := loadSource(t, src)
	p, err := Load(source, root, func() (Source, error) { return source, nil })
	require.NoError(t, err)
	require.NotNil(t, p)
	return p
}

// apply applies the policy that src sets to one file.  It returns the file and
// the problems, one on each line.
func apply(t *testing.T, src string, f File) (data, problems string) {
	t.Helper()
	p := newPolicy(t, src)
	require.True(t, p.copied.Exists(), "the policy was not copied")
	before := string(f.Data)
	changed, found, err := p.Apply([]File{f})
	require.NoError(t, err)
	assert.Equal(t, before, string(f.Data), "Apply modified the file")

	// The copy and the original agree, so a copy hides no problem.
	original := &evaluator{policy: mustReload(t, p).Policy, root: p.root}
	want, wantFound, err := original.apply([]File{f})
	require.NoError(t, err)
	assert.Equal(t, want, changed)
	assert.Len(t, found, len(wantFound))

	var lines []string
	for _, problem := range found {
		lines = append(lines, problem.String())
	}
	if len(lines) > 0 {
		assert.Empty(t, changed)
	}
	data = before
	if c, ok := changed[f.Path]; ok {
		data = string(c)
	}
	return data, strings.Join(lines, "\n")
}

func mustReload(t *testing.T, p *Policy) Source {
	t.Helper()
	s, err := p.reload()
	require.NoError(t, err)
	return s
}

const deployment = `# a comment
kind: Deployment
apiVersion: apps/v1
metadata: {name: coredns, namespace: kube-system}
`

// TestTable holds the table of resources.md, "The structure of a policy".
func TestTable(t *testing.T) {
	const added = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: coredns\n  namespace: kube-system\nspec:\n  replicas: 3\n"
	two, five := deployment+"spec: {replicas: 2}\n", deployment+"spec: {replicas: 5}\n"
	for _, tt := range []struct{ rule, file, want, problem string }{
		{"3", deployment, added, ""},
		{"3", two, "", "spec.replicas: conflicting values 2 and 3"},
		{"3", five, "", "spec.replicas: conflicting values 5 and 3"},
		{">=3", deployment, "", "spec.replicas: is missing, and the policy needs >=3"},
		{">=3", two, "", "spec.replicas: invalid value 2 (out of bound >=3)"},
		{">=3", five, five, ""},
		{"*3 | >=3", deployment, added, ""},
		{"*3 | >=3", two, "", "spec.replicas: "},
		{"*3 | >=3", five, five, ""},
	} {
		t.Run(tt.rule+" "+strings.TrimSpace(strings.TrimPrefix(tt.file, deployment)), func(t *testing.T) {
			got, problems := apply(t, `policy: object: ["apps/v1/Deployment"]: ["kube-system/coredns"]: spec: replicas: `+tt.rule,
				File{Task: "deploy", Path: "a/b.yaml", Data: []byte(tt.file)})
			if tt.problem == "" {
				assert.Empty(t, problems)
				assert.Equal(t, tt.want, got)
				return
			}
			assert.Contains(t, problems, "a/b.yaml: apps/v1/Deployment kube-system/coredns: "+tt.problem)
			assert.Contains(t, problems, "\n    ./policy.cue:3:")
			assert.NotContains(t, problems, "empty disjunction")
			assert.NotContains(t, problems, objectFile)
		})
	}
}

// TestExample runs the worked example of resources.md.
func TestExample(t *testing.T) {
	p := newPolicy(t, `policy: object: {
	["v1/Secret"]: [_]: kind: error("use an ExternalSecret")
	["apps/v1/Deployment"]: [_]: spec: replicas: *2 | >=2
}
`)
	const file = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: vault
  namespace: vault
spec:
  paused: false
---
apiVersion: v1
kind: Secret
metadata:
  name: vault-unseal
  namespace: vault
data:
  key: ZXhhbXBsZQ==
`
	_, problems, err := p.Apply([]File{{Task: "deploy", Path: "components/vault/vault.gen.yaml", Data: []byte(file)}})
	require.NoError(t, err)
	for i := range problems {
		problems[i].Component = "vault"
	}
	assert.EqualError(t, Error(problems), `the policy stops the render, so no artifact was written:
component vault: components/vault/vault.gen.yaml: v1/Secret vault/vault-unseal: kind: use an ExternalSecret:
    ./policy.cue:4:28`)
}

// TestRules holds the forms of a rule, with what they add to a ConfigMap.
func TestRules(t *testing.T) {
	const configMap = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n"
	for _, tt := range []struct{ name, src, file, want, problem string }{
		{name: "nothing selected", src: `policy: object: ["v1/Secret"]: [_]: x: 1`},
		{name: "rule for an object elsewhere", src: `policy: object: ["v1/ConfigMap"]: ["other"]: data: x: >=3`},
		{name: "plain keys", src: `policy: object: "v1/ConfigMap": a: data: x: "1"`, want: "apiVersion: v1\ndata:\n  x: \"1\"\nkind: ConfigMap\nmetadata:\n  name: a\n"},
		{name: "type in brackets", src: `policy: ["object"]: ["v1/ConfigMap"]: a: data: x: "1"`, want: "apiVersion: v1\ndata:\n  x: \"1\"\nkind: ConfigMap\nmetadata:\n  name: a\n"},
		{name: "plain key and pattern", src: `policy: object: "v1/ConfigMap": a: x: 1
policy: object: [_]: [_]: z: 2`, want: configMap + "x: 1\nz: 2\n"},
		{name: "alias of each key", src: `policy: object: [K=string]: [N=string]: x: "\(K) \(N)"`, want: configMap + "x: v1/ConfigMap a\n"},
		{name: "regular expression", src: `policy: object: [=~"^v1/"]: [!="b"]: x: 1`, want: configMap + "x: 1\n"},
		{name: "reference in the object", src: `policy: object: [_]: [_]: {metadata: name: string, x: metadata.name}`, want: configMap + "x: a\n"},
		{name: "condition on the object", src: `policy: object: [_]: [_]: {metadata: name: string, if metadata.name == "a" {x: 1}, if metadata.name == "b" {y: 1}}`, want: configMap + "x: 1\n"},
		{name: "definition", src: `#D: {kind: string, ...}
policy: object: [_]: [_]: #D & {x: 1}`, want: configMap + "x: 1\n"},
		{name: "closed definition", src: `#D: {apiVersion: _, kind: _}
policy: object: [_]: [_]: #D`, problem: "metadata: field not allowed"},
		{name: "comprehension of rules", src: `policy: object: {for k in ["v1/ConfigMap", "v1/Pod"] {(k): [_]: x: 1}}`, want: configMap + "x: 1\n"},
		{name: "let and builtin", src: `import "strings"
let L = strings.ToUpper("abc")
policy: object: [_]: [_]: x: L`, want: configMap + "x: ABC\n"},
		{name: "hidden field and definition add nothing", src: `policy: object: [_]: [_]: {_x: 1, #y: 2, z?: 3}`},
		{name: "null labels", src: `policy: object: [_]: [_]: metadata: labels: x: "1"`, file: configMap + "  labels: null\n  annotations: null\n",
			want: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  annotations: null\n  labels:\n    x: \"1\"\n  name: a\n"},
		{name: "null labels, checked", src: `policy: object: [_]: [_]: metadata: labels: [string]: string`, file: configMap + "  labels: null\n"},
		{name: "namespace", src: `policy: object: [_]: [_]: metadata: namespace: "x"`, problem: "metadata.namespace: the policy cannot add it"},
		{name: "kind", src: `policy: object: [_]: [_]: kind: "Pod"`, problem: `kind: conflicting values "ConfigMap" and "Pod"`},
		{name: "error", src: `policy: object: [_]: [_]: kind: error("no ConfigMap")`, problem: "kind: no ConfigMap"},
		{name: "error in a disjunction", src: `policy: object: [_]: [_]: kind: "Pod" | error("no ConfigMap")`, problem: "kind: no ConfigMap"},
		{name: "required field", src: `policy: object: [_]: [_]: x!: string`, problem: "x: is missing, and the policy needs it"},
		{name: "two defaults", src: `policy: object: [_]: [_]: x: *"1" | string
policy: object: [_]: ["a"]: x: *"2" | string`, problem: "x: the policy has more than one default for it:\n    ./policy.cue:3:27\n    ./policy.cue:4:29"},
		{name: "broken reference in the rule", src: `_v: {a: 1}
policy: object: [_]: [_]: x: _v.b`, problem: "x: undefined field: b"},
		{name: "undecided condition in the rule", src: `_env: string
policy: object: [_]: [_]: {if _env == "prod" {x: 1}}`, problem: "non-concrete value string"},
		{name: "list item", src: `policy: object: [_]: [_]: l: [...{image: =~"@" | error("pin it"), pull: "Always", ...}]`, file: configMap + "l:\n- image: a@b\n- image: b\n", problem: "l.1.image: pin it"},
		{name: "added to a list item", src: `policy: object: [_]: [_]: l: [...{pull: "Always", ...}]`, file: configMap + "l:\n- image: a@b\n", want: "apiVersion: v1\nkind: ConfigMap\nl:\n- image: a@b\n  pull: Always\nmetadata:\n  name: a\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.file == "" {
				tt.file = configMap
			}
			if tt.want == "" {
				tt.want = tt.file
			}
			got, problems := apply(t, tt.src, File{Path: "a.yaml", Data: []byte(tt.file)})
			if tt.problem != "" {
				assert.Contains(t, problems, tt.problem)
				return
			}
			assert.Empty(t, problems)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestLoad holds the policies that stop a render before a task runs, and those
// without a rule.
func TestLoad(t *testing.T) {
	for _, tt := range []struct{ name, src, want string }{
		{"empty", `policy: {}`, ""},
		{"open", `policy: {...}`, ""},
		{"schema", `policy: {[string]: _}`, ""},
		{"no kind", `policy: object: {}`, ""},
		{"not a struct", `policy: "x"`, "spec.policy is of type string (./policy.cue:3:1)"},
		{"kind too shallow", `policy: object: ["v1/Secret"]: "Forbidden"`, `spec.policy.object["v1/Secret"] is of type string (./policy.cue:3:17)`},
		{"name too shallow", `policy: object: ["v1/Secret"]: [_]: "Forbidden"`, `spec.policy.object["v1/Secret"][_] is of type string`},
		{"kind without a version", `policy: object: ["Deployment"]: [_]: x: 1`, "Deployment is not <apiVersion>/<kind>, such as apps/v1/Deployment (./policy.cue:3:18)"},
		{"plain kind without a version", `policy: object: Deployment: [_]: x: 1`, "Deployment is not <apiVersion>/<kind>, such as apps/v1/Deployment"},
		{"one of two kinds", `policy: object: ["v1/Pod" | "Deployment"]: [_]: x: 1`, "Deployment is not <apiVersion>/<kind>"},
		{"one of two kinds with a default", `policy: object: [*"v1/Pod" | "Deployment"]: [_]: x: 1`, "Deployment is not <apiVersion>/<kind>"},
		{"validator of a kind", `policy: object: ["v1/Pod"]: matchN(0, [{x!: _}])`, `spec.policy.object["v1/Pod"] is of type _`},
		{"validator of a type", `policy: object: matchN(0, [{x!: _}])`, "spec.policy.object is of type _"},
		{"kind with an empty part", `policy: object: ["/v1/Pod"]: [_]: x: 1`, "/v1/Pod is not <apiVersion>/<kind>"},
		{"optional key", `policy: object: "v1/Pod"?: [_]: x: 1`, "has no ? and no !"},
		{"type too shallow", `policy: settings: "Forbidden"`, "spec.policy.settings is of type string (./policy.cue:3:"},
		{"path too shallow", `policy: settings: ["a.json"]: "Forbidden"`, `spec.policy.settings["a.json"] is of type string (./policy.cue:3:20): the policy of a data file is a struct`},
		{"path of another directory", `policy: settings: ["../a.json"]: data: x: 1`, `spec.policy.settings["../a.json"]: "../a.json" is not the path of a file below the write-to directory, such as projects/books.json (./policy.cue:3:20)`},
		{"path that is not clean", `policy: settings: "./a.json": data: x: 1`, `"./a.json" is not the path of a file`},
		{"one of two paths", `policy: settings: ["a.json" | "/a.json"]: data: x: 1`, `"/a.json" is not the path of a file`},
		{"optional path", `policy: settings: "a.json"?: data: x: 1`, "has no ? and no !"},
		{"undecided data file type", `_x: string
policy: settings: {if _x == "a" {[_]: data: x: 1}}`, "spec.policy.settings: "},
		{"pattern for every type", `policy: [_]: ["v1/Pod"]: [_]: x: 1`, "spec.policy[_] (./policy.cue:3:10) selects Kubernetes objects and data files"},
		{"object and another type", `policy: ["object" | "settings"]: ["a.json"]: data: x: 1`, "selects Kubernetes objects and data files"},
		{"another type and a pattern for object", `policy: ["settings" | =~"^obj"]: [_]: data: x: 1`, "selects Kubernetes objects and data files"},
		{"object and a pattern", `policy: ["object" | =~"^set"]: [_]: data: x: 1`, "selects Kubernetes objects and data files"},
		{"default and object below &", `policy: [(*"settings" | "object") & string]: [_]: data: x: 1`, "selects Kubernetes objects and data files"},
		{"default and any type below &", `policy: [(*"settings" | string) & !="q"]: [_]: data: x: 1`, "selects Kubernetes objects and data files"},
		{"default and any type", `policy: [*"settings" | string]: [_]: data: x: 1`, "selects Kubernetes objects and data files"},
		{"default by reference", `_t: (*"settings" | "object") & string
policy: [_t]: [_]: data: x: 1`, "selects Kubernetes objects and data files"},
		{"one of two kinds below &", `policy: object: [("v1/Secret" | "Pod") & string]: [_]: x: 1`, "Pod is not <apiVersion>/<kind>"},
		{"one of two paths below &", `policy: settings: [("a.json" | "./b") & string]: data: x: 1`, `"./b" is not the path of a file`},
		{"closed struct for every type", `policy: [string]: [string]: close({path: _, format: _})`, "selects Kubernetes objects and data files"},
		{"path and a pattern", `policy: settings: ["./a.json" | =~"^b"]: data: x: 1`, `"./a.json" is not the path of a file`},
		{"schema of three keys", `policy: [string]: [string]: [string]: _`, ""},
		{"schema of the types", `policy: {[string]: {...}}`, ""},
		{"error", `policy: object: {a: 1} & {a: 2}`, "conflicting values"},
		{"undecided policy", `_x: string
policy: {if _x == "a" {object: ["v1/Pod"]: [_]: x: 1}}`, "spec.policy: "},
		{"undecided type", `_x: string
policy: object: {if _x == "a" {["v1/Pod"]: [_]: x: 1}}`, "spec.policy.object: "},
		{"undecided kind", `_x: string
policy: object: ["v1/Pod"]: {if _x == "a" {[_]: x: 1}}`, `spec.policy.object["v1/Pod"]: `},
		{"two structs to choose from", `policy: object: {["v1/Pod"]: [_]: x: 1} | {["v1/Pod"]: [_]: x: 2}`, "spec.policy.object"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			source, root := loadSource(t, tt.src)
			p, err := Load(source, root, nil)
			assert.Nil(t, p)
			if tt.want == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

// TestCopy holds the policies that holos does not copy, since a copy would
// decide something else, and some that it copies.
func TestCopy(t *testing.T) {
	const secret = "apiVersion: v1\nkind: Secret\nmetadata: {name: a, labels: {b: c}}\ndata: {key: value}\n"
	for _, tt := range []struct {
		name, src string
		copied    bool
		problem   string // none when empty
	}{
		{name: "definition", src: `#P: object: ["v1/Secret"]: [_]: {apiVersion: _, kind: _, metadata: _}
policy: #P`, problem: "data: conflicts with the policy"},
		{name: "definition of a value", src: `_q: object: ["v1/Secret"]: [_]: {metadata: name: string, ...}
#P: _q
policy: #P`, problem: "metadata.labels: conflicts with the policy"},
		{name: "definition of the kinds", src: `#R: ["v1/Secret"]: [_]: {apiVersion: _, kind: _, metadata: _}
policy: object: #R`, problem: "data: conflicts with the policy"},
		{name: "definition of the names", src: `#R: [_]: {apiVersion: _, kind: _, metadata: _}
policy: object: ["v1/Secret"]: #R`, problem: "data: conflicts with the policy"},
		{name: "field in a definition", src: `#S: policy: object: ["v1/Secret"]: [_]: {apiVersion: _, kind: _, metadata: _}
_s: #S
policy: _s.policy`, problem: "data: conflicts with the policy"},
		{name: "definition with a regular expression", src: `#P: object: [=~"Secret$"]: [_]: {apiVersion: _, kind: _, metadata: _}
policy: #P`, problem: "data: conflicts with the policy"},
		{name: "experiment", src: `#S: {apiVersion: _, kind: _, metadata: _}
policy: object: ["v1/Secret"]: [_]: {#S, data: _}`, problem: "data: conflicts with the policy"},
		{name: "definition with a data file", src: `#P: {object: ["v1/Secret"]: [_]: {apiVersion: _, kind: _, metadata: _}, settings: [_]: data: _}
policy: #P`, problem: "data: conflicts with the policy"},
		{name: "definition of the names, by path", src: `#R: [_]: {apiVersion: _, kind: _, metadata: _}
policy: object: "v1/Secret": #R`, problem: "v1/Secret a: data: conflicts with the policy"},
		{name: "definition of a rule", src: `#S: {apiVersion: _, kind: _, metadata: _}
policy: object: ["v1/Secret"]: [_]: #S`, copied: true, problem: "data: conflicts with the policy"},
		{name: "comparison of structs", copied: true, src: `policy: object: ["v1/Secret"]: [_]: {data: _, if data == {key: "value"} {metadata: labels: x: "1"}}`},
		{name: "validator", copied: true, src: `policy: object: ["v1/Secret"]: [_]: matchN(0, [{data!: _, ...}])`, problem: "conflicts with the policy"},
		{name: "regular expression through a package", src: `#Component: {policy: {...}, taskSet: spec: "policy": policy}
_policy: object: [=~"Secret$"]: [_]: metadata: labels: x: "1"
_f: #Component & {policy: _policy}
policy: _f.taskSet.spec.policy`},
		{name: "definition of a rule through a package", src: `#Component: {policy: {...}, taskSet: spec: "policy": policy}
#S: {apiVersion: _, kind: _, metadata: _}
_policy: object: [=~"Secret$"]: [_]: #S
_f: #Component & {policy: _policy}
policy: _f.taskSet.spec.policy`, problem: "data: conflicts with the policy"},
		{name: "through a package", src: `#Component: {policy: {...}, taskSet: spec: "policy": policy}
#Meta: {config: components: [string]: policy: {...}, out: {for k in ["a"] {(k): (#Component & {policy: config.components[k].policy}).taskSet}}, ...}
_policy: object: ["v1/Secret"]: [_]: metadata: labels: x: "1"
_f: #Meta & {config: components: [string]: policy: _policy, config: components: a: {}}
policy: _f.out.a.spec.policy`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			header := ""
			if tt.name == "experiment" {
				header = "@experiment(explicitopen)\n"
			}
			source, root := loadFile(t, "v0.17.1", header+"package p\n\n"+tt.src)
			p, err := Load(source, root, func() (Source, error) { return source, nil })
			require.NoError(t, err)
			require.NotNil(t, p)
			assert.Equal(t, tt.copied, p.copied.Exists())
			changed, problems, err := p.Apply([]File{{Path: "a.yaml", Data: []byte(secret)}})
			require.NoError(t, err)
			if tt.problem == "" {
				assert.Empty(t, problems)
				assert.Contains(t, string(changed["a.yaml"]), `x: "1"`)
				return
			}
			require.NotEmpty(t, problems)
			assert.Contains(t, Error(problems).Error(), tt.problem)
		})
	}
}

// TestFiles holds what the policy reads from a file, and the files that stop a
// render.  The rule adds a label to each v1/Secret.
func TestFiles(t *testing.T) {
	const (
		a       = "apiVersion: v1\nkind: Secret\nmetadata:\n  name: a\n"
		b       = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: b\n"
		labeled = "apiVersion: v1\nkind: Secret\nmetadata:\n  labels:\n    x: \"1\"\n  name: a\n"
	)
	for _, tt := range []struct{ name, path, file, want, problem string }{
		{name: "stream", file: "---\n# empty\n---\n" + b + "---\n" + a + "---\n", want: b + "---\n" + labeled},
		{name: "empty", file: ""},
		{name: "list", file: `{apiVersion: v1, kind: List, items: [{apiVersion: v1, kind: Secret, metadata: {name: a}}]}`,
			want: "apiVersion: v1\nitems:\n- apiVersion: v1\n  kind: Secret\n  metadata:\n    labels:\n      x: \"1\"\n    name: a\nkind: List\n"},
		{name: "list of secrets", file: `{apiVersion: v1, kind: SecretList, items: [{metadata: {name: a}}]}`,
			want: "apiVersion: v1\nitems:\n- apiVersion: v1\n  kind: Secret\n  metadata:\n    labels:\n      x: \"1\"\n    name: a\nkind: SecretList\n"},
		{name: "empty list", file: `{apiVersion: v1, kind: List, items: null}`},
		{name: "json", path: "a.json", file: `{"kind":"Secret","apiVersion":"v1","metadata":{"name":"a"},"x":"<&>","n":12345678901234567890}`,
			want: "{\n  \"apiVersion\": \"v1\",\n  \"kind\": \"Secret\",\n  \"metadata\": {\n    \"labels\": {\n      \"x\": \"1\"\n    },\n    \"name\": \"a\"\n  },\n  \"n\": 12345678901234567890,\n  \"x\": \"<&>\"\n}\n"},
		{name: "list in a list", file: `{apiVersion: v1, kind: List, items: [{apiVersion: v1, kind: List, items: []}]}`, problem: "document 1 item 1 is a list in a list"},
		{name: "items of another kind", file: `{apiVersion: v1, kind: Foo, metadata: {name: x}, items: []}`, problem: "does not end in List"},
		{name: "list with a name", file: `{apiVersion: x.io/v1, kind: AllowList, metadata: {name: x}, items: []}`, problem: "it could be a list or an object"},
		{name: "no final newline", file: a + "x: |\n  b", want: labeled + "x: |\n  b\n"},
		{name: "control character", file: a + "x: \"a\\x7f\"\n", problem: "cannot write to YAML"},
		{name: "duplicate", file: a + "---\n" + b + "---\n" + a, problem: "v1/Secret a: document 3 duplicates document 1"},
		{name: "generateName", file: "apiVersion: v1\nkind: Pod\nmetadata: {generateName: x}\n", problem: "v1/Pod has no metadata.name"},
		{name: "two slashes", file: "apiVersion: a/b/c\nkind: Pod\nmetadata: {name: x}\n", problem: "a slash too many"},
		{name: "slash in the kind", file: "apiVersion: v1\nkind: a/b\nmetadata: {name: x}\n", problem: "a slash too many"},
		{name: "slash in the name", file: "apiVersion: v1\nkind: Pod\nmetadata: {name: x/y}\n", problem: "have a slash"},
		{name: "slash in the namespace", file: "apiVersion: v1\nkind: Pod\nmetadata: {name: x, namespace: a/b}\n", problem: "have a slash"},
		{name: "not an object", file: a + "---\nsecretvalue: x\n", problem: "document 2 is not a Kubernetes object: set artifact: type: on the task deploy"},
		{name: "a script", path: "run.sh", file: "secretvalue\n", problem: "document 1 is not a Kubernetes object"},
		{name: "hidden document", file: "kind: a\r---\rkind: b\r", problem: "a second document"},
		{name: "text after a separator", file: b + "--- {secretvalue: x}\n", problem: "a separator of documents has text"},
		{name: "broken yaml", file: "a: b\n\tsecretvalue: : x\n", problem: "document 1: not valid YAML at its line"},
		{name: "broken json", path: "a.json", file: "{\n\"a\": secretvalue}", problem: "not valid JSON at line 2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.path == "" {
				tt.path = "a.yaml"
			}
			if tt.want == "" {
				tt.want = tt.file
			}
			got, problems := apply(t, `policy: object: ["v1/Secret"]: [_]: metadata: labels: x: "1"`, File{Task: "deploy", Path: tt.path, Data: []byte(tt.file)})
			assert.NotContains(t, problems, "secretvalue")
			if tt.problem != "" {
				assert.Contains(t, problems, tt.path+": ")
				assert.Contains(t, problems, tt.problem)
				return
			}
			assert.Empty(t, problems)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestSecretValues checks that no error has a value of a Secret.
func TestSecretValues(t *testing.T) {
	const value = "c2VjcmV0dmFsdWU="
	files := map[string]string{
		"object":     "apiVersion: v1\nkind: Secret\nmetadata: {name: a}\ndata: {key: " + value + "}\nstringData: {key: " + value + "}\n",
		"List":       "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: Secret, metadata: {name: a}, data: {key: " + value + "}, stringData: {key: " + value + "}}\n",
		"SecretList": "apiVersion: v1\nkind: SecretList\nitems:\n- {metadata: {name: a}, data: {key: " + value + "}, stringData: {key: " + value + "}}\n",
	}
	for _, tt := range []struct{ name, rule, want string }{
		{"whole object", `error("no Secret in Git")`, "v1/Secret a: no Secret in Git"},
		{"whole object by two rules", `{_#x: 1} & "Forbidden"`, "v1/Secret a: conflicts with the policy"},
		{"kind", `kind: error("no Secret in Git")`, "kind: no Secret in Git"},
		{"name in the text", `kind: error("no \(N) in \"Git\"")`, `kind: no a in "Git"`},
		{"string for data", `data?: [string]: "Forbidden"`, "data.key: conflicts with the policy"},
		{"string for stringData", `stringData?: [string]: "Forbidden"`, "stringData.key: conflicts with the policy"},
		{"struct for data", `data?: "Forbidden"`, "data: conflicts with the policy"},
		{"error for data", `data?: [string]: error("no data")`, "data.key: no data"},
		{"error in a disjunction", `data?: [string]: "x" | error("no data")`, "data.key: no data"},
		{"length", `data?: key: strings.MaxRunes(3)`, "data.key: conflicts with the policy"},
		{"regular expression", `data?: key: !~"^c2"`, "data.key: conflicts with the policy"},
		{"copied", `{data: key: string, metadata: name: data.key}`, "metadata.name: conflicts with the policy"},
		{"bad operand", `{data: key: string, x: 1 + data.key}`, "x: conflicts with the policy"},
		{"bad argument of error", `{data: key: string, x: error(data)}`, "x: "},
		{"closed", `close({apiVersion: _, kind: _, metadata: _})`, "data: conflicts with the policy"},
		{"missing", `x: string`, "x: is missing"},
	} {
		for name, file := range files {
			t.Run(tt.name+" in "+name, func(t *testing.T) {
				_, problems := apply(t, "import \"strings\"\n_s: strings.MaxRunes(3)\npolicy: object: [\"v1/Secret\"]: [N=_]: "+tt.rule, File{Path: "a.yaml", Data: []byte(file)})
				assert.Contains(t, problems, tt.want)
				assert.Contains(t, problems, "./policy.cue:5:")
				assert.NotContains(t, problems, value)
			})
		}
	}
}
