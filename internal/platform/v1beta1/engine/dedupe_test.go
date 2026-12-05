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
	helm := core.Task{Kind: "Helm", Output: "helm.gen.yaml", Dedupe: true}

	plain := dedupeTask(t, "valkey-cache", helm, `{"kind": "Helm", "output": "helm.gen.yaml", "helm": {"chart": {"name": "valkey", "version": "1.4.0", "release": "valkey"}, "namespace": "valkey", "values": {"maxmemory": "256mb"}}}`)
	plain.chartDir = chartDir
	got, key, err := plain.identity()
	require.NoError(t, err)
	assert.Equal(t, "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78", got)
	assert.Equal(t, got, key, "a computed identity is its own key")

	auth := dedupeTask(t, "valkey-sessions", helm, `{"kind": "Helm", "output": "other.yaml", "helm": {"chart": {"name": "valkey", "version": "1.4.1", "release": "valkey", "repository": {"url": "https://charts.example.com", "auth": {"password": {"value": "secret"}}}}, "namespace": "valkey", "values": {"maxmemory": "256mb"}}}`)
	auth.chartDir = chartDir
	got, _, err = auth.identity()
	require.NoError(t, err)
	assert.Equal(t, "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78", got, "version, repository and auth are not part of the identity")
	// The exported task itself is not changed.
	assert.Contains(t, auth.exported["helm"].(map[string]any)["chart"], "repository")

	number := dedupeTask(t, "big", helm, `{"helm": {"chart": {"name": "valkey", "release": "valkey"}, "values": {"replicas": 1.0}}}`)
	number.chartDir = chartDir
	_, _, err = number.identity()
	_, alone := errAlone(err)
	assert.True(t, alone, "a number not in its JCS form runs alone: %v", err)

	// The pull settings configure the pull task, not the render.
	pull := dedupeTask(t, "pull", helm, `{"kind": "Helm", "output": "helm.gen.yaml", "helm": {"chart": {"name": "valkey", "version": "1.4.0", "release": "valkey"}, "namespace": "valkey", "values": {"maxmemory": "256mb"}, "pull": {"dedupe": true, "identity": "valkey"}}}`)
	pull.chartDir = chartDir
	got, _, err = pull.identity()
	require.NoError(t, err)
	assert.Equal(t, "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78", got, "pull is not part of the identity")

	// Dedupe false is the default: the task runs alone.
	alone1 := dedupeTask(t, "rand", core.Task{Kind: "Helm"}, `{}`)
	_, _, err = alone1.identity()
	reason, alone := errAlone(err)
	require.True(t, alone)
	assert.Equal(t, "dedupe is false", reason.Reason)

	// An identity without dedupe has no effect.
	named := dedupeTask(t, "named", core.Task{Kind: "Helm", Identity: "valkey"}, `{}`)
	_, _, err = named.identity()
	reason, alone = errAlone(err)
	require.True(t, alone)
	assert.Equal(t, "dedupe is false", reason.Reason)

	// A command that dedupes without an identity is not hermetic, and fails.
	cmd := dedupeTask(t, "cmd", core.Task{Kind: "Command", Dedupe: true}, `{"command": {"args": ["echo"]}}`)
	_, _, err = cmd.identity()
	var notHermetic *notHermeticError
	require.ErrorAs(t, err, &notHermetic)
	assert.ErrorContains(t, err, "dedupe is true, but kind Command is not hermetic")

	// An Artifact sink always runs alone.
	sink := dedupeTask(t, "sink", core.Task{Kind: "Artifact", Dedupe: true, Identity: "x"}, `{}`)
	_, _, err = sink.identity()
	_, alone = errAlone(err)
	assert.True(t, alone)
}

// TestUserIdentity checks that a user identity is the dedupe key in place
// of the computed identity, namespaced by kind (identity.md I9).
func TestUserIdentity(t *testing.T) {
	helm := dedupeTask(t, "a", core.Task{Kind: "Helm", Dedupe: true, Identity: "valkey-256mb"}, `{}`)
	ident, key, err := helm.identity()
	require.NoError(t, err)
	assert.Equal(t, "valkey-256mb", ident, "the manifest records the user identity")

	cmd := dedupeTask(t, "b", core.Task{Kind: "Command", Dedupe: true, Identity: "valkey-256mb"}, `{}`)
	cmdIdent, cmdKey, err := cmd.identity()
	require.NoError(t, err)
	assert.Equal(t, ident, cmdIdent)
	assert.NotEqual(t, key, cmdKey, "tasks of two kinds never share")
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
			k := dedupeTask(t, "k", core.Task{Kind: "Kustomize", Inputs: inputs, Dedupe: true}, `{"kustomize": {"kustomization": `+tc.kz+`, "files": `+files+`}}`)
			store := k.unit.opts.Store
			require.NoError(t, store.Set("a.yaml", []byte("a")))
			require.NoError(t, store.Set("dir/b.yaml", []byte("b")))
			// A store directory input named like a git remote.
			require.NoError(t, store.Set("github.com/org/repo/b.yaml", []byte("b")))
			id, _, err := k.identity()
			if tc.alone {
				// A Kustomization holos cannot prove hermetic fails when it
				// sets dedupe without an identity.
				var notHermetic *notHermeticError
				assert.ErrorAs(t, err, &notHermetic, "want not hermetic, got %v", err)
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
	a := dedupeTask(t, "a", core.Task{Kind: "Resources", Output: "out.yaml", Dedupe: true}, text)
	b := dedupeTask(t, "b", core.Task{Kind: "Resources", Output: "other.yaml", Dedupe: true}, text)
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
	c := dedupeTask(t, "c", core.Task{Kind: "Resources", Output: "late.yaml", Dedupe: true}, text)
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
	a := dedupeTask(t, "a", core.Task{Kind: "Resources", Output: "out.yaml", Dedupe: true}, text)
	b := dedupeTask(t, "b", core.Task{Kind: "Resources", Output: "out.yaml", Dedupe: true}, text)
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
	a := dedupeTask(t, "a", core.Task{Kind: "Resources", Output: "out.yaml", Dedupe: true}, text)
	b := dedupeTask(t, "b", core.Task{Kind: "Resources", Output: "out.yaml", Dedupe: true}, text)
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

// TestDedupeUserIdentity checks that two tasks with different options share
// one run under one user identity, and that a task that is not hermetic and
// sets dedupe without an identity fails without running.
func TestDedupeUserIdentity(t *testing.T) {
	a := dedupeTask(t, "a", core.Task{Kind: "Resources", Output: "out.yaml", Dedupe: true, Identity: "same"}, `{"resources": {"ConfigMap": {"a": {}}}}`)
	b := dedupeTask(t, "b", core.Task{Kind: "Resources", Output: "out.yaml", Dedupe: true, Identity: "same"}, `{"resources": {"ConfigMap": {"b": {}}}}`)
	e := &engine{memo: newMemo()}
	var runs atomic.Int64
	run := func(tk *task) dag.RunFunc {
		return func(context.Context) error {
			runs.Add(1)
			return tk.unit.opts.Store.Set(string(tk.task.Output), []byte(tk.id))
		}
	}
	require.NoError(t, e.dedupe(a, run(a))(t.Context()))
	require.NoError(t, e.dedupe(b, run(b))(t.Context()))
	assert.Equal(t, int64(1), runs.Load())
	data, ok := b.unit.opts.Store.Get("out.yaml")
	require.True(t, ok)
	assert.Equal(t, a.id, string(data))
	assert.Equal(t, "same", e.identity(b.id))

	k := dedupeTask(t, "k", core.Task{Kind: "Kustomize", Inputs: []core.FileOrDirectoryPath{"a.yaml"}, Output: "k.yaml", Dedupe: true}, `{"kustomize": {"kustomization": {"resources": ["https://example.com/x.yaml"]}}}`)
	err := e.dedupe(k, func(context.Context) error { t.Fatal("must not run"); return nil })(t.Context())
	assert.ErrorContains(t, err, "dedupe is true, but kind Kustomize is not hermetic")
}
