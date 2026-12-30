package v1beta1

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/holos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

// TestMarshalReadsBack writes strings at several places of an object and reads
// the same back with the reader of kubectl and helm.
func TestMarshalReadsBack(t *testing.T) {
	values := []string{
		"",
		"\n",
		"\n\n",
		"\nfoo",
		"\n\nfoo",
		"\nfoo\nbar",
		"\nfoo\nbar\n",
		"\n  foo\nbar",
		"\n\tfoo",
		"\t",
		"\tx",
		"\tx\ny",
		"\t\n",
		" x",
		" x\ny",
		" \n",
		"\u0085x\ny",
		"\u2028x\ny",
		"\u2029x\ny",
		"x\n\ty\n",
		"x\r\ny",
		"a\n",
		"a\n\n",
		"a\nb",
		"# a\nb: c\n",
		"---\na: b\n",
		"yes",
		"on",
		"<<",
		"null",
		"1",
		"1e3",
		"2026-12-30",
	}
	places := map[string]func(s string) any{
		"field":                         func(s string) any { return s },
		"field of a field":              func(s string) any { return map[string]any{"k": s} },
		"item":                          func(s string) any { return []any{s, "z"} },
		"item of an item":               func(s string) any { return []any{[]any{s, "z"}} },
		"field of an item":              func(s string) any { return []any{map[string]any{"k": s, "z": "z"}} },
		"field of an item of an item":   func(s string) any { return []any{[]any{map[string]any{"k": s}}} },
		"field of a field of an item":   func(s string) any { return []any{map[string]any{"k": map[string]any{"k": s}}} },
		"item of a field of an item":    func(s string) any { return []any{map[string]any{"k": []any{s}}} },
		"two fields below a list field": func(s string) any { return map[string]any{"k": []any{map[string]any{"k": map[string]any{"k": s}}}} },
	}
	for place, wrap := range places {
		t.Run(place, func(t *testing.T) {
			for _, value := range values {
				want := map[string]any{"a": wrap(value), "z": "z"}

				data, err := marshalResources([]core.Resource{want, {"kind": "Next"}})
				require.NoError(t, err)
				docs := bytes.Split(data, []byte("\n---\n"))
				require.Len(t, docs, 2, "%q: %s", value, data)
				assertReadsBack(t, value, want, docs[0])

				data, err = marshalYAML(want)
				require.NoError(t, err)
				assertReadsBack(t, value, want, data)
			}
		})
	}
}

func assertReadsBack(t *testing.T, value string, want map[string]any, data []byte) {
	t.Helper()
	var have map[string]any
	if assert.NoError(t, yaml.Unmarshal(data, &have), "%q: %s", value, data) {
		assert.Equal(t, want, have, "%q: %s", value, data)
	}
}

// TestMarshalForm holds the form of a string, so that a rendered file changes
// only where the string was damaged.
func TestMarshalForm(t *testing.T) {
	data, err := marshalResources([]core.Resource{
		{
			"block":   "a\nb\n",
			"newline": "\na\nb",
			"space":   " a\nb",
			"tab":     "\ta\nb",
			"items": []any{
				"a\nb",
				"\na",
				map[string]any{"field": " a\nb", "nested": map[string]any{"newline": "\na"}},
			},
		},
		{"kind": "Next"},
	})
	require.NoError(t, err)
	want := `block: |
    a
    b
items:
    - |-
      a
      b
    - "\na"
    - field: " a\nb"
      nested:
        newline: |4-

            a
newline: |4-

    a
    b
space: |4-
     a
    b
tab: "\ta\nb"
---
kind: Next
`
	assert.Equal(t, want, string(data))
}

// TestMarshalEmpty holds what a task without resources writes, and a Helm task
// without values.
func TestMarshalEmpty(t *testing.T) {
	data, err := marshalResources(nil)
	require.NoError(t, err)
	assert.Empty(t, data)

	data, err = marshalYAML(nil)
	require.NoError(t, err)
	assert.Equal(t, "{}\n", string(data))
}

// TestTasksKeepStrings runs a Resources task and a Helm task, whose chart
// writes a value of each values file, and reads their output.
func TestTasksKeepStrings(t *testing.T) {
	want := []any{"\n\nfoo\nbar", "\tfoo\nbar", " foo\nbar"}
	chart := t.TempDir()
	for name, content := range map[string]string{
		"Chart.yaml":          "apiVersion: v2\nname: test\nversion: 0.1.0\n",
		"templates/test.yaml": "file: {{ toJson .Values.file }}\nvalues: {{ toJson .Values.values }}\n",
	} {
		path := filepath.Join(chart, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o777))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o666))
	}
	ts := &TaskSet{Opts: holos.NewBuildOpts(t.TempDir(), ".", "deploy", t.TempDir())}
	ts.Spec.Tasks = map[string]core.Task{
		"resources": {
			Kind:      "Resources",
			Output:    "resources.yaml",
			Resources: core.Resources{"Test": {"test": {"file": want, "values": want}}},
		},
		"helm": {
			Kind:   "Helm",
			Output: "helm.yaml",
			Helm: core.Helm{
				Chart:      core.Chart{Name: "test", Version: "0.1.0", Release: "test"},
				ValueFiles: []core.ValueFile{{Name: "file.yaml", Kind: "Values", Values: core.Values{"file": want}}},
				Values:     core.Values{"values": want},
			},
		},
	}
	for name, task := range ts.Spec.Tasks {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, ts.Runner(name, TaskEnv{ChartDir: chart})(t.Context()))
			data, ok := ts.Opts.Store.Get(string(task.Output))
			require.True(t, ok)
			var have map[string]any
			require.NoError(t, yaml.Unmarshal(data, &have), "%s", data)
			assert.Equal(t, map[string]any{"file": want, "values": want}, have)
		})
	}
}
