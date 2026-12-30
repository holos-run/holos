package engine

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/holos-run/holos/internal/artifact"
	"github.com/holos-run/holos/internal/errors"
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
// claims them in the render's [writtenFiles], and holds them in the unit
// until every task of the render succeeded ([unit.write]).  The bytes written
// are the store's; the v1alpha5 and v1alpha6 packages are unchanged.
type legacyStore struct {
	artifact.Store
	// writeTo is the absolute write-to directory.
	writeTo string
	unit    *unit
	files   *writtenFiles
}

// storeKeyer is the part of [artifact.MapStore] that lists every store path.
type storeKeyer interface {
	Keys() []string
}

// Save holds the file or directory tree p of the store as a final artifact.
// A save outside the write-to directory, into a build temp directory, is not
// a final artifact and passes through.
func (s *legacyStore) Save(dir, p string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != s.writeTo || strings.HasSuffix(p, "/") {
		return s.Store.Save(dir, p)
	}
	files, err := s.list(p)
	if err != nil {
		return err
	}
	if err := s.files.claim(s.unit.key, slices.Sorted(maps.Keys(files))); err != nil {
		return err
	}
	s.unit.hold(files)
	return nil
}

// list returns the files [artifact.MapStore.Save] writes for p, by cleaned
// store path: p itself when the store holds it, otherwise every store path
// under the directory p.
func (s *legacyStore) list(p string) (map[string][]byte, error) {
	if data, ok := s.Get(p); ok {
		return map[string][]byte{relClean(p): data}, nil
	}
	keyer, ok := s.Store.(storeKeyer)
	if !ok {
		return nil, errors.Format("could not save %s: store does not list its paths", p)
	}
	files := make(map[string][]byte)
	for _, key := range keyer.Keys() {
		if strings.HasPrefix(key, p+"/") {
			files[relClean(key)], _ = s.Get(key)
		}
	}
	return files, nil
}

// relClean returns the store path p clean and without a leading slash, since a
// v1alpha5 or v1alpha6 component may declare /a.yaml for a.yaml.
func relClean(p string) string {
	return path.Clean(strings.TrimLeft(p, "/"))
}

// writeLegacy writes the files an opaque node holds under dir, as
// [artifact.MapStore.Save] does: v1alpha5 and v1alpha6 components share
// directories, so a directory is not replaced as a whole.
func writeLegacy(dir string, files map[string][]byte) error {
	for _, p := range slices.Sorted(maps.Keys(files)) {
		dest := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dest), 0o777); err != nil {
			return errors.Wrap(err)
		}
		if err := os.WriteFile(dest, files[p], 0o666); err != nil {
			return errors.Wrap(err)
		}
	}
	return nil
}
