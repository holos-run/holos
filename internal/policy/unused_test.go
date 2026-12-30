package policy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// unusedFiles are the files of the component that TestUnused applies policies
// to.
var unusedFiles = []File{
	{Task: "deploy", Path: "app.yaml", Data: []byte(deployment)},
	{Task: "list", Path: "list.yaml", Data: []byte("apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: Secret, metadata: {name: a}}\n")},
	{Task: "books", Path: "projects/books.json", Type: "settings", Data: []byte(books)},
}

// TestUnused holds the table of resources.md V3, "A rule that selects nothing".
func TestUnused(t *testing.T) {
	for _, tt := range []struct {
		name, src       string
		warnings, kinds []string
	}{
		{name: "all used", src: `policy: {
	object: ["apps/v1/Deployment"]: ["kube-system/coredns"]: spec?: _
	object: ["v1/Secret"]: ["a"]: data?: _
	settings: ["projects/books.json"]: data: name: string
}`},
		{name: "type", src: `policy: setings: ["projects/books.json"]: data: {}`, warnings: []string{"no file has the type setings (./policy.cue:3:9)"}},
		{name: "type in brackets", src: `policy: ["setings"]: [_]: data: {}`, warnings: []string{"no file has the type setings (./policy.cue:3:10)"}},
		{name: "objects", src: `policy: objects: ["apps/v1/Deployment"]: [_]: {}`, warnings: []string{"no file has the type objects (./policy.cue:3:9)"}},
		{name: "one of two types", src: `policy: ["settings" | "tool"]: ["projects/books.json"]: data: name: string`, warnings: []string{"no file has the type tool (./policy.cue:3:10)"}},
		{name: "pattern for the type", src: `policy: [=~"^tool"]: [_]: data: {}`},
		{name: "path", src: `policy: settings: ["projects/book.json"]: data: {}`, warnings: []string{"no file of the type settings has the path projects/book.json (./policy.cue:3:20)"}},
		{name: "plain path", src: `policy: settings: "projects/book.json": data: {}`, warnings: []string{"no file of the type settings has the path projects/book.json (./policy.cue:3:19)"}},
		{name: "path below a pattern", src: `policy: [!="object"]: ["projects/books.json" | "b.json"]: data: _`, warnings: []string{`no file of the type [!="object"] has the path b.json (./policy.cue:3:24)`}},
		{name: "pattern for the path", src: `policy: settings: [=~"^project/"]: data: {}`},
		{name: "object", src: `policy: object: ["apps/v1/Deployment"]: ["kube-system/coredn"]: {}`, warnings: []string{"no object apps/v1/Deployment kube-system/coredn (./policy.cue:3:42)"}},
		{name: "plain object", src: `policy: object: "apps/v1/Deployment": "kube-system/coredn": {}`, warnings: []string{"no object apps/v1/Deployment kube-system/coredn (./policy.cue:3:39)"}},
		{name: "object of another kind", src: `policy: object: ["v1/Secret"]: ["kube-system/coredns"]: {}`, warnings: []string{"no object v1/Secret kube-system/coredns (./policy.cue:3:33)"}},
		{name: "object below a pattern", src: `policy: object: [=~"Deployment$"]: ["kube-system/coredns" | "x"]: {...}`, warnings: []string{`no object [=~"Deployment$"] x (./policy.cue:3:37)`}},
		{name: "object of one of two kinds", src: `policy: object: ["apps/v1/Deployment" | "apps/v1/Deploymnt"]: ["kube-system/coredns"]: {...}`, kinds: []string{"apps/v1/Deploymnt"}},
		{name: "object of an unused kind", src: `policy: object: ["apps/v1/Deploymnt"]: ["kube-system/coredns"]: {}`, warnings: []string{"no object apps/v1/Deploymnt kube-system/coredns (./policy.cue:3:41)"}},
		{name: "kinds", src: `policy: object: {
	["v1/ConfigMap"]: [_]: {}
	["apps/v1/Deploymnt"]: [=~"^kube-system/"]: {}
	["v1/Secret"]: [_]: {...}
	[=~"^batch/"]: [_]: {}
}`, kinds: []string{"v1/ConfigMap", "apps/v1/Deploymnt"}},
		{name: "rules that a definition closes", src: `#P: object: ["v1/ConfigMap"]: [_]: {}
#P: settings: ["b.json"]: data: {}
policy: #P`, warnings: []string{"no file of the type settings has the path b.json (./policy.cue:4:16)"}, kinds: []string{"v1/ConfigMap"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			warnings, kinds := unusedNames(t, tt.src)
			assert.Equal(t, tt.warnings, warnings)
			assert.Equal(t, tt.kinds, kinds)
		})
	}
}

// unusedNames returns what Unused does for components that all have unusedFiles,
// each with one policy of srcs.
func unusedNames(t *testing.T, srcs ...string) (warnings, kinds []string) {
	t.Helper()
	var policies []*Policy
	for _, src := range srcs {
		p := newPolicy(t, src)
		_, problems, err := p.Apply(unusedFiles)
		require.NoError(t, err)
		require.Empty(t, problems)
		policies = append(policies, p)
	}
	return Unused(policies)
}

// TestUnusedPlatform holds that a name counts once for the platform.
func TestUnusedPlatform(t *testing.T) {
	const src = `policy: object: ["v1/Secret"]: ["b"]: {...}`
	other := newPolicy(t, src)
	_, problems, err := other.Apply([]File{{Path: "b.yaml", Data: []byte("{apiVersion: v1, kind: Secret, metadata: {name: b}}")}})
	require.NoError(t, err)
	require.Empty(t, problems)
	unused := newPolicy(t, src)
	_, _, err = unused.Apply(unusedFiles)
	require.NoError(t, err)

	warnings, kinds := Unused([]*Policy{unused, other})
	assert.Empty(t, warnings)
	assert.Empty(t, kinds)

	warnings, _ = unusedNames(t, src, src)
	assert.Equal(t, []string{"no object v1/Secret b (./policy.cue:3:33)"}, warnings)
	warnings, _ = unusedNames(t, src, "\n"+src)
	assert.Equal(t, []string{"no object v1/Secret b (./policy.cue:3:33, ./policy.cue:4:33)"}, warnings)
}

func TestObjectFiles(t *testing.T) {
	const object = `{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "a"}}`
	files := []File{
		{Path: "a.yaml", Data: []byte(object)},
		{Path: "b.yaml", Type: "Object", Data: []byte("a: 1\n---\n" + object)},
		{Path: "c.json", Type: "Object", Data: []byte(`{"apiVersion": "v1", "kind": "List", "items": [` + object + `]}`)},
		{Path: "no-name.yaml", Type: "Object", Data: []byte("{apiVersion: v1, kind: Kustomization}")},
		{Path: "empty.json", Type: "Object", Data: []byte(`{"apiVersion": "v1", "kind": "List", "items": []}`)},
		{Path: "broken.json", Type: "Object", Data: []byte("{")},
		{Path: "script", Type: "Object", Data: []byte(object)},
	}
	for _, tt := range []struct {
		src  string
		want []string
	}{
		{`policy: object: [_]: [_]: {...}`, []string{"b.yaml", "c.json"}},
		{`policy: Object: ["a"]: {...}`, nil},
	} {
		p := newPolicy(t, tt.src)
		_, problems, err := p.Apply(files)
		require.NoError(t, err)
		require.Empty(t, problems)
		var got []string
		for _, f := range p.ObjectFiles() {
			got = append(got, f.Path)
		}
		assert.Equal(t, tt.want, got)
	}
}
