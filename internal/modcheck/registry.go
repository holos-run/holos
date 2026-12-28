// Package modcheck checks the CUE modules that a site is composed of.
//
// CUE records no digest and checks no signature: it renders changed content
// under the same version with no error.  [Check] verifies the signature of each
// module that CUE picks and writes what it verified to cue.mod/holos.sum.
// [UseSum] then makes the CUE loader refuse any other content.  See
// doc/design/v1beta1/modules.md M8.
package modcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"cuelang.org/go/cue/load"
	"cuelang.org/go/mod/modconfig"
	"cuelang.org/go/mod/modfile"
	"cuelang.org/go/mod/module"
	"golang.org/x/mod/sumdb/dirhash"
)

const (
	// SumFile is the path of holos.sum from the root of the module.
	SumFile = "cue.mod/holos.sum"
	// KeysFile is the path of holos.keys from the root of the module.
	KeysFile = "cue.mod/holos.keys"

	moduleFile = "cue.mod/module.cue"
)

// SumMissing reports whether the module at root has the file holos.keys and not
// the file holos.sum, so that nothing checks its modules.
func SumMissing(root string) bool {
	_, keysErr := os.Lstat(filepath.Join(root, KeysFile))
	_, sumErr := os.Stat(filepath.Join(root, SumFile))
	return keysErr == nil && errors.Is(sumErr, os.ErrNotExist)
}

// HasSum reports whether the module at root has the file holos.sum, so that
// holos checks what the module renders.
func HasSum(root string) bool {
	_, err := os.Stat(filepath.Join(root, SumFile))
	return err == nil
}

// UseSum makes a load with cfg refuse each module whose content does not match
// the file holos.sum of the module at cfg.ModuleRoot.  Without that file it
// changes nothing.
//
// Call done with the error of the build once the instances are built.  It cleans
// up, and returns that error, or the reason why a module was refused in its
// place: CUE reports a refusal as an import that it cannot find, often of
// another package, with the reason at the end.
func UseSum(cfg *load.Config) (done func(error) error, err error) {
	root := cfg.ModuleRoot
	sum, err := readSum(root)
	if errors.Is(err, os.ErrNotExist) {
		return func(err error) error { return err }, nil
	}
	if err != nil {
		return nil, err
	}
	keys, err := readKeys(root)
	if err != nil {
		return nil, err
	}
	if err := checkLocal(root, keys); err != nil {
		return nil, err
	}
	base, err := modconfig.NewRegistry(&modconfig.Config{Env: cfg.Env, ClientType: "holos"})
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "holos.modules")
	if err != nil {
		return nil, err
	}
	r := &registry{
		Registry: base,
		sum:      sum,
		keys:     keys,
		dir:      dir,
		verified: make(map[module.Version]*content),
		refused:  make(map[module.Version]error),
	}
	cfg.Registry = r
	return func(err error) error {
		_ = os.RemoveAll(dir)
		if refused := r.refusal(); err != nil && refused != nil {
			return refused
		}
		return err
	}, nil
}

// checkLocal refuses the ways that CUE has to take a module from a directory of
// the site, where nothing checks it.
func checkLocal(root string, keys keyring) error {
	name := filepath.Join(root, "cue.mod", "local-module.cue")
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s can replace a module with one that is not checked: remove it", name)
	}
	for _, l := range keys {
		for _, d := range []string{"gen", "usr", "pkg"} {
			name := filepath.Join(root, "cue.mod", d, filepath.FromSlash(l.path))
			if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%s has CUE that is not checked, and %s wants a signature for %s: remove it", name, KeysFile, l.path)
			}
		}
	}
	return nil
}

// registry is a [modconfig.Registry] that gives CUE only modules that match
// holos.sum.
//
// CUE does not verify what is in its cache, and other programs can change it.
// So registry reads each file once, hashes what it read, and writes that to a
// new directory for CUE to load.
type registry struct {
	modconfig.Registry
	sum  map[string]entry
	keys keyring
	dir  string

	mu       sync.Mutex
	verified map[module.Version]*content
	refused  map[module.Version]error
}

// content is a module that matches holos.sum.
type content struct {
	loc  module.SourceLoc
	file *modfile.File
}

// Fetch returns the content of a module that matches holos.sum.
func (r *registry) Fetch(ctx context.Context, mv module.Version) (module.SourceLoc, error) {
	c, err := r.verify(ctx, mv)
	if err != nil {
		return module.SourceLoc{}, err
	}
	return c.loc, nil
}

// ModFile returns the module file of a module that matches holos.sum.
func (r *registry) ModFile(ctx context.Context, mv module.Version) (*modfile.File, error) {
	c, err := r.verify(ctx, mv)
	if err != nil {
		return nil, err
	}
	return c.file, nil
}

// refusal returns the errors of the modules that did not verify, or nil.
func (r *registry) refusal() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	mvs := slices.SortedFunc(maps.Keys(r.refused), module.Version.Compare)
	errs := make([]error, 0, len(mvs))
	for _, mv := range mvs {
		errs = append(errs, r.refused[mv])
	}
	return errors.Join(errs...)
}

func (r *registry) verify(ctx context.Context, mv module.Version) (*content, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.verified[mv]; ok {
		return c, nil
	}
	c, err := r.load(ctx, mv)
	if err != nil {
		// CUE stops the other downloads after one fails.
		if !errors.Is(err, context.Canceled) {
			r.refused[mv] = err
		}
		return nil, err
	}
	r.verified[mv] = c
	return c, nil
}

// load reads a module and compares it with holos.sum.
func (r *registry) load(ctx context.Context, mv module.Version) (*content, error) {
	e, ok := r.sum[mv.Path()]
	if !ok || e.module != mv {
		return nil, fmt.Errorf("%s is not in %s: run holos module check", mv, SumFile)
	}
	trusted := func(k key) bool { return k.id == e.key }
	if !slices.ContainsFunc(r.keys.trusted(mv.BasePath()), trusted) {
		return nil, fmt.Errorf("%s was signed by the key %s, which %s does not trust for it", mv, e.key, KeysFile)
	}
	loc, err := r.Registry.Fetch(ctx, mv)
	if err != nil {
		return nil, err
	}
	fsys, err := fs.Sub(loc.FS, loc.Dir)
	if err != nil {
		return nil, err
	}
	files, err := readFiles(fsys)
	if err != nil {
		return nil, fmt.Errorf("could not read %s: %w", mv, err)
	}
	hash, err := hashFiles(files)
	if err != nil {
		return nil, fmt.Errorf("could not hash %s: %w", mv, err)
	}
	if hash != e.content {
		where := "the registry"
		if osfs, ok := loc.FS.(module.OSRootFS); ok {
			where = osfs.OSRoot()
		}
		return nil, fmt.Errorf("%s has changed content: %s has %s, and %s has %s", mv, SumFile, e.content, where, hash)
	}
	file, err := parseModuleFile(files)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(r.dir, filepath.FromSlash(mv.BasePath())+"@"+mv.Version())
	if err := writeFiles(dir, files); err != nil {
		return nil, fmt.Errorf("could not write %s: %w", mv, err)
	}
	return &content{loc: module.SourceLoc{FS: module.OSDirFS(dir), Dir: "."}, file: file}, nil
}

// readFiles reads every file of a module, by its path from the module's root.
func readFiles(fsys fs.FS) (map[string][]byte, error) {
	files := make(map[string][]byte)
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", name)
		}
		files[name], err = fs.ReadFile(fsys, name)
		return err
	})
	return files, err
}

// writeFiles writes the files of a module to the new directory dir.
func writeFiles(dir string, files map[string][]byte) error {
	for name, data := range files {
		name = filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(name, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// hashFiles returns the hash of a module's files, as go.sum has for a Go
// module.
func hashFiles(files map[string][]byte) (string, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	return dirhash.Hash1(names, func(name string) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(files[name])), nil
	})
}

// parseModuleFile parses the file module.cue of a module's files.
func parseModuleFile(files map[string][]byte) (*modfile.File, error) {
	return modfile.Parse(files[moduleFile], moduleFile)
}
