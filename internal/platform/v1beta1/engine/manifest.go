package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/manifest"
	"golang.org/x/text/unicode/norm"
)

// This file writes holos.manifest.json and its sidecar after a render
// (doc/design/v1beta1/manifest.md).  [Render] reads the previous manifest
// before any task runs ([engine.readPrevious]), and once every task
// succeeded gathers one entry per file the render wrote ([engine.entries]),
// carries over the entries of the components not selected
// ([engine.carryOver]), deletes the stale files ([engine.prune], F7), then
// writes the manifest and the sidecar ([manifest.Write]), the order of F8.

// sinkInfo describes one v1beta1 Artifact sink, by its absolute final path.
type sinkInfo struct {
	// id is the canonical ID of the sink.
	id string
	// input is the store path of the sink's single input.
	input string
}

// writeToDir returns the write-to directory the sinks and opaque nodes write
// under, as the unit build options resolve it.
func (e *engine) writeToDir() string {
	return filepath.Join(e.cfg.Root, e.cfg.WriteTo)
}

// recordIdentity records the identity of a v1beta1 task, by canonical ID, for
// its manifest entries (F4).  A task that runs alone has none.
func (e *engine) recordIdentity(id, ident string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.identities == nil {
		e.identities = make(map[string]string)
	}
	e.identities[id] = ident
}

// identity returns the identity recorded for the task id, "" for a task
// that ran alone.
func (e *engine) identity(id string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.identities[id]
}

// readPrevious reads and checks the previous manifest before any task runs
// (F7 rule 1).  A manifest that does not parse, or holds an entry that breaks
// a rule, fails the render.  A sidecar or tree digest that does not match
// warns and changes nothing else.
func (e *engine) readPrevious(ctx context.Context) error {
	dir := e.writeToDir()
	prev, err := manifest.Read(dir)
	if err != nil {
		return surface(err)
	}
	e.previous = prev
	if prev == nil {
		return nil
	}
	log := logger.FromContext(ctx)
	file := filepath.Join(dir, manifest.Name)
	if prev.SidecarMissing {
		log.WarnContext(ctx, fmt.Sprintf("previous manifest %s has no sidecar %s", file, manifest.SidecarName), "path", file)
	} else if !prev.SidecarMatches {
		log.WarnContext(ctx, fmt.Sprintf("previous manifest %s does not match its sidecar %s", file, manifest.SidecarName), "path", file)
	}
	if !prev.TreeMatches {
		log.WarnContext(ctx, fmt.Sprintf("previous manifest %s: tree does not match its entries", file), "path", file)
	}
	return nil
}

// writeManifest gathers the entries of this render, carries over the entries
// of the components not selected, deletes the stale files, then writes the
// manifest and its sidecar (F8).  It runs only after every task succeeded.
func (e *engine) writeManifest(ctx context.Context, units []*unit) error {
	dir := e.writeToDir()
	components := make([]string, 0, len(units))
	for _, u := range units {
		components = append(components, u.key)
	}
	written, dirs, err := e.entries(dir, units)
	if err != nil {
		return surface(err)
	}
	carried, stale := e.carryOver(components, written, dirs)
	kept, pruned := e.prune(ctx, dir, written, carried, stale)
	e.pruned = pruned
	m, err := manifest.New(slices.Concat(written, carried, kept))
	if err != nil {
		return surface(errors.Format("could not write %s: %w", filepath.Join(dir, manifest.Name), err))
	}
	data, err := manifest.Encode(m)
	if err != nil {
		return surface(err)
	}
	if err := manifest.Write(dir, data); err != nil {
		return surface(err)
	}
	logger.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("wrote %s: %d entries, tree %s", filepath.Join(dir, manifest.Name), len(m.Entries), m.Tree), "entries", len(m.Entries), "tree", m.Tree)
	return nil
}

// prune deletes the stale files of F7 rule 3, after every task succeeded and
// before the manifest is written (F8), and returns the stale entries the new
// manifest keeps and the number of files it deleted.  The stale entries come
// from the previous manifest, which is not trusted, so each path is checked
// again, and every file operation goes through an [os.Root] of the write-to
// directory: no path and no symlink reaches outside it.  The root stops an
// escape, not a concurrent writer with write access to the directory that
// swaps a parent for a symlink within it between two checks; the lock keeps
// other holos processes out.
//
// A stale entry is dropped from the new manifest when its file was deleted,
// was already gone, is another name of a file this render owns (written,
// carried over, or the manifest's own files), or was refused with a warning, so holos stops
// owning it.  An entry whose file could not be checked or deleted is kept,
// with a warning, so holos still owns it and the next render tries again: a
// prune error never fails the render.
//
// A --no-prune render would skip this step and keep every stale entry.
func (e *engine) prune(ctx context.Context, dir string, written, carried, stale []core.ManifestEntry) ([]core.ManifestEntry, int) {
	if len(stale) == 0 {
		return nil, 0
	}
	log := logger.FromContext(ctx)
	keepAll := func(err error) ([]core.ManifestEntry, int) {
		log.WarnContext(ctx, fmt.Sprintf("did not prune %d stale files in %s: %v; holos keeps them", len(stale), dir, err), "path", dir)
		return stale, 0
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0
	} else if err != nil {
		return keepAll(err)
	}
	defer root.Close()
	owned, err := ownedBy(root, written, carried)
	if err != nil {
		return keepAll(err)
	}
	var kept []core.ManifestEntry
	pruned := 0
	for _, entry := range stale {
		ok, err := pruneFile(ctx, root, dir, owned, entry)
		if err != nil {
			file := filepath.Join(dir, filepath.FromSlash(entry.Path))
			log.WarnContext(ctx, fmt.Sprintf("could not prune stale file %s of component %s: %v; holos keeps it", file, entry.Component, err), "path", file, "component", entry.Component)
			kept = append(kept, entry)
			continue
		}
		if ok {
			pruned++
		}
	}
	return kept, pruned
}

// ownedFiles holds the files a render owns after its tasks ran, by identity
// rather than by path: on a case- or normalization-insensitive filesystem
// another spelling of a path names the same file.
type ownedFiles struct {
	// ids holds the path of each file by its identity, where [fileID] gives
	// one.
	ids map[any]string
	// byKey holds the rest by folded path, each candidate confirmed with
	// [os.SameFile]; all holds them in order, for the scan on a miss.
	byKey map[string][]ownedFile
	all   []ownedFile
}

// ownedFile is one owned file without an identity, by its path.
type ownedFile struct {
	path string
	info os.FileInfo
}

// foldKey returns the case-folded NFC form of p, so the spellings a
// case- or normalization-insensitive filesystem treats as one share a key.
func foldKey(p string) string {
	return strings.ToLower(norm.NFC.String(p))
}

func (o *ownedFiles) add(p string, fi os.FileInfo) {
	if id, ok := fileID(p, fi); ok {
		o.ids[id] = p
		return
	}
	f := ownedFile{path: p, info: fi}
	o.byKey[foldKey(p)] = append(o.byKey[foldKey(p)], f)
	o.all = append(o.all, f)
}

// has returns the owned path of fi, found at p, and whether it is one of the
// owned files.  Without an identity it tries the files of the same folded
// path first, then every owned file, since a filesystem may fold names in
// ways foldKey does not.
func (o *ownedFiles) has(p string, fi os.FileInfo) (string, bool) {
	if id, ok := fileID(p, fi); ok {
		owner, found := o.ids[id]
		return owner, found
	}
	for _, f := range o.byKey[foldKey(p)] {
		if os.SameFile(fi, f.info) {
			return f.path, true
		}
	}
	for _, f := range o.all {
		if os.SameFile(fi, f.info) {
			return f.path, true
		}
	}
	return "", false
}

// ownedBy returns the files this render owns in root: each file it wrote or
// carried over, and the manifest, its sidecar and their temporary files
// that exist.
func ownedBy(root *os.Root, owned ...[]core.ManifestEntry) (*ownedFiles, error) {
	files := &ownedFiles{ids: make(map[any]string), byKey: make(map[string][]ownedFile)}
	names := manifest.ReservedNames()
	for _, entries := range owned {
		for _, entry := range entries {
			names = append(names, entry.Path)
		}
	}
	for _, p := range names {
		fi, err := root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		} else if err != nil {
			return nil, err
		}
		files.add(p, fi)
	}
	return files, nil
}

// pruneFile deletes the stale file of entry through root and then each
// parent directory it left empty, and reports whether it deleted the file.
// It refuses, with a warning, a path that breaks F3 or is reserved for the
// manifest, a path with a parent that is a symlink or not a directory, and a
// path that is not a regular file.  A path already gone is skipped, and so
// is a path that is another name of an owned file.  A file whose bytes
// differ from the recorded digest was changed by hand: it is deleted with a
// warning that names both digests, and one that cannot be read is deleted
// with a warning too.  An error means the file may still be there.
func pruneFile(ctx context.Context, root *os.Root, dir string, owned *ownedFiles, entry core.ManifestEntry) (bool, error) {
	log := logger.FromContext(ctx)
	p := entry.Path
	file := filepath.Join(dir, filepath.FromSlash(p))
	refuse := func(reason string) {
		log.WarnContext(ctx, fmt.Sprintf("did not prune stale file %s of component %s: %s; holos no longer manages it", file, entry.Component, reason), "path", file, "component", entry.Component)
	}
	if err := manifest.CheckPath(p); err != nil {
		refuse(err.Error())
		return false, nil
	}
	if manifest.Reserved(p) {
		refuse("reserved for the manifest")
		return false, nil
	}
	gone := func(err error) bool {
		return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
	}
	elems := strings.Split(p, "/")
	alreadyGone := func() (bool, error) {
		log.DebugContext(ctx, fmt.Sprintf("stale file %s of component %s is already gone", file, entry.Component), "path", file, "component", entry.Component)
		removeEmptyParents(ctx, root, dir, elems)
		return false, nil
	}
	for idx := 1; idx < len(elems); idx++ {
		parent := strings.Join(elems[:idx], "/")
		fi, err := root.Lstat(parent)
		if gone(err) {
			return alreadyGone()
		} else if err != nil {
			return false, err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			refuse(fmt.Sprintf("its parent %s is a symlink", parent))
			return false, nil
		}
		if !fi.IsDir() {
			refuse(fmt.Sprintf("its parent %s is not a directory", parent))
			return false, nil
		}
	}
	fi, err := root.Lstat(p)
	if gone(err) {
		return alreadyGone()
	} else if err != nil {
		return false, err
	}
	if owner, ok := owned.has(p, fi); ok {
		ownerFile := filepath.Join(dir, filepath.FromSlash(owner))
		log.InfoContext(ctx, fmt.Sprintf("did not prune stale file %s of component %s: it is another name of %s, which holos manages", file, entry.Component, ownerFile), "path", file, "component", entry.Component, "owner", ownerFile)
		return false, nil
	}
	if !fi.Mode().IsRegular() {
		refuse("not a regular file")
		return false, nil
	}
	digest, hashErr := rootDigest(root, p)
	if err := root.Remove(p); errors.Is(err, fs.ErrNotExist) {
		return alreadyGone()
	} else if err != nil {
		return false, err
	}
	switch {
	case hashErr != nil:
		log.WarnContext(ctx, fmt.Sprintf("pruned stale file %s of component %s, which could not hash: %v; recover it with git checkout", file, entry.Component, hashErr), "path", file, "component", entry.Component)
	case digest != entry.Digest.SHA256:
		log.WarnContext(ctx, fmt.Sprintf("pruned stale file %s of component %s, which was changed by hand: sha256 %s, recorded %s; recover it with git checkout", file, entry.Component, digest, entry.Digest.SHA256), "path", file, "component", entry.Component, "sha256", digest, "recorded", entry.Digest.SHA256)
	default:
		log.InfoContext(ctx, fmt.Sprintf("pruned stale file %s of component %s", file, entry.Component), "path", file, "component", entry.Component)
	}
	removeEmptyParents(ctx, root, dir, elems)
	return true, nil
}

// rootDigest returns the lowercase hex sha256 of the file p in root.
func rootDigest(root *os.Root, p string) (string, error) {
	f, err := root.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// removeEmptyParents removes each parent directory of the path elems that is
// now empty, deepest first, up to but not including the write-to directory
// (F7 rule 4).  A parent that is already gone is passed over.  It stops at
// the first parent that is not an empty directory: [os.Root.Remove] fails on
// a directory that is not empty, and a parent that is no longer a directory
// is left alone.
func removeEmptyParents(ctx context.Context, root *os.Root, dir string, elems []string) {
	for idx := len(elems) - 1; idx >= 1; idx-- {
		parent := strings.Join(elems[:idx], "/")
		fi, err := root.Lstat(parent)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !fi.IsDir() {
			return
		}
		if err := root.Remove(parent); err != nil {
			return
		}
		abs := filepath.Join(dir, filepath.FromSlash(parent))
		logger.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("removed empty directory %s", abs), "path", abs)
	}
}

// carryOver splits the entries of the previous manifest (F7 rule 2).  An
// entry at a path this render wrote belongs to its new writer and is
// dropped, and so is an entry this render replaced: one at or under a
// directory artifact this render wrote, which replaced the whole directory;
// one under a file this render wrote; and one with a file this render wrote
// under it, so its path is a directory now.  Of the rest, an entry of a
// selected component is stale, and an entry of a component not selected is
// carried over unchanged.
//
// With e.cfg.Subset false every component is selected, so every entry this
// render did not write is stale, a component removed from the platform's
// included.
func (e *engine) carryOver(components []string, written []core.ManifestEntry, dirs []string) (carried, stale []core.ManifestEntry) {
	if e.previous == nil {
		return nil, nil
	}
	paths := make(map[string]bool, len(written))
	parents := make(map[string]bool)
	for _, entry := range written {
		paths[entry.Path] = true
		for p := path.Dir(entry.Path); p != "."; p = path.Dir(p) {
			parents[p] = true
		}
	}
	replaced := func(p string) bool {
		if paths[p] || parents[p] {
			return true
		}
		for _, dir := range dirs {
			if p == dir || strings.HasPrefix(p, dir+"/") {
				return true
			}
		}
		for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
			if paths[dir] {
				return true
			}
		}
		return false
	}
	for _, entry := range e.previous.Manifest.Entries {
		switch {
		case replaced(entry.Path):
		case !e.cfg.Subset || slices.Contains(components, entry.Component):
			stale = append(stale, entry)
		default:
			carried = append(carried, entry)
		}
	}
	return carried, stale
}

// entries returns one entry for each file this render wrote (F4), and the
// directory artifacts written, slash-separated relative to dir.  A file of a
// v1beta1 sink carries the canonical ID of the task that produced it and that
// task's identity; a directory artifact gives one entry for each regular
// file under it.  A file of an opaque node carries its component only.  Each
// file is hashed as it is on disk now that its node finished.
func (e *engine) entries(dir string, units []*unit) ([]core.ManifestEntry, []string, error) {
	var entries []core.ManifestEntry
	var dirs []string
	for _, u := range units {
		for _, dest := range u.Written() {
			if u.taskSet == nil {
				entry, err := fileEntry(dir, dest, u.key)
				if err != nil {
					return nil, nil, err
				}
				entries = append(entries, entry)
				continue
			}
			sink, ok := u.artifacts[dest]
			if !ok {
				return nil, nil, errors.Format("component %s: wrote %s, which no sink declares", u.key, dest)
			}
			files, isDir, err := artifactFiles(dest)
			if err != nil {
				return nil, nil, errors.Format("task %s: %w", sink.id, err)
			}
			// A directory artifact, or one whose empty input removed it, owns
			// the whole path.
			if isDir || len(files) == 0 {
				rel, err := relPath(dir, dest)
				if err != nil {
					return nil, nil, errors.Format("task %s: %w", sink.id, err)
				}
				dirs = append(dirs, rel)
			}
			for _, rel := range files {
				file, store := dest, sink.input
				if rel != "" {
					file = filepath.Join(dest, filepath.FromSlash(rel))
					store = sink.input + "/" + rel
				}
				entry, err := fileEntry(dir, file, u.key)
				if err != nil {
					return nil, nil, errors.Format("task %s: %w", sink.id, err)
				}
				entry.Task = sink.id
				if producer := u.producer(store); producer != "" {
					entry.Task = CanonicalID(u.key, producer)
				}
				entry.Identity = e.identity(entry.Task)
				entries = append(entries, entry)
			}
		}
	}
	return entries, dirs, nil
}

// producer returns the name of the task of the unit whose output holds the
// store path p: the output equal to p, or a directory output above it.
// Outputs are prefix-free, so at most one task does.  It returns "" when no
// task produced p, as for a file the component loaded from its directory.
func (u *unit) producer(p string) string {
	for dir := p; dir != "."; dir = path.Dir(dir) {
		if name, ok := u.outputs[dir]; ok {
			return name
		}
		if !strings.Contains(dir, "/") {
			break
		}
	}
	return ""
}

// artifactFiles lists the files of the artifact a sink wrote at dest: ""
// for a file, the slash-separated path of each regular file under it for a
// directory.  A sink writes only regular files, so anything else under a
// directory is an error.  A missing dest, an empty directory input written
// in place, has no files.
func artifactFiles(dest string) (files []string, isDir bool, err error) {
	fi, err := os.Lstat(dest)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	if fi.Mode().IsRegular() {
		return []string{""}, false, nil
	}
	if !fi.IsDir() {
		return nil, false, fmt.Errorf("artifact %s: not a regular file or directory", dest)
	}
	err = filepath.WalkDir(dest, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return nil
		case d.Type().IsRegular():
			rel, err := filepath.Rel(dest, p)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
			return nil
		default:
			return fmt.Errorf("artifact file %s: not a regular file", p)
		}
	})
	if err != nil {
		return nil, true, err
	}
	return files, true, nil
}

// fileEntry returns the entry of the file at the absolute path file, written
// by component key, with its path relative to dir checked against F3 and its
// digest hashed from disk.
func fileEntry(dir, file, key string) (core.ManifestEntry, error) {
	rel, err := relPath(dir, file)
	if err != nil {
		return core.ManifestEntry{}, err
	}
	if manifest.Reserved(rel) {
		return core.ManifestEntry{}, fmt.Errorf("component %s: wrote %s, a path reserved for the manifest", key, rel)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return core.ManifestEntry{}, fmt.Errorf("component %s: could not hash %s: %w", key, file, err)
	}
	return core.ManifestEntry{
		Path:      rel,
		Digest:    core.Digest{SHA256: manifest.FileDigest(data)},
		Component: key,
	}, nil
}

// relPath returns file relative to dir, slash-separated, checked against the
// path rules of F3.  A path that breaks them fails the render.
func relPath(dir, file string) (string, error) {
	rel, err := filepath.Rel(dir, file)
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	if err := manifest.CheckPath(rel); err != nil {
		return "", fmt.Errorf("could not list %s in %s: %w", file, manifest.Name, err)
	}
	return rel, nil
}
