package engine

import (
	"context"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/holos-run/holos/internal/artifact"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/modcheck"
)

// writtenFiles records, for one render, the component that wrote each final
// artifact file of an opaque node, so two opaque nodes writing one file fail
// the render.  v1alpha5 and v1alpha6 components may declare the same or
// overlapping artifact paths, a directory they share, so the static check of
// merge cannot tell a shared directory from a collision; the file-level
// check here can (rendering-migration.md).
type writtenFiles struct {
	mu sync.Mutex
	// files maps each file, a slash-separated path relative to the write-to
	// directory, to the key of the component that wrote it.
	files map[string]string
	// dirs maps each directory above a claimed file to the keys of the
	// components with a file under it.
	dirs map[string]map[string]bool
}

// claim records that component key writes the files, slash-separated and
// relative to the write-to directory.  It fails, recording none of them,
// naming both components and a file, when another component wrote one of
// them in this render, wrote a file where one of them needs a directory, or
// wrote a file under one of them.  A component may write a file twice: its
// artifacts share one store, so the bytes are the same.
func (w *writtenFiles) claim(key string, files []string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.files == nil {
		w.files = make(map[string]string)
		w.dirs = make(map[string]map[string]bool)
	}
	clash := func(file, prev string) error {
		names := []string{prev, key}
		slices.Sort(names)
		return errors.Format("artifact file %s: written by render component %s and render component %s", file, names[0], names[1])
	}
	for _, file := range files {
		if prev, ok := w.files[file]; ok && prev != key {
			return clash(file, prev)
		}
		// Another component's file under this one: it is their directory.
		for _, prev := range slices.Sorted(maps.Keys(w.dirs[file])) {
			if prev != key {
				return clash(file, prev)
			}
		}
		// Another component's file above this one: it needs a directory.
		for dir := path.Dir(file); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if prev, ok := w.files[dir]; ok && prev != key {
				return clash(dir, prev)
			}
		}
	}
	for _, file := range files {
		w.files[file] = key
		for dir := path.Dir(file); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if w.dirs[dir] == nil {
				w.dirs[dir] = make(map[string]bool)
			}
			w.dirs[dir][key] = true
		}
	}
	return nil
}

// legacyStore is the artifact store the engine gives an opaque node's
// BuildPlan.  The v1alpha5 and v1alpha6 builds write each final artifact
// with Save into the write-to directory and nothing else there, so Save is
// the write hook of an opaque node: it lists the files the artifact writes,
// claims them in the render's [writtenFiles] before any is written, then
// delegates to the store's own Save and records them in the unit's written
// list.  The bytes written are the store's; the v1alpha5 and v1alpha6
// packages are unchanged.
type legacyStore struct {
	artifact.Store
	// writeTo is the absolute write-to directory.
	writeTo string
	unit    *unit
	files   *writtenFiles
	// hold takes the write of a final artifact when it has to wait until the
	// objects were compared.  It is nil when Save writes at once.
	hold func(heldWrite)
}

// storeKeyer is the part of [artifact.MapStore] that lists every store path.
type storeKeyer interface {
	Keys() []string
}

// Save writes the file or directory tree p from the store under dir.  A
// save outside the write-to directory, into a build temp directory, is not
// a final artifact and passes through.
func (s *legacyStore) Save(dir, p string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != s.writeTo || strings.HasSuffix(p, "/") {
		return s.Store.Save(dir, p)
	}
	keys, err := s.list(p)
	if err != nil {
		return err
	}
	if err := s.files.claim(s.unit.key, keys); err != nil {
		return err
	}
	write := func(context.Context) error {
		if err := s.Store.Save(dir, p); err != nil {
			return err
		}
		for _, key := range keys {
			s.unit.recordWrite(filepath.Join(dir, filepath.FromSlash(key)))
		}
		return nil
	}
	if s.hold == nil {
		return write(context.Background())
	}
	files := make([]modcheck.File, 0, len(keys))
	for _, key := range keys {
		data, _ := s.Get(key)
		files = append(files, modcheck.File{Component: s.unit.key, Name: s.unit.name(), Path: key, Data: data})
	}
	s.hold(heldWrite{name: s.unit.key, files: files, write: write})
	return nil
}

// list returns the cleaned store paths of the files [artifact.MapStore.Save]
// writes for p, sorted: p itself when the store holds it, otherwise every
// store path under the directory p.
func (s *legacyStore) list(p string) ([]string, error) {
	if _, ok := s.Get(p); ok {
		return []string{path.Clean(p)}, nil
	}
	keyer, ok := s.Store.(storeKeyer)
	if !ok {
		return nil, errors.Format("could not save %s: store does not list its paths", p)
	}
	prefix := p + "/"
	var keys []string
	for _, key := range keyer.Keys() {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, path.Clean(key))
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys), nil
}
