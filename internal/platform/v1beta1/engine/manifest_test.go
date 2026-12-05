package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	core "github.com/holos-run/holos/api/core/v1beta1"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/manifest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func entry(p, component string) core.ManifestEntry {
	return core.ManifestEntry{Path: p, Digest: core.Digest{SHA256: manifest.FileDigest([]byte(p))}, Component: component}
}

func paths(entries []core.ManifestEntry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Path)
	}
	return out
}

// TestCarryOver checks the split of the previous entries of manifest.md F7
// rule 2.
func TestCarryOver(t *testing.T) {
	previous := &manifest.Previous{Manifest: &core.Manifest{Entries: []core.ManifestEntry{
		entry("a/rewritten.yaml", "other"),
		entry("a/stale.yaml", "a"),
		entry("b/kept.yaml", "b"),
		entry("b/dir/replaced.yaml", "b"),
		entry("b/file", "b"),
		entry("gone/x.yaml", "removed"),
		entry("c/x/y.yaml", "b"),
		entry("d", "b"),
	}}}
	written := []core.ManifestEntry{
		entry("a/rewritten.yaml", "a"),
		entry("b/dir/new.yaml", "a"),
		entry("b/file/under.yaml", "a"),
		entry("c/x", "a"),
	}
	// b/dir is a directory artifact; d is one whose empty input removed it.
	dirs := []string{"b/dir", "d"}

	// A selector chose component a: b and removed carry over.
	e := &engine{cfg: Config{Subset: true}, previous: previous}
	carried, stale := e.carryOver([]string{"a"}, written, dirs)
	assert.Equal(t, []string{"b/kept.yaml", "gone/x.yaml"}, paths(carried))
	assert.Equal(t, []string{"a/stale.yaml"}, paths(stale))

	// No selector: every component is selected, a removed one included.
	e = &engine{previous: previous}
	carried, stale = e.carryOver([]string{"a", "b"}, written, dirs)
	assert.Empty(t, carried)
	assert.Equal(t, []string{"a/stale.yaml", "b/kept.yaml", "gone/x.yaml"}, paths(stale))

	// A first render has nothing to carry.
	e = &engine{}
	carried, stale = e.carryOver([]string{"a"}, written, dirs)
	assert.Empty(t, carried)
	assert.Empty(t, stale)
}

// TestProducer checks the task named by the entry of a file a sink wrote:
// the producer of the output equal to or above its store path.
func TestProducer(t *testing.T) {
	u := &unit{outputs: map[string]string{"out.yaml": "helm", "bundle/a.yaml": "a", "dir": "kustomize"}}
	assert.Equal(t, "helm", u.producer("out.yaml"))
	assert.Equal(t, "a", u.producer("bundle/a.yaml"))
	assert.Equal(t, "kustomize", u.producer("dir/x/y.yaml"))
	assert.Equal(t, "", u.producer("bundle/b.yaml"))
	assert.Equal(t, "", u.producer("loaded.yaml"))
}

// TestEntriesRejectBadPath checks that a file the manifest cannot list
// fails the render (manifest.md F3).
func TestEntriesRejectBadPath(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "art")
	require.NoError(t, os.MkdirAll(dest, 0o777))
	require.NoError(t, os.WriteFile(filepath.Join(dest, "back\\slash.yaml"), nil, 0o666))
	u := &unit{key: "c", artifacts: map[string]sinkInfo{dest: {id: "c:deploy", input: "art"}}, outputs: map[string]string{}}
	u.taskSet = &v1beta1.TaskSet{}
	u.recordWrite(dest)
	e := &engine{}
	_, _, err := e.entries(dir, []*unit{u})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "task c:deploy")
	assert.Contains(t, err.Error(), "backslash")
}

// TestPruneKeepsStale checks the prune seam while pruning is not
// implemented: a stale file that is still a regular file stays listed,
// re-hashed from disk; one that is gone or not a regular file is dropped.
func TestPruneKeepsStale(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "kept.yaml"), []byte("now\n"), 0o666))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "dir"), 0o777))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file"), nil, 0o666))
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.yaml"), nil, 0o666))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "link")))
	stale := []core.ManifestEntry{
		entry("kept.yaml", "a"),
		entry("gone.yaml", "a"),
		entry("dir", "a"),
		entry("file/under.yaml", "a"),
		entry("missing/under.yaml", "a"),
		entry("link/secret.yaml", "a"),
	}
	stale[0].Task = "a:deploy"
	kept, err := (&engine{}).prune(context.Background(), dir, stale)
	require.NoError(t, err)
	require.Len(t, kept, 1)
	assert.Equal(t, "kept.yaml", kept[0].Path)
	assert.Equal(t, "a:deploy", kept[0].Task)
	assert.Equal(t, manifest.FileDigest([]byte("now\n")), kept[0].Digest.SHA256)
}
