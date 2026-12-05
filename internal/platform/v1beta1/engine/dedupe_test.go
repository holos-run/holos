package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/identity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// exported decodes the JSON of one task as cue exports it.
func exported(t *testing.T, text string) map[string]any {
	t.Helper()
	var v map[string]any
	require.NoError(t, identity.Decode([]byte(text), &v))
	return v
}

// dedupeTask returns a task of a new unit with its own store.
func dedupeTask(t *testing.T, key string, ct core.Task, text string) *task {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join("components", key)
	require.NoError(t, os.MkdirAll(filepath.Join(root, path), 0o777))
	u := &unit{key: key, path: path, opts: holos.NewBuildOpts(root, path, "deploy", t.TempDir())}
	return &task{id: key + ":task", name: "task", unit: u, task: ct, exported: exported(t, text)}
}

func writeChart(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "templates"), 0o777))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Chart.yaml"), []byte("apiVersion: v2\nname: valkey\nversion: 1.4.0\n"), 0o666))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "templates", "configmap.yaml"), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}\ndata:\n  maxmemory: {{ .Values.maxmemory | quote }}\n"), 0o666))
}

// TestHelmIdentity reproduces the worked example of identity.md: the
// identity leaves out chart.version, chart.repository and its auth.
func TestHelmIdentity(t *testing.T) {
	chartDir := filepath.Join(t.TempDir(), "valkey")
	writeChart(t, chartDir)
	helm := core.Task{Kind: "Helm", Output: "helm.gen.yaml"}

	plain := dedupeTask(t, "valkey-cache", helm, `{"kind": "Helm", "output": "helm.gen.yaml", "helm": {"chart": {"name": "valkey", "version": "1.4.0", "release": "valkey"}, "namespace": "valkey", "values": {"maxmemory": "256mb"}}}`)
	plain.chartDir = chartDir
	got, err := plain.identity()
	require.NoError(t, err)
	assert.Equal(t, "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78", got)

	auth := dedupeTask(t, "valkey-sessions", helm, `{"kind": "Helm", "output": "other.yaml", "helm": {"chart": {"name": "valkey", "version": "1.4.1", "release": "valkey", "repository": {"url": "https://charts.example.com", "auth": {"password": {"value": "secret"}}}}, "namespace": "valkey", "values": {"maxmemory": "256mb"}}}`)
	auth.chartDir = chartDir
	got, err = auth.identity()
	require.NoError(t, err)
	assert.Equal(t, "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78", got, "version, repository and auth are not part of the identity")
	// The exported task itself is not changed.
	assert.Contains(t, auth.exported["helm"].(map[string]any)["chart"], "repository")

	number := dedupeTask(t, "big", helm, `{"helm": {"chart": {"name": "valkey", "release": "valkey"}, "values": {"replicas": 1.0}}}`)
	number.chartDir = chartDir
	_, err = number.identity()
	_, alone := errAlone(err)
	assert.True(t, alone, "a number not in its JCS form runs alone: %v", err)

	dup := dedupeTask(t, "rand", core.Task{Kind: "Helm", AllowDuplicates: true}, `{}`)
	_, err = dup.identity()
	_, alone = errAlone(err)
	assert.True(t, alone)

	cmd := dedupeTask(t, "cmd", core.Task{Kind: "Command"}, `{"command": {"args": ["echo"]}}`)
	_, err = cmd.identity()
	_, alone = errAlone(err)
	assert.True(t, alone)
}

func TestKustomizeHermetic(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kz    string
		files string
		alone bool
	}{
		{name: "inputs", kz: `{"resources": ["a.yaml", "dir/b.yaml"], "namespace": "x"}`},
		{name: "files", kz: `{"resources": ["a.yaml"], "patches": [{"path": "p.yaml"}, {"patch": "- op: add\n"}], "configMapGenerator": [{"name": "c", "files": ["k=p.yaml"]}]}`, files: `{"p.yaml": "x"}`},
		{name: "remote", kz: `{"resources": ["https://example.com/x.yaml"]}`, alone: true},
		{name: "git", kz: `{"resources": ["github.com/org/repo//dir?ref=v1"]}`, alone: true},
		{name: "parent", kz: `{"resources": ["../a.yaml"]}`, alone: true},
		{name: "absolute", kz: `{"resources": ["/a.yaml"]}`, alone: true},
		{name: "helmCharts", kz: `{"helmCharts": []}`, alone: true},
		{name: "generators", kz: `{"generators": []}`, alone: true},
		{name: "undeclared", kz: `{"resources": ["c.yaml"]}`, alone: true},
		{name: "env", kz: `{"secretGenerator": [{"name": "s", "envs": ["../.env"]}]}`, alone: true},
		{name: "replacements", kz: `{"replacements": [{"path": "../r.yaml"}]}`, alone: true},
		{name: "nested", kz: `{"resources": ["a.yaml"]}`, files: `{"sub/kustomization.yaml": "x"}`, alone: true},
		{name: "nested-case", kz: `{"resources": ["a.yaml"]}`, files: `{"sub/KUSTOMIZATION.YAML": "x"}`, alone: true},
		{name: "unclean-file", kz: `{"resources": ["a.yaml"]}`, files: `{"./p.yaml": "x"}`, alone: true},
		{name: "unclean-file-dots", kz: `{"resources": ["a.yaml"]}`, files: `{"sub/../kustomization.yaml": "x"}`, alone: true},
		{name: "directory", kz: `{"resources": ["dir"]}`, alone: true},
		{name: "git-shaped-input", kz: `{"resources": ["github.com/org/repo"]}`, alone: true},
		{name: "git-shaped-file", kz: `{"resources": ["github.com/org/repo/b.yaml"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := tc.files
			if files == "" {
				files = "{}"
			}
			inputs := []core.FileOrDirectoryPath{"a.yaml", "dir", "github.com/org/repo"}
			k := dedupeTask(t, "k", core.Task{Kind: "Kustomize", Inputs: inputs}, `{"kustomize": {"kustomization": `+tc.kz+`, "files": `+files+`}}`)
			store := k.unit.opts.Store
			require.NoError(t, store.Set("a.yaml", []byte("a")))
			require.NoError(t, store.Set("dir/b.yaml", []byte("b")))
			// A store directory input named like a git remote.
			require.NoError(t, store.Set("github.com/org/repo/b.yaml", []byte("b")))
			id, err := k.identity()
			if tc.alone {
				_, alone := errAlone(err)
				assert.True(t, alone, "want alone, got %v", err)
				return
			}
			require.NoError(t, err)
			assert.Len(t, id, 64)
		})
	}
}

// TestDedupeCopiesOutput checks that tasks with one identity run once, and
// each gets its own copy of the output in its own store key.
func TestDedupeCopiesOutput(t *testing.T) {
	text := `{"resources": {"ConfigMap": {"a": {"kind": "ConfigMap"}}}}`
	a := dedupeTask(t, "a", core.Task{Kind: "Resources", Output: "out.yaml"}, text)
	b := dedupeTask(t, "b", core.Task{Kind: "Resources", Output: "other.yaml"}, text)
	e := &engine{memo: newMemo()}
	var runs atomic.Int64
	run := func(tk *task) dag.RunFunc {
		return func(context.Context) error {
			runs.Add(1)
			return tk.unit.opts.Store.Set(string(tk.task.Output), []byte("shared"))
		}
	}
	g := dag.New()
	require.NoError(t, g.Add(a.id, e.dedupe(a, run(a))))
	require.NoError(t, g.Add(b.id, e.dedupe(b, run(b))))
	require.NoError(t, g.Run(t.Context(), dag.Options{Concurrency: 2, Dispatch: e.dispatch}))
	assert.Equal(t, int64(1), runs.Load())
	assert.Equal(t, int64(2), e.memo.dispatched.Load())
	assert.Equal(t, int64(1), e.memo.reused.Load())

	da, ok := a.unit.opts.Store.Get("out.yaml")
	require.True(t, ok)
	db, ok := b.unit.opts.Store.Get("other.yaml")
	require.True(t, ok)
	assert.Equal(t, "shared", string(da))
	assert.Equal(t, "shared", string(db))
	// Neither store aliases the other's bytes.
	db[0] = 'X'
	assert.Equal(t, "shared", string(da))

	// A task dispatched after the run finished takes the result at once.
	c := dedupeTask(t, "c", core.Task{Kind: "Resources", Output: "late.yaml"}, text)
	require.NoError(t, e.dedupe(c, run(c))(t.Context()))
	assert.Equal(t, int64(1), runs.Load())
	dc, ok := c.unit.opts.Store.Get("late.yaml")
	require.True(t, ok)
	assert.Equal(t, "shared", string(dc))
}

// TestDedupeFailure checks that a failed run fails the task that waits on
// it, and the render names the task that ran (rendering.md R8).
func TestDedupeFailure(t *testing.T) {
	text := `{"resources": {}}`
	a := dedupeTask(t, "a", core.Task{Kind: "Resources", Output: "out.yaml"}, text)
	b := dedupeTask(t, "b", core.Task{Kind: "Resources", Output: "out.yaml"}, text)
	e := &engine{memo: newMemo()}
	started := make(chan struct{})
	release := make(chan struct{})
	boom := errors.New("boom")
	var runs atomic.Int64
	var ran atomic.Value
	run := func(id string) dag.RunFunc {
		return func(context.Context) error {
			if runs.Add(1) == 1 {
				ran.Store(id)
				close(started)
			}
			<-release
			return boom
		}
	}
	g := dag.New()
	require.NoError(t, g.Add(a.id, e.dedupe(a, run(a.id))))
	require.NoError(t, g.Add(b.id, e.dedupe(b, run(b.id))))
	go func() {
		<-started
		// Let the other task reach the memo and wait.
		time.Sleep(50 * time.Millisecond)
		close(release)
	}()
	err := g.Run(t.Context(), dag.Options{Concurrency: 2, Dispatch: e.dispatch})
	require.Error(t, err)
	var taskErr *dag.TaskError
	require.ErrorAs(t, err, &taskErr)
	// Either task may reach the memo first; the error names the one that ran.
	assert.Equal(t, ran.Load(), taskErr.ID)
	assert.ErrorIs(t, err, boom)
	assert.Equal(t, int64(1), runs.Load())
}

// TestDedupeWaiterCancel checks that a waiting task selects on the render's
// context.
func TestDedupeWaiterCancel(t *testing.T) {
	text := `{"resources": {}}`
	a := dedupeTask(t, "a", core.Task{Kind: "Resources", Output: "out.yaml"}, text)
	b := dedupeTask(t, "b", core.Task{Kind: "Resources", Output: "out.yaml"}, text)
	e := &engine{memo: newMemo()}
	started := make(chan struct{})
	block := make(chan struct{})
	defer close(block)
	go func() {
		_ = e.dedupe(a, func(context.Context) error {
			close(started)
			<-block
			return nil
		})(context.Background())
	}()
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := e.dedupe(b, func(context.Context) error { t.Fatal("must not run"); return nil })(ctx)
	assert.ErrorIs(t, err, context.Canceled)
}
