package v1beta1

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/holos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

func TestWriteFileAtomic(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "a", "b.yaml")
	require.NoError(t, writeFileAtomic(dest, []byte("one\n")))
	require.NoError(t, writeFileAtomic(dest, []byte("two\n")))
	assert.Equal(t, "two\n", readFile(t, dest))
	assert.NoFileExists(t, dest+NewSuffix)
}

func TestWriteFileAtomicReplacesDirectory(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "out")
	require.NoError(t, os.MkdirAll(filepath.Join(dest, "old"), 0o777))
	require.NoError(t, writeFileAtomic(dest, []byte("file\n")))
	assert.Equal(t, "file\n", readFile(t, dest))
}

func TestWriteDirAtomic(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "out")
	require.NoError(t, writeDirAtomic(dest, map[string][]byte{"stale.yaml": []byte("stale\n")}))
	require.NoError(t, writeDirAtomic(dest, map[string][]byte{"a.yaml": []byte("a\n"), "sub/b.yaml": []byte("b\n")}))
	assert.Equal(t, "a\n", readFile(t, filepath.Join(dest, "a.yaml")))
	assert.Equal(t, "b\n", readFile(t, filepath.Join(dest, "sub", "b.yaml")))
	assert.NoFileExists(t, filepath.Join(dest, "stale.yaml"))
	assert.NoDirExists(t, dest+NewSuffix)
	assert.NoDirExists(t, dest+OldSuffix)
}

func TestRecoverArtifact(t *testing.T) {
	t.Run("RestoresOldWhenDestMissing", func(t *testing.T) {
		dest := filepath.Join(t.TempDir(), "out")
		require.NoError(t, os.MkdirAll(dest+OldSuffix, 0o777))
		require.NoError(t, os.WriteFile(filepath.Join(dest+OldSuffix, "a.yaml"), []byte("old\n"), 0o666))
		require.NoError(t, os.MkdirAll(dest+NewSuffix, 0o777))
		require.NoError(t, RecoverArtifact(dest))
		assert.Equal(t, "old\n", readFile(t, filepath.Join(dest, "a.yaml")))
		assert.NoDirExists(t, dest+OldSuffix)
		assert.NoDirExists(t, dest+NewSuffix)
	})
	t.Run("DeletesOldWhenDestExists", func(t *testing.T) {
		dest := filepath.Join(t.TempDir(), "out")
		require.NoError(t, os.MkdirAll(dest, 0o777))
		require.NoError(t, os.MkdirAll(dest+OldSuffix, 0o777))
		require.NoError(t, RecoverArtifact(dest))
		assert.DirExists(t, dest)
		assert.NoDirExists(t, dest+OldSuffix)
	})
	t.Run("NothingToRecover", func(t *testing.T) {
		dest := filepath.Join(t.TempDir(), "out")
		require.NoError(t, RecoverArtifact(dest))
		assert.NoFileExists(t, dest)
	})
}

func TestOnceWithLockWaiterSeesFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chart")
	// Another holder has the lock and releases it without creating path.
	lockDir := path + ".lock"
	require.NoError(t, os.Mkdir(lockDir, 0o777))
	// Release only after the waiter has found the lock held: removed any
	// sooner, the waiter takes the lock itself and calls fn.
	time.AfterFunc(300*time.Millisecond, func() { _ = os.Remove(lockDir) })
	err := onceWithLock(newTestLogger(), t.Context(), path, func() error {
		t.Fatal("a waiter must not call fn")
		return nil
	})
	assert.ErrorContains(t, err, "without creating it")
}

func newTestLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

// TestResourcesOrder checks that a Resources task writes its resources sorted
// by kind, then by label, so its output bytes are the same on each run.
func TestResourcesOrder(t *testing.T) {
	cm := func(name string) core.Resource {
		return core.Resource{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": name}}
	}
	resources := core.Resources{
		"Service":   {"z": {"kind": "Service"}, "a": {"kind": "Service", "metadata": map[string]any{"name": "a"}}},
		"ConfigMap": {"c": cm("c"), "b": cm("b"), "a": cm("a"), "d": cm("d")},
		"Namespace": {"x": {"kind": "Namespace"}},
	}
	var first []byte
	for range 20 {
		opts := holos.NewBuildOpts(t.TempDir(), ".", "deploy", t.TempDir())
		ts := &TaskSet{Opts: opts}
		ts.Spec.Tasks = map[string]core.Task{"r": {Kind: "Resources", Output: "out.yaml", Resources: resources}}
		require.NoError(t, ts.Runner("r", TaskEnv{})(t.Context()))
		data, ok := opts.Store.Get("out.yaml")
		require.True(t, ok)
		if first == nil {
			first = data
			continue
		}
		require.Equal(t, string(first), string(data))
	}
	want := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n    name: a\n"
	require.True(t, strings.HasPrefix(string(first), want), string(first))
	require.Less(t, strings.Index(string(first), "name: d"), strings.Index(string(first), "kind: Namespace"))
	require.Less(t, strings.Index(string(first), "kind: Namespace"), strings.Index(string(first), "kind: Service"))
}
