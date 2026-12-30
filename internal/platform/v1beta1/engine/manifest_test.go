package engine

import (
	"bytes"
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	core "github.com/holos-run/holos/api/core/v1beta1"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/logger"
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
	u := directoryUnit(t, t.TempDir(), "c", "art", "")
	require.NoError(t, u.opts.Store.Set("out/back\\slash.yaml", nil))
	require.NoError(t, u.taskSet.Runner("deploy", v1beta1.TaskEnv{})(t.Context()))
	e := &engine{}
	_, _, err := e.entries([]*unit{u})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "task c:deploy")
	assert.Contains(t, err.Error(), "backslash")
}

// TestEntriesRejectNestedPath checks that a component that holds a file and a
// file under it fails the render.
func TestEntriesRejectNestedPath(t *testing.T) {
	u := &unit{key: "c", held: map[string][]byte{"a": nil, "a/b.yaml": nil}}
	_, _, err := (&engine{}).entries([]*unit{u})
	assert.ErrorContains(t, err, "path a/b.yaml: under path a")
}

// TestPrune checks the deletes of manifest.md F7 rules 3 and 4: a stale
// regular file is deleted, with a warning naming both digests when it was
// changed by hand, and each directory it left empty goes, up to but not
// including the write-to directory.  A path that is gone is skipped.  A path
// that breaks F3, is reserved, has a parent that is a symlink or a file, or
// is not a regular file is left with a warning, and nothing outside the
// write-to directory is touched.
func TestPrune(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "deploy")
	write := func(p, data string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o777))
		require.NoError(t, os.WriteFile(p, []byte(data), 0o666))
	}
	write(filepath.Join(dir, "a/b/c/stale.yaml"), "a/b/c/stale.yaml")
	write(filepath.Join(dir, "a/keep.yaml"), "keep")
	write(filepath.Join(dir, "edited.yaml"), "edited by hand\n")
	write(filepath.Join(dir, "only/stale.yaml"), "only/stale.yaml")
	write(filepath.Join(dir, "file"), "")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "subdir"), 0o777))
	write(filepath.Join(dir, manifest.Name), "{}")
	outside := filepath.Join(base, "outside")
	write(filepath.Join(outside, "secret.yaml"), "secret.yaml")
	write(filepath.Join(base, "escape.yaml"), "../escape.yaml")
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "link")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.yaml"), filepath.Join(dir, "file-link")))

	stale := []core.ManifestEntry{
		entry("a/b/c/stale.yaml", "a"),
		entry("edited.yaml", "a"),
		entry("only/stale.yaml", "a"),
		entry("gone.yaml", "a"),
		entry("missing/under.yaml", "a"),
		entry("file/under.yaml", "a"),
		entry("subdir", "a"),
		entry("link/secret.yaml", "a"),
		entry("file-link", "a"),
		entry("../escape.yaml", "a"),
		entry(filepath.ToSlash(filepath.Join(outside, "secret.yaml")), "a"),
		entry(manifest.Name, "a"),
	}
	var logs bytes.Buffer
	ctx := pruneCtx(&logs)
	e := &engine{}
	kept, pruned := e.prune(ctx, dir, nil, nil, stale)
	assert.Empty(t, kept)
	assert.Equal(t, 3, pruned)

	assert.NoFileExists(t, filepath.Join(dir, "a/b/c/stale.yaml"))
	assert.NoDirExists(t, filepath.Join(dir, "a/b"), "emptied directories are removed")
	assert.FileExists(t, filepath.Join(dir, "a/keep.yaml"), "a directory that is not empty stays")
	assert.NoFileExists(t, filepath.Join(dir, "edited.yaml"))
	assert.NoDirExists(t, filepath.Join(dir, "only"))
	assert.DirExists(t, dir, "the write-to directory is never removed")
	assert.FileExists(t, filepath.Join(dir, "file"))
	assert.DirExists(t, filepath.Join(dir, "subdir"))
	assert.FileExists(t, filepath.Join(dir, manifest.Name))
	assert.FileExists(t, filepath.Join(outside, "secret.yaml"))
	assert.FileExists(t, filepath.Join(base, "escape.yaml"))
	fi, err := os.Lstat(filepath.Join(dir, "file-link"))
	require.NoError(t, err)
	assert.Equal(t, fs.ModeSymlink, fi.Mode()&fs.ModeSymlink, "a symlink is not deleted")

	out := logs.String()
	assert.Contains(t, out, "changed by hand: sha256 "+manifest.FileDigest([]byte("edited by hand\n"))+", recorded "+manifest.FileDigest([]byte("edited.yaml"))+"; recover it with git checkout")
	assert.Contains(t, out, "its parent link is a symlink")
	assert.Contains(t, out, "its parent file is not a directory")
	assert.Contains(t, out, "file-link of component a: not a regular file")
	assert.Contains(t, out, "subdir of component a: not a regular file")
	assert.Contains(t, out, "reserved for the manifest")
	assert.Contains(t, out, "not local to the write-to directory")

	// A first render, with no stale entries, prunes nothing.
	kept, pruned = e.prune(ctx, filepath.Join(base, "missing"), nil, nil, nil)
	assert.Empty(t, kept)
	assert.Zero(t, pruned)
}

// pruneCtx returns a context whose logger writes every level to logs.
func pruneCtx(logs *bytes.Buffer) context.Context {
	return logger.NewContext(context.Background(), slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
}

// TestPruneAlias checks that a stale path that is another name of a file
// this render wrote, or of the manifest, is not deleted, as on a
// case-insensitive filesystem.  fileID is replaced to fold case, so two
// distinct files on this filesystem act as one.
func TestPruneAlias(t *testing.T) {
	orig := fileID
	t.Cleanup(func() { fileID = orig })
	fileID = func(p string, _ os.FileInfo) (any, bool) { return strings.ToLower(p), true }

	dir := t.TempDir()
	for _, p := range []string{"foo.yaml", "Foo.yaml", "Dir/a.yaml", "dir/a.yaml", manifest.Name, strings.ToUpper(manifest.Name), "other.yaml", "kept.yaml", "KEPT.yaml"} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o777))
		require.NoError(t, os.WriteFile(filepath.Join(dir, p), []byte(p), 0o666))
	}
	written := []core.ManifestEntry{entry("foo.yaml", "a"), entry("dir/a.yaml", "a")}
	// kept.yaml is the file of a component not selected, carried over.
	carried := []core.ManifestEntry{entry("kept.yaml", "b"), entry("gone.yaml", "b")}
	stale := []core.ManifestEntry{entry("Foo.yaml", "a"), entry("Dir/a.yaml", "a"), entry(strings.ToUpper(manifest.Name), "a"), entry("KEPT.yaml", "a"), entry("other.yaml", "a")}
	var logs bytes.Buffer
	kept, pruned := (&engine{}).prune(pruneCtx(&logs), dir, written, carried, stale)
	assert.Empty(t, kept)
	assert.Equal(t, 1, pruned)
	for _, p := range []string{"foo.yaml", "Foo.yaml", "Dir/a.yaml", "dir/a.yaml", manifest.Name, strings.ToUpper(manifest.Name), "kept.yaml", "KEPT.yaml"} {
		assert.FileExists(t, filepath.Join(dir, p))
	}
	assert.NoFileExists(t, filepath.Join(dir, "other.yaml"))
	assert.Contains(t, logs.String(), "Foo.yaml of component a: it is another name of "+filepath.Join(dir, "foo.yaml"))
	assert.Contains(t, logs.String(), "KEPT.yaml of component a: it is another name of "+filepath.Join(dir, "kept.yaml"))
	assert.NotContains(t, logs.String(), "level=WARN")
}

// TestPruneFailures checks that a stale file that cannot be deleted warns,
// stays listed, and does not stop the others; that one that cannot be read
// is deleted with a warning; that a symlink within the write-to directory,
// as a parent or as the file itself, is not followed; and that a file
// already gone still has its emptied parents removed.
func TestPruneFailures(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dir := t.TempDir()
	write := func(p string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o777))
		require.NoError(t, os.WriteFile(filepath.Join(dir, p), []byte(p), 0o666))
	}
	write("locked/stale.yaml")
	write("unreadable/stale.yaml")
	write("real/target.yaml")
	write("after.yaml")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "empty/nested"), 0o777))
	require.NoError(t, os.Symlink("real", filepath.Join(dir, "inlink")))
	require.NoError(t, os.Symlink("real/target.yaml", filepath.Join(dir, "filelink.yaml")))
	require.NoError(t, os.Chmod(filepath.Join(dir, "unreadable/stale.yaml"), 0o000))
	require.NoError(t, os.Chmod(filepath.Join(dir, "locked"), 0o555))
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "locked"), 0o777) })

	stale := []core.ManifestEntry{
		entry("locked/stale.yaml", "a"),
		entry("unreadable/stale.yaml", "a"),
		entry("inlink/target.yaml", "a"),
		entry("filelink.yaml", "a"),
		entry("empty/nested/gone.yaml", "a"),
		entry("after.yaml", "a"),
	}
	var logs bytes.Buffer
	kept, pruned := (&engine{}).prune(pruneCtx(&logs), dir, nil, nil, stale)
	assert.Equal(t, []string{"locked/stale.yaml"}, paths(kept))
	assert.Equal(t, 2, pruned)

	assert.FileExists(t, filepath.Join(dir, "locked/stale.yaml"))
	assert.NoFileExists(t, filepath.Join(dir, "unreadable/stale.yaml"))
	assert.NoDirExists(t, filepath.Join(dir, "unreadable"))
	assert.FileExists(t, filepath.Join(dir, "real/target.yaml"))
	fi, err := os.Lstat(filepath.Join(dir, "filelink.yaml"))
	require.NoError(t, err)
	assert.Equal(t, fs.ModeSymlink, fi.Mode()&fs.ModeSymlink)
	assert.NoDirExists(t, filepath.Join(dir, "empty"))
	assert.NoFileExists(t, filepath.Join(dir, "after.yaml"))

	out := logs.String()
	assert.Contains(t, out, "could not prune stale file "+filepath.Join(dir, "locked/stale.yaml"))
	assert.Contains(t, out, "holos keeps it")
	assert.Contains(t, out, "unreadable/stale.yaml of component a, which could not hash")
	assert.Contains(t, out, "its parent inlink is a symlink")
	assert.Contains(t, out, "filelink.yaml of component a: not a regular file")
	assert.Contains(t, out, "empty/nested/gone.yaml of component a is already gone")
}

// TestKeepStale checks that a --no-prune render deletes nothing and keeps
// the entry of each stale regular file, re-hashed, and drops the rest.
func TestKeepStale(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "deploy")
	write := func(p, data string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o777))
		require.NoError(t, os.WriteFile(p, []byte(data), 0o666))
	}
	write(filepath.Join(dir, "a/b/stale.yaml"), "a/b/stale.yaml")
	write(filepath.Join(dir, "edited.yaml"), "edited by hand\n")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "subdir"), 0o777))
	outside := filepath.Join(base, "outside")
	write(filepath.Join(outside, "secret.yaml"), "secret.yaml")
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "link")))
	write(filepath.Join(dir, "file"), "")
	write(filepath.Join(dir, "owned.yaml"), "owned")
	require.NoError(t, os.Link(filepath.Join(dir, "owned.yaml"), filepath.Join(dir, "alias.yaml")))

	stale := []core.ManifestEntry{
		entry("a/b/stale.yaml", "a"),
		entry("edited.yaml", "a"),
		entry("gone.yaml", "a"),
		entry("missing/under.yaml", "a"),
		entry("subdir", "a"),
		entry("link/secret.yaml", "a"),
		entry("file/under.yaml", "a"),
		entry("alias.yaml", "a"),
	}
	var logs bytes.Buffer
	written := []core.ManifestEntry{entry("owned.yaml", "a")}
	kept := keepStale(pruneCtx(&logs), dir, written, nil, stale)
	assert.Equal(t, []string{"a/b/stale.yaml", "edited.yaml"}, paths(kept))
	assert.Equal(t, stale[0], kept[0], "an unchanged file keeps its entry as it was")
	assert.Equal(t, manifest.FileDigest([]byte("edited by hand\n")), kept[1].Digest.SHA256, "a kept entry is re-hashed")
	assert.FileExists(t, filepath.Join(dir, "a/b/stale.yaml"))
	assert.FileExists(t, filepath.Join(dir, "edited.yaml"))
	assert.FileExists(t, filepath.Join(outside, "secret.yaml"))

	out := logs.String()
	assert.Contains(t, out, "a/b/stale.yaml of component a: --no-prune")
	assert.Contains(t, out, "changed by hand: sha256 "+manifest.FileDigest([]byte("edited by hand\n"))+", recorded "+manifest.FileDigest([]byte("edited.yaml"))+"; the next render without --no-prune deletes it")
	assert.Equal(t, 2, strings.Count(out, "the file is gone"))
	assert.Contains(t, out, "subdir of component a: not a regular file; holos no longer manages it")
	assert.Contains(t, out, "secret.yaml of component a: its parent link is a symlink; holos no longer manages it")
	assert.Contains(t, out, "under.yaml of component a: its parent file is not a directory; holos no longer manages it")
	assert.Equal(t, 3, strings.Count(out, "level=WARN msg=\"dropped stale file"))
	assert.Contains(t, out, "alias.yaml of component a: it is another name of "+filepath.Join(dir, "owned.yaml")+", which holos manages")
	assert.FileExists(t, filepath.Join(dir, "alias.yaml"))

	// A write-to directory that is gone keeps nothing.
	assert.Empty(t, keepStale(pruneCtx(&logs), filepath.Join(base, "missing"), nil, nil, stale))
}

// TestWarnNoTypeMeta checks the one warning for every component without
// typemeta.yaml: sorted paths, each once, and the fix.
func TestWarnNoTypeMeta(t *testing.T) {
	var logs bytes.Buffer
	ctx := pruneCtx(&logs)
	warnNoTypeMeta(ctx, []*unit{{path: "components/b"}})
	assert.Empty(t, logs.String())
	warnNoTypeMeta(ctx, []*unit{
		{path: "components/c", noTypeMeta: true},
		{path: "components/a", noTypeMeta: true},
		{path: "components/b"},
		{path: "components/c", noTypeMeta: true},
	})
	out := logs.String()
	assert.Equal(t, 1, strings.Count(out, "level=WARN"))
	assert.Contains(t, out, "2 components have no typemeta.yaml: rendering as v1alpha5: components/a, components/c; add typemeta.yaml with the component's apiVersion to silence this")
}
