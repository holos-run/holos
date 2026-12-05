package v1beta1

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cuelang.org/go/cue/cuecontext"
	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/holos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckTypeMeta(t *testing.T) {
	beta := holos.TypeMeta{APIVersion: "v1beta1", Kind: "TaskSet"}
	alpha6 := holos.TypeMeta{APIVersion: "v1alpha6", Kind: "BuildPlan"}
	alpha5 := holos.TypeMeta{APIVersion: "v1alpha5", Kind: "BuildPlan"}
	// declared holds components/x/typemeta.yaml, missing does not.
	declared, missing := t.TempDir(), t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(declared, "components", "x"), 0o777))
	require.NoError(t, os.WriteFile(filepath.Join(declared, "components", "x", holos.TypeMetaFile), nil, 0o666))
	for _, tc := range []struct {
		name   string
		src    string
		tm     holos.TypeMeta
		reject bool
		want   string
	}{
		{name: "beta match", src: `apiVersion: "v1beta1", kind: "TaskSet"`, tm: beta},
		{name: "beta over alpha6", src: `apiVersion: "v1alpha6", kind: "BuildPlan"`, tm: beta, want: "declares apiVersion v1beta1 and kind TaskSet, but the component exports apiVersion v1alpha6 and kind BuildPlan"},
		{name: "beta kind only", src: `apiVersion: "v1beta1", kind: "BuildPlan"`, tm: beta, want: "typemeta.yaml declares kind TaskSet, but the component exports kind BuildPlan"},
		{name: "beta missing", src: `kind: "TaskSet"`, tm: beta, want: "declares apiVersion v1beta1, but the component exports no apiVersion"},
		{name: "reject alpha6 over beta", src: `apiVersion: "v1beta1", kind: "TaskSet"`, tm: alpha6, reject: true, want: "declares apiVersion v1alpha6 and kind BuildPlan, but the component exports apiVersion v1beta1 and kind TaskSet"},
		{name: "reject alpha5 over beta", src: `apiVersion: "v1beta1", kind: "TaskSet"`, tm: alpha5, reject: true, want: "is missing, so holos loads apiVersion v1alpha5 and kind BuildPlan"},
		{name: "reject alpha5 over alpha6", src: `apiVersion: "v1alpha6", kind: "BuildPlan"`, tm: alpha5, reject: true},
		{name: "reject alpha6 over beta buildplan", src: `apiVersion: "v1beta1", kind: "BuildPlan"`, tm: alpha6, reject: true},
		{name: "reject alpha6 missing", src: `spec: {}`, tm: alpha6, reject: true},
		{name: "reject beta", src: `apiVersion: "v1alpha6"`, tm: beta, reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := cuecontext.New().CompileString(tc.src)
			require.NoError(t, v.Err())
			check := CheckTypeMeta
			if tc.reject {
				check = RejectTaskSet
			}
			root := declared
			if tc.tm.APIVersion == "v1alpha5" {
				root = missing
			}
			err := check(v, tc.tm, root, "components/x")
			if tc.want == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestCheckFields(t *testing.T) {
	typ := reflect.TypeOf(core.TaskSet{})
	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{name: "known", src: `spec: tasks: a: {kind: "Resources", resources: ConfigMap: x: {any: thing: 1}}`},
		{name: "artifacts", src: `spec: artifacts: []`, want: `spec.artifacts: unknown field "artifacts" in TaskSetSpec`},
		{name: "task field", src: `spec: tasks: a: {kind: "Command", generators: []}`, want: `spec.tasks.a.generators: unknown field "generators" in Task`},
		{name: "list elem", src: `spec: tasks: a: helm: valueFiles: [{name: "x", kind: "Values", bogus: 1}]`, want: `unknown field "bogus" in ValueFile`},
		{name: "case", src: `Spec: {}`, want: `unknown field "Spec" in TaskSet (did you mean "spec"?)`},
		{name: "hidden", src: `_x: 1, #y: 2`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := cuecontext.New().CompileString(tc.src)
			require.NoError(t, v.Err())
			err := checkFields(v, typ, "")
			if tc.want == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// BenchmarkCheckFields measures the strict field check on a TaskSet of 2000
// tasks with resources, the cost Load adds before Decode.
func BenchmarkCheckFields(b *testing.B) {
	var src strings.Builder
	src.WriteString("spec: tasks: {\n")
	for i := range 2000 {
		fmt.Fprintf(&src, "t%d: {kind: \"Resources\", output: \"t%d.yaml\", resources: ConfigMap: c%d: {apiVersion: \"v1\", kind: \"ConfigMap\", metadata: name: \"c%d\", data: {a: \"b\", c: \"d\"}}}\n", i, i, i, i)
	}
	src.WriteString("}\n")
	v := cuecontext.New().CompileString(src.String())
	require.NoError(b, v.Err())
	typ := reflect.TypeOf(core.TaskSet{})
	var ts core.TaskSet
	b.Run("checkFields", func(b *testing.B) {
		for b.Loop() {
			require.NoError(b, checkFields(v, typ, ""))
		}
	})
	b.Run("Decode", func(b *testing.B) {
		for b.Loop() {
			require.NoError(b, v.Decode(&ts))
		}
	})
}

func TestJSONFields(t *testing.T) {
	type inner struct {
		A string `json:"a"`
		B string `json:"b"`
	}
	type outer struct {
		inner
		B     int    `json:"b"`
		Dash  string `json:"-,"` //nolint:staticcheck // json:"-," names the field "-", the case under test.
		Skip  string `json:"-"`
		Plain string
		priv  string
	}
	_ = outer{}.priv
	got := jsonFields(reflect.TypeOf(outer{}))
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	assert.ElementsMatch(t, []string{"a", "b", "-", "Plain"}, keys)
	assert.Equal(t, reflect.TypeOf(0), got["b"])
}
