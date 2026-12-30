package v1beta1

import (
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/policy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fullTaskSet sets every field of a TaskSet but the policy.
const fullTaskSet = `
apiVersion: "v1beta1"
kind: "TaskSet"
metadata: {name: "app", labels: a: "1", annotations: b: "2"}
buildContext: {tempDir: "t", rootDir: "r", leafDir: "l", holosExecutable: "holos"}
spec: disabled: true
spec: tasks: deploy: {kind: "Artifact", inputs: ["in.yaml"], artifact: path: "out.yaml"}
`

const labelPolicy = `
spec: policy: object: ["v1/ConfigMap"]: [string]: {
	metadata: labels: team: "web"
	data?: replicas?: =~"^[0-9]+$"
}
`

func loadTaskSet(t *testing.T, src string) (*TaskSet, error) {
	t.Helper()
	v := cuecontext.New().CompileString(src, cue.Filename("app.cue"))
	b := &TaskSet{Opts: holos.NewBuildOpts(t.TempDir(), "app", "deploy", t.TempDir())}
	return b, b.Load(v)
}

// TestLoadWithPolicy checks that a policy, which need not be concrete, changes
// nothing about how the other fields load.
func TestLoadWithPolicy(t *testing.T) {
	without, err := loadTaskSet(t, fullTaskSet)
	require.NoError(t, err)
	assert.Nil(t, without.policy)
	with, err := loadTaskSet(t, fullTaskSet+labelPolicy)
	require.NoError(t, err)
	assert.NotNil(t, with.policy)
	assert.Equal(t, without.TaskSet, with.TaskSet)

	inDefault, err := loadTaskSet(t, `*{apiVersion: "v1beta1", kind: "TaskSet", metadata: name: "app", spec: *{tasks: {}, policy: object: ["v1/Secret"]: [_]: kind: error("no")} | {tasks: {}}} | {a: 1}`)
	require.NoError(t, err)
	assert.NotNil(t, inDefault.policy)
	assert.Equal(t, "app", inDefault.Metadata.Name)

	const small = `apiVersion: "v1beta1", kind: "TaskSet", metadata: name: "app", spec: tasks: {}` + "\n"
	for _, tc := range []struct{ name, src, err string }{
		{"hidden", "_x: string", ""},
		{"definition", "#X: {a: string}", ""},
		{"hidden in spec", "spec: _x: string", ""},
		{"incomplete metadata", "metadata: labels: a: string", "metadata.labels.a: incomplete value string"},
		{"incomplete task", `spec: tasks: a: {kind: "Artifact", output: string}`, "spec.tasks.a.output: incomplete value string"},
		{"error in a hidden field", `_x: 1 & 2`, "conflicting values"},
		{"unknown field", "other: 1", `unknown field "other" in TaskSet`},
		{"unknown field in spec", "spec: other: 1", `unknown field "other" in TaskSetSpec`},
		{"wrong type", "spec: disabled: 1", "spec.disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plain := loadTaskSet(t, small+tc.src)
			_, err := loadTaskSet(t, small+tc.src+labelPolicy)
			if tc.err == "" {
				require.NoError(t, plain)
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, plain, tc.err)
			require.ErrorContains(t, err, tc.err)
		})
	}
}

// TestApplyPolicy checks that the policy replaces the bytes of an artifact,
// which the artifact store shares, and does not modify them.
func TestApplyPolicy(t *testing.T) {
	b, err := loadTaskSet(t, fullTaskSet+labelPolicy)
	require.NoError(t, err)
	const plain = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n"
	const service = "apiVersion: v1\nkind: Service\nmetadata:\n  name: x\n"
	shared := []byte(plain)
	file := &HeldArtifact{Task: "file", Path: "file.yaml", Files: map[string][]byte{"": shared}}
	dir := &HeldArtifact{Task: "dir", Path: "dir", IsDir: true, Files: map[string][]byte{"sub/a.yaml": shared, "b.yaml": []byte(service)}}
	b.hold(file)
	b.hold(dir)

	problems, err := b.ApplyPolicy()
	require.NoError(t, err)
	assert.Empty(t, problems)
	assert.Equal(t, plain, string(shared))
	const want = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  labels:\n    team: web\n  name: x\n"
	assert.Equal(t, want, string(file.Files[""]))
	assert.Equal(t, want, string(dir.Files["sub/a.yaml"]))
	assert.Equal(t, service, string(dir.Files["b.yaml"]))

	b.hold(&HeldArtifact{Task: "bad", Path: "bad", IsDir: true, Files: map[string][]byte{"c.yaml": []byte(plain + "data: {replicas: many}\n")}})
	problems, err = b.ApplyPolicy()
	require.NoError(t, err)
	require.Len(t, problems, 1)
	assert.Equal(t, policy.Problem{
		Component: "app",
		File:      "bad/c.yaml",
		Object:    "v1/ConfigMap x",
		Field:     "data.replicas",
		Text:      `invalid value "many" (out of bound =~"^[0-9]+$")`,
		Positions: problems[0].Positions,
	}, problems[0])
}
