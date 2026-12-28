package modcheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelang.org/go/mod/modconfig"
	"cuelang.org/go/mod/modfile"
	"cuelang.org/go/mod/module"
	"cuelang.org/go/mod/modzip"
	"golang.org/x/mod/semver"
	"golang.org/x/sync/errgroup"
)

// Result is what [Check] found.
type Result struct {
	// Verified has a line for each module, in the form of holos.sum.
	Verified []string
	// Warnings are findings that do not fail the check.
	Warnings []string
	// Problems are findings that fail the check.
	Problems []string
}

// verifiedModule is a module whose signature and content were verified.
type verifiedModule struct {
	entry entry
	file  *modfile.File
}

// Check verifies the modules that the module at root depends on, and writes
// the file holos.sum when it finds no problem.  It never picks a version: CUE
// uses the versions in cue.mod/module.cue, and a module that this file does not
// list has no line in holos.sum either, so that the loader refuses it.
func Check(ctx context.Context, root string) (*Result, error) {
	keys, err := readKeys(root)
	if err != nil {
		return nil, err
	}
	if err := checkLocal(root, keys); err != nil {
		return nil, err
	}
	name := filepath.Join(root, moduleFile)
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	site, err := modfile.Parse(data, name)
	if err != nil {
		return nil, err
	}
	sum, err := readSum(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	resolver, err := modconfig.NewResolver(&modconfig.Config{ClientType: "holos"})
	if err != nil {
		return nil, err
	}

	picks := site.DepVersions()
	modules := make([]*verifiedModule, len(picks))
	problems := make([]string, len(picks))
	var eg errgroup.Group
	eg.SetLimit(8)
	for i, mv := range picks {
		eg.Go(func() error {
			m, err := verifyModule(ctx, resolver, mv, keys.trusted(mv.BasePath()), sum[mv.Path()])
			if err != nil {
				problems[i] = fmt.Sprintf("%s: %v", mv, err)
			}
			modules[i] = m
			return nil
		})
	}
	_ = eg.Wait()

	res := &Result{}
	picked := make(map[string]*verifiedModule)
	var entries []entry
	for i, m := range modules {
		if m == nil {
			res.Problems = append(res.Problems, problems[i])
			continue
		}
		picked[m.entry.module.Path()] = m
		entries = append(entries, m.entry)
		res.Verified = append(res.Verified, m.entry.String())
	}
	res.checkVersions(site, picks, picked)
	if len(res.Problems) > 0 {
		return res, nil
	}
	return res, writeSum(root, entries)
}

// verifyModule gets the module from the registry and verifies it.  Old is the
// module's entry in holos.sum, or zero.
func verifyModule(ctx context.Context, resolver *modconfig.Resolver, mv module.Version, keys []key, old entry) (*verifiedModule, error) {
	if len(keys) == 0 {
		return nil, fmt.Errorf("%s has no key for it", KeysFile)
	}
	loc, err := resolver.ResolveToRegistry(mv.BasePath(), mv.Version())
	if err != nil {
		return nil, err
	}
	r, err := loc.Registry.GetTag(ctx, loc.Repository, loc.Tag)
	if err != nil {
		return nil, fmt.Errorf("could not get it from %s/%s: %w", loc.Host, loc.Repository, err)
	}
	manifest, err := readAll(r, maxMetadata)
	if err != nil {
		return nil, err
	}
	digest := digestOf(manifest)
	if old.module == mv && old.digest != string(digest) {
		return nil, fmt.Errorf("the registry has the digest %s, and %s has %s", digest, SumFile, old.digest)
	}
	k, err := verifySignature(ctx, loc, digest, mv, keys)
	if err != nil {
		return nil, err
	}

	// The signature covers the manifest, and the manifest has the digest of the
	// zip file.
	var m ociregistry.Manifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		return nil, err
	}
	if len(m.Layers) != 2 || m.Layers[0].MediaType != "application/zip" {
		return nil, fmt.Errorf("%s is not a CUE module", digest)
	}
	zip, err := getBlob(ctx, loc, m.Layers[0].Digest, modzip.MaxZipFile)
	if err != nil {
		return nil, err
	}
	files, err := unzip(mv, zip)
	if err != nil {
		return nil, err
	}
	hash, err := hashFiles(files)
	if err != nil {
		return nil, err
	}
	if old.module == mv && old.content != hash {
		return nil, fmt.Errorf("the registry has the content %s, and %s has %s", hash, SumFile, old.content)
	}
	file, err := parseModuleFile(files)
	if err != nil {
		return nil, err
	}
	return &verifiedModule{
		entry: entry{module: mv, digest: string(digest), content: hash, key: k.id},
		file:  file,
	}, nil
}

// unzip returns the files of a module's zip file, as CUE extracts them.
func unzip(mv module.Version, zip []byte) (map[string][]byte, error) {
	tmp, err := os.MkdirTemp("", "holos.modules")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	name, dir := filepath.Join(tmp, "module.zip"), filepath.Join(tmp, "module")
	if err := os.WriteFile(name, zip, 0o600); err != nil {
		return nil, err
	}
	if err := modzip.Unzip(dir, mv, name); err != nil {
		return nil, err
	}
	return readFiles(os.DirFS(dir))
}

// checkVersions compares the picked versions with what the modules say about
// them.  It reads only verified modules, and the site's own module file.
func (res *Result) checkVersions(site *modfile.File, picks []module.Version, picked map[string]*verifiedModule) {
	problemf := func(format string, a ...any) {
		res.Problems = append(res.Problems, fmt.Sprintf(format, a...))
	}

	majors := make(map[string]module.Version)
	for _, mv := range picks {
		if other, ok := majors[mv.BasePath()]; ok {
			problemf("%s: two major versions, %s and %s", mv.BasePath(), other.Version(), mv.Version())
		}
		majors[mv.BasePath()] = mv
	}

	// CUE uses the versions of the site's module file and does not see that one
	// is below what a dependency asks for.
	files := map[string]*modfile.File{site.QualifiedModule(): site}
	for path, m := range picked {
		files[path] = m.file
	}
	metas := make(map[string]*metaPackage)
	below := make(map[string]bool) // the modules that a meta-package depends on
	for _, path := range slices.Sorted(maps.Keys(files)) {
		for _, dep := range files[path].DepVersions() {
			// Tidy leaves out a module that nothing imports, but one that the
			// site has with another major version is a second one.
			if mv, ok := majors[dep.BasePath()]; ok && mv.Path() != dep.Path() {
				if _, ok := picked[dep.Path()]; !ok {
					problemf("%s: two major versions, since %s asks for %s", mv, path, dep)
				}
			}
			if m, ok := picked[dep.Path()]; ok && semver.Compare(m.entry.module.Version(), dep.Version()) < 0 {
				problemf("%s: %s asks for %s or later: run cue mod tidy", m.entry.module, path, dep.Version())
			}
		}
		meta, err := parseMetaPackage(files[path])
		if err != nil {
			problemf("%s: %v", path, err)
			continue
		}
		if meta == nil {
			continue
		}
		metas[path] = meta
		for _, dep := range files[path].DepVersions() {
			below[dep.Path()] = true
		}
	}

	for _, path := range slices.Sorted(maps.Keys(metas)) {
		meta := metas[path]
		// The top meta-package is the one that tested the whole set.  In its
		// own release every version has to be one that it tested.
		release := path == site.QualifiedModule()
		top := release || !below[path]
		for _, dep := range files[path].DepVersions() {
			m, ok := picked[dep.Path()]
			if !ok {
				continue // The problem is there already, or nothing imports it.
			}
			mv, c := m.entry.module, meta.Components[dep.Path()]
			if err := c.inRange(m); err != nil {
				problemf("%s: %s supports %v", mv, path, err)
				continue
			}
			tested := c.Tested != nil && c.Tested.Version == mv.Version()
			switch {
			case tested && c.Tested.Digest != m.entry.digest:
				problemf("%s: %s tested it with the digest %s, and this one has %s", mv, path, c.Tested.Digest, m.entry.digest)
			case tested || !top:
			case release:
				problemf("%s: %s did not test this version", mv, path)
			default:
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %s did not test this version", mv, path))
			}
		}
	}
}
