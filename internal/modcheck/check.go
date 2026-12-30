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

// sharedModule is the path of the module that holds the shape of every package.
// It writes no object by itself, so a site can have two major versions of it
// while its packages move from one to the other.  The path is here and not a
// field of the module file, since any package could set such a field.
const sharedModule = "packages.holos.run/package"

// Result is what [Check] found.
type Result struct {
	// Verified has a line for each module, in the form of holos.sum.
	Verified []string
	// Warnings are findings that do not fail the check.
	Warnings []string
	// Problems are findings that fail the check.
	Problems []string
	// outOfRange are the versions outside a range of a meta-package.  They fail
	// [Check], and [Updater.Update] only warns about them.
	outOfRange []string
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
	site, err := readModuleFile(root)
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
	picked, problems := verifyModules(ctx, resolver, picks, keys, sum)
	res := &Result{Problems: problems}
	res.checkVersions(site, picks, picked)
	res.Problems = append(res.Problems, res.outOfRange...)
	entries := entriesOf(picks, picked)
	for _, e := range entries {
		res.Verified = append(res.Verified, e.String())
	}
	if len(res.Problems) > 0 {
		return res, nil
	}
	return res, writeSum(root, entries)
}

// verifyModules verifies each module.  It returns the good ones by their path,
// and a problem for each other one.
func verifyModules(ctx context.Context, resolver *modconfig.Resolver, mvs []module.Version, keys keyring, sum map[string]entry) (map[string]*verifiedModule, []string) {
	modules := make([]*verifiedModule, len(mvs))
	errs := make([]error, len(mvs))
	var eg errgroup.Group
	eg.SetLimit(8)
	for i, mv := range mvs {
		eg.Go(func() error {
			modules[i], errs[i] = verifyModule(ctx, resolver, mv, keys.trusted(mv.BasePath()), sum[mv.Path()])
			return nil
		})
	}
	_ = eg.Wait()

	picked := make(map[string]*verifiedModule)
	var problems []string
	for i, mv := range mvs {
		if errs[i] != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", mv, errs[i]))
			continue
		}
		picked[mv.Path()] = modules[i]
	}
	return picked, problems
}

// entriesOf returns the lines of holos.sum for the verified modules, in the
// order of mvs.
func entriesOf(mvs []module.Version, picked map[string]*verifiedModule) []entry {
	var entries []entry
	for _, mv := range mvs {
		if m, ok := picked[mv.Path()]; ok {
			entries = append(entries, m.entry)
		}
	}
	return entries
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

	majors := make(map[string]module.Version) // without sharedModule
	for _, mv := range picks {
		if mv.BasePath() == sharedModule {
			continue
		}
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
			if err := c.inRange(mv.Version(), upstreamVersion(m.file)); err != nil {
				res.outOfRange = append(res.outOfRange, fmt.Sprintf("%s: %s supports %v", mv, path, err))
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
