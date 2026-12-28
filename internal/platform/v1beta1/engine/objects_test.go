package engine

import (
	"io/fs"
	"path/filepath"
	"testing"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/component/v1alpha6"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/holos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// directoryUnit returns a unit of a v1beta1 component that writes the
// directory out, which holds one file, to dir.
func directoryUnit(t *testing.T, root, key, dir, data string) *unit {
	t.Helper()
	opts := holos.NewBuildOpts(root, filepath.Join("components", key), "deploy", t.TempDir())
	require.NoError(t, opts.Store.Set("out/x.yaml", []byte(data)))
	ts := &v1beta1.TaskSet{Opts: opts, TaskSet: core.TaskSet{Metadata: core.Metadata{Name: key}, Spec: core.TaskSetSpec{Tasks: map[string]core.Task{
		"deploy": {
			Kind:     "Artifact",
			Inputs:   []core.FileOrDirectoryPath{"out"},
			Artifact: core.Artifact{Path: core.FileOrDirectoryPath(dir)},
		},
	}}}}
	return &unit{key: key, opts: opts, taskSet: ts}
}

// TestUniqueObjects compares a directory artifact with the one that an opaque
// node saves.
func TestUniqueObjects(t *testing.T) {
	const pod = "apiVersion: v1\nkind: Pod\nmetadata: {name: x}\n"
	for _, tt := range []struct{ name, base, err string }{
		{"same cluster", "east", "Pod x: the components beta and legacy both have it"},
		{"two clusters", "west", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeTo := filepath.Join(root, "deploy")
			e := &engine{cfg: Config{Root: root, WriteTo: "deploy", UniqueObjects: true}}

			beta := directoryUnit(t, root, "beta", "east/components/beta", pod)
			sink := &task{id: "beta:deploy", unit: beta, task: beta.taskSet.Spec.Tasks["deploy"]}
			env := v1beta1.TaskEnv{ID: sink.id, OnWrite: beta.recordWrite}
			require.NoError(t, e.holdSink(sink, beta.taskSet.Runner("deploy", env))(t.Context()))

			file := tt.base + "/components/legacy/legacy.yaml"
			legacy := legacyUnit(t, e, root, "legacy", map[string]string{file: pod})
			bp := &v1alpha6.BuildPlan{}
			bp.Metadata.Name = "legacy"
			legacy.buildPlan = bp
			require.NoError(t, legacy.opts.Store.Save(writeTo, file))

			// Nothing is written before the objects were compared.
			assert.NoDirExists(t, writeTo)
			err := e.writeHeld(t.Context())
			if tt.err != "" {
				assert.ErrorContains(t, err, tt.err)
				assert.NoDirExists(t, writeTo)
				assert.Empty(t, beta.Written())
				assert.Empty(t, legacy.Written())
				return
			}
			require.NoError(t, err)
			var files []string
			require.NoError(t, filepath.WalkDir(writeTo, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					files = append(files, p)
				}
				return err
			}))
			assert.Equal(t, []string{
				filepath.Join(writeTo, "east/components/beta/x.yaml"),
				filepath.Join(writeTo, file),
			}, files)
			assert.Equal(t, []string{filepath.Join(writeTo, "east/components/beta")}, beta.Written())
			assert.Equal(t, []string{filepath.Join(writeTo, file)}, legacy.Written())
		})
	}
}
