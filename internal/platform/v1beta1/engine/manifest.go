package engine

import (
	"context"
	"fmt"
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
)

// This file writes holos.manifest.json and its sidecar after a render
// (doc/design/v1beta1/manifest.md).  [Render] reads the previous manifest
// before any task runs ([engine.readPrevious]), and once every task
// succeeded gathers one entry per file the render wrote ([engine.entries]),
// carries over the entries of the components not selected
// ([engine.carryOver]), prunes ([engine.prune], for now a seam that keeps
// the stale files and their entries), then writes the manifest and the
// sidecar ([manifest.Write]), the order of F8.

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
// of the components not selected, prunes, then writes the manifest and its
// sidecar (F8).  It runs only after every task succeeded.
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
	kept, err := e.prune(ctx, dir, stale)
	if err != nil {
		return surface(err)
	}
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

// prune is the seam for the pruning of F7, which runs after every task
// succeeded and before the manifest is written.  It returns the stale
// entries that stay in the manifest.  Pruning is not implemented yet, so
// every stale file stays on disk, and the manifest keeps listing it, so the
// pruning that lands later can still find and delete it.  A stale entry is
// re-hashed from disk, the truth of the file now; an entry whose file is
// gone, or is no longer a regular file under real directories, is dropped.
// Once pruning lands it deletes the stale files and keeps none.
func (e *engine) prune(ctx context.Context, dir string, stale []core.ManifestEntry) ([]core.ManifestEntry, error) {
	if len(stale) == 0 {
		return nil, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errors.Format("could not open write-to directory %s: %w", dir, err)
	}
	defer root.Close()
	log := logger.FromContext(ctx)
	kept := make([]core.ManifestEntry, 0, len(stale))
	for _, entry := range stale {
		data, ok, err := readStale(root, entry.Path)
		if err != nil {
			return nil, errors.Format("could not check stale file %s: %w", filepath.Join(dir, filepath.FromSlash(entry.Path)), err)
		}
		if !ok {
			log.DebugContext(ctx, fmt.Sprintf("dropped stale entry %s of component %s: no regular file", entry.Path, entry.Component), "path", entry.Path, "component", entry.Component)
			continue
		}
		entry.Digest = core.Digest{SHA256: manifest.FileDigest(data)}
		kept = append(kept, entry)
		log.InfoContext(ctx, fmt.Sprintf("kept stale file %s of component %s: pruning is not implemented yet", entry.Path, entry.Component), "path", entry.Path, "component", entry.Component)
	}
	return kept, nil
}

// readStale reads the file at the slash-separated path p through root, the
// walk F7 rule 3 describes.  Each parent element must be a directory, not a
// symlink; then p must be a regular file.  It returns false when the path is
// gone: a parent or p is missing, not a directory, a symlink, or p is not a
// regular file.  Nothing is read outside the write-to directory.
func readStale(root *os.Root, p string) ([]byte, bool, error) {
	gone := func(err error) bool {
		return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP)
	}
	elems := strings.Split(p, "/")
	for idx := 1; idx < len(elems); idx++ {
		fi, err := root.Lstat(strings.Join(elems[:idx], "/"))
		if gone(err) {
			return nil, false, nil
		} else if err != nil {
			return nil, false, err
		}
		if !fi.IsDir() {
			return nil, false, nil
		}
	}
	fi, err := root.Lstat(p)
	if gone(err) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, false, nil
	}
	data, err := root.ReadFile(p)
	if gone(err) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	return data, true, nil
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
