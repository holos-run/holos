package modcheck

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"cuelabs.dev/go/oci/ociregistry/ocimem"
	"cuelabs.dev/go/oci/ociregistry/ociserver"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/format"
	"cuelang.org/go/cue/parser"
	"cuelang.org/go/mod/modcache"
	"cuelang.org/go/mod/modconfig"
	"cuelang.org/go/mod/modfile"
	"cuelang.org/go/mod/modregistry"
	"cuelang.org/go/mod/module"
	"cuelang.org/go/mod/modzip"
	"golang.org/x/mod/semver"
)

// Updater raises components of a meta-package and tests the result in a site.
type Updater struct {
	// Root is the directory of the meta-package.
	Root string
	// Site is the directory of a site that uses the meta-package, directly or
	// through another one.  Update works on a copy of it.
	Site string
	// Test is the program that tests a render, as a path from the site's root.
	// It gets the directory of the render as its argument.
	Test string
	// Holos is the path of the holos program.
	Holos string
	// Stdout and Stderr get the output of the test and the progress.
	Stdout, Stderr io.Writer

	tmp string // a directory for the copies, which Update removes
}

// Update raises each component, which is a name as [Why] takes it, with
// @<version> for another version than the newest.  It writes the versions and
// digests to the module file of the meta-package once the test passed, and
// changes nothing before.
//
// The site picks up the changed meta-package as a candidate version, from a
// registry that only this process serves.  Everything else has to have a
// signature that the site's holos.keys trusts, so that the digests that Update
// writes are those of signed modules.
func (u *Updater) Update(ctx context.Context, components []string) (err error) {
	name := filepath.Join(u.Root, moduleFile)
	before, err := u.readPackage()
	if err != nil {
		return err
	}
	file, err := modfile.Parse(before[moduleFile], name)
	if err != nil {
		return err
	}
	meta, err := parseMetaPackage(file)
	if err != nil {
		return err
	}
	if meta == nil {
		return fmt.Errorf("%s is not a meta-package: in a site, raise a version with cue mod get", file.QualifiedModule())
	}
	if _, err := os.Stat(filepath.Join(u.Site, u.Test)); err != nil {
		return fmt.Errorf("could not find the test of the site: %w", err)
	}
	keys, err := readKeys(u.Site)
	if err != nil {
		return err
	}
	if err := checkLocal(u.Site, keys); err != nil {
		return err
	}
	sum, err := readSum(u.Site)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	resolver, err := modconfig.NewResolver(&modconfig.Config{ClientType: "holos"})
	if err != nil {
		return err
	}
	targets, err := u.targets(ctx, modregistry.NewClientWithResolver(resolver), file, meta, components)
	if err != nil || len(targets) == 0 {
		return err
	}

	if u.tmp, err = os.MkdirTemp("", "holos.module.update"); err != nil {
		return err
	}
	defer func() {
		// CUE makes its cache read-only.
		err = errors.Join(err, modcache.RemoveAll(u.tmp))
	}()

	after, deps, err := u.raise(ctx, resolver, keys, sum, file, meta, before, targets)
	if err != nil {
		return err
	}
	outOfRange, err := u.test(ctx, keys, sum, file, deps)
	if err != nil {
		return err
	}

	now, err := u.readPackage()
	if err != nil {
		return err
	}
	if !maps.EqualFunc(before, now, bytes.Equal) {
		return errors.New("the test passed, but the meta-package changed meanwhile: run the update again")
	}
	if err := os.WriteFile(name, after, 0o666); err != nil {
		return err
	}
	fmt.Fprintf(u.Stdout, "wrote the tested versions to %s\n", name)
	for _, line := range outOfRange {
		fmt.Fprintln(u.Stderr, "warning:", line)
	}
	if len(outOfRange) > 0 {
		fmt.Fprintln(u.Stderr, "holos module check fails until these ranges are wider")
	}
	return nil
}

// readPackage reads the files of the meta-package, by path.
func (u *Updater) readPackage() (map[string][]byte, error) {
	files, err := readFiles(os.DirFS(u.Root))
	maps.DeleteFunc(files, func(name string, _ []byte) bool { return strings.HasPrefix(name, ".git/") })
	return files, err
}

// targets returns the version to raise each component to.  It leaves out a
// component whose newest version is tested already.
func (u *Updater) targets(ctx context.Context, client *modregistry.Client, file *modfile.File, meta *metaPackage, components []string) ([]module.Version, error) {
	var targets []module.Version
	for _, arg := range components {
		name, version := arg, ""
		if i := strings.LastIndex(arg, "@"); i >= 0 && semver.Canonical(arg[i+1:]) == arg[i+1:] {
			name, version = arg[:i], arg[i+1:]
		}
		old, err := findDependency(file, name)
		if err != nil {
			return nil, err
		}
		if version == "" {
			newer, err := newerReleases(ctx, client, old)
			if err != nil {
				return nil, err
			}
			version = old.Version()
			if len(newer) > 0 {
				version = newer[len(newer)-1]
			} else if t := meta.Components[old.Path()].Tested; t != nil && t.Version == version {
				fmt.Fprintf(u.Stdout, "%s is the newest version, and it is tested\n", old)
				continue
			}
		}
		target, err := module.NewVersion(old.Path(), version)
		if err != nil {
			return nil, err
		}
		if semver.Compare(version, old.Version()) < 0 {
			return nil, fmt.Errorf("%s is older than %s", target, old.Version())
		}
		targets = append(targets, target)
	}
	return targets, nil
}

// raise makes a copy of the meta-package with the new versions, and returns its
// module file and its dependencies.
func (u *Updater) raise(ctx context.Context, resolver *modconfig.Resolver, keys keyring, sum map[string]entry, file *modfile.File, meta *metaPackage, before map[string][]byte, targets []module.Version) ([]byte, map[string]*verifiedModule, error) {
	dir := u.packageDir()
	if err := writeFiles(dir, before); err != nil {
		return nil, nil, err
	}
	// CUE raises what the new versions need too.
	args := []string{"cue", "mod", "get"}
	for _, mv := range targets {
		args = append(args, mv.String())
	}
	if err := u.run(ctx, dir, nil, u.Holos, args...); err != nil {
		return nil, nil, err
	}
	if err := u.run(ctx, dir, nil, u.Holos, "cue", "mod", "tidy"); err != nil {
		return nil, nil, err
	}
	raised, err := readModuleFile(dir)
	if err != nil {
		return nil, nil, err
	}
	picks := raised.DepVersions()
	oldVersions := make(map[string]string)
	for _, old := range file.DepVersions() {
		oldVersions[old.Path()] = old.Version()
		if !slices.ContainsFunc(picks, func(mv module.Version) bool { return mv.Path() == old.Path() }) {
			return nil, nil, fmt.Errorf("nothing in %s needs %s any more: remove it from %s first", file.QualifiedModule(), old.Path(), moduleFile)
		}
	}
	deps, problems := verifyModules(ctx, resolver, picks, keys, sum)
	if len(problems) > 0 {
		return nil, nil, errors.New(strings.Join(problems, "\n"))
	}
	entries := entriesOf(picks, deps)
	for _, e := range entries {
		// A released version never changes, also when the new content is signed.
		if t := meta.Components[e.module.Path()].Tested; t != nil && t.Version == e.module.Version() && t.Digest != e.digest {
			return nil, nil, fmt.Errorf("%s: it was tested with the digest %s, and the registry has %s", e.module, t.Digest, e.digest)
		}
		if old := cmp.Or(oldVersions[e.module.Path()], "none"); old != e.module.Version() {
			fmt.Fprintf(u.Stdout, "%s: %s -> %s\n", e.module.Path(), old, e.module.Version())
		}
	}
	// CUE wrote the file in its own layout, without the comments.  So change
	// the versions in what the person wrote.
	after, err := setTested(before[moduleFile], entries)
	if err != nil {
		return nil, nil, err
	}
	return after, deps, os.WriteFile(filepath.Join(dir, moduleFile), after, 0o666)
}

// test renders the site with the changed meta-package and tests the render.  It
// returns the versions that are outside a range.
func (u *Updater) test(ctx context.Context, keys keyring, sum map[string]entry, file *modfile.File, deps map[string]*verifiedModule) (outOfRange []string, err error) {
	site, err := readModuleFile(u.Site)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(site.DepVersions(), func(mv module.Version) bool { return mv.Path() == file.QualifiedModule() })
	if i < 0 {
		return nil, fmt.Errorf("the site %s does not use %s", u.Site, file.QualifiedModule())
	}
	version, err := candidateVersion(site.DepVersions()[i])
	if err != nil {
		return nil, err
	}
	candidate, env, stop, err := u.serve(ctx, version, keys, deps)
	if err != nil {
		return nil, err
	}
	defer stop()

	dir := filepath.Join(u.tmp, "site")
	if err := copyDir(dir, u.Site); err != nil {
		return nil, err
	}
	if err := u.run(ctx, dir, env, u.Holos, "cue", "mod", "get", version.String()); err != nil {
		return nil, err
	}
	if err := u.run(ctx, dir, env, u.Holos, "cue", "mod", "tidy"); err != nil {
		return nil, err
	}
	outOfRange, err = checkCandidate(ctx, dir, env, keys, sum, candidate, deps)
	if err != nil {
		return nil, err
	}
	for _, line := range outOfRange {
		fmt.Fprintln(u.Stderr, "warning:", line)
	}

	// The render refuses what is not in holos.sum, and the same object from two
	// components.
	render := filepath.Join(u.tmp, "deploy")
	if err := u.run(ctx, dir, env, u.Holos, "render", "platform", "--write-to", render); err != nil {
		return nil, err
	}
	return outOfRange, u.run(ctx, dir, nil, filepath.Join(dir, u.Test), render)
}

// checkCandidate checks the site in dir as [Check] does and writes its
// holos.sum.  Nobody signed the candidate yet, so it takes that from its caller.
func checkCandidate(ctx context.Context, dir string, env []string, keys keyring, sum map[string]entry, candidate *verifiedModule, deps map[string]*verifiedModule) (outOfRange []string, err error) {
	site, err := readModuleFile(dir)
	if err != nil {
		return nil, err
	}
	resolver, err := modconfig.NewResolver(&modconfig.Config{ClientType: "holos", Env: env})
	if err != nil {
		return nil, err
	}
	picks := site.DepVersions()
	i := slices.Index(picks, candidate.entry.module)
	if i < 0 {
		return nil, fmt.Errorf("the site does not use the candidate %s", candidate.entry.module)
	}
	picked, problems := verifyModules(ctx, resolver, slices.Delete(slices.Clone(picks), i, i+1), keys, sum)
	picked[candidate.entry.module.Path()] = candidate

	res := &Result{Problems: problems}
	res.checkVersions(site, picks, picked)
	// A site can pick a higher version than the meta-package asks for, and then
	// the test says nothing about the one that Update would write.
	for _, mv := range candidate.file.DepVersions() {
		if m, ok := picked[mv.Path()]; !ok {
			res.Problems = append(res.Problems, fmt.Sprintf("the site does not use %s, so its test does not cover it", mv))
		} else if m.entry != deps[mv.Path()].entry {
			res.Problems = append(res.Problems, fmt.Sprintf("the site uses %s, so its test does not cover %s", m.entry.module, mv))
		}
	}
	if len(res.Problems) > 0 {
		return nil, errors.New(strings.Join(res.Problems, "\n"))
	}
	return res.outOfRange, writeSum(dir, entriesOf(picks, picked))
}

// serve serves the changed meta-package with the version from a registry on this
// computer, until the caller calls stop.  The environment is for the programs
// that use it.
func (u *Updater) serve(ctx context.Context, mv module.Version, keys keyring, deps map[string]*verifiedModule) (candidate *verifiedModule, env []string, stop func(), err error) {
	trusted := keys.trusted(mv.BasePath())
	if len(trusted) == 0 {
		return nil, nil, nil, fmt.Errorf("%s of the site has no key for %s", KeysFile, mv.BasePath())
	}
	registries := strings.TrimPrefix(os.Getenv("CUE_REGISTRY"), "simple:")
	if strings.HasPrefix(registries, "file:") || strings.HasPrefix(registries, "inline:") {
		return nil, nil, nil, errors.New("CUE_REGISTRY has a configuration file: give the registries in the variable itself")
	}
	// An entry of CUE_REGISTRY covers the paths below it too.
	for _, m := range deps {
		if strings.HasPrefix(m.entry.module.BasePath(), mv.BasePath()+"/") {
			return nil, nil, nil, fmt.Errorf("the path of %s is below the one of the meta-package, which update can't test", m.entry.module)
		}
	}
	entries := slices.DeleteFunc(strings.Split(registries, ","), func(s string) bool {
		return s == "" || strings.HasPrefix(s, mv.BasePath()+"=")
	})

	var zip bytes.Buffer
	if err := modzip.CreateFromDir(&zip, mv, u.packageDir()); err != nil {
		return nil, nil, nil, err
	}
	mem := ocimem.New()
	client := modregistry.NewClient(mem)
	if err := client.PutModule(ctx, mv, bytes.NewReader(zip.Bytes()), int64(zip.Len())); err != nil {
		return nil, nil, nil, err
	}
	m, err := client.GetModule(ctx, mv)
	if err != nil {
		return nil, nil, nil, err
	}
	files, err := unzip(mv, zip.Bytes())
	if err != nil {
		return nil, nil, nil, err
	}
	hash, err := hashFiles(files)
	if err != nil {
		return nil, nil, nil, err
	}
	file, err := parseModuleFile(files)
	if err != nil {
		return nil, nil, nil, err
	}
	// holos.sum needs the id of a key that the site trusts.
	candidate = &verifiedModule{
		entry: entry{module: mv, digest: string(m.ManifestDigest()), content: hash, key: trusted[0].id},
		file:  file,
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, nil, err
	}
	srv := &http.Server{Handler: ociserver.New(mem, nil)}
	go func() { _ = srv.Serve(l) }() // It returns when stop closes it.
	entries = append(entries, fmt.Sprintf("%s=%s+insecure", mv.BasePath(), l.Addr()))
	env = append(os.Environ(),
		"CUE_REGISTRY="+strings.Join(entries, ","),
		// The candidate must not stay in the user's cache.
		"CUE_CACHE_DIR="+filepath.Join(u.tmp, "cache"),
	)
	return candidate, env, func() { _ = srv.Close() }, nil
}

func (u *Updater) packageDir() string {
	return filepath.Join(u.tmp, "package")
}

// run runs a program in dir and shows its output.
func (u *Updater) run(ctx context.Context, dir string, env []string, program string, args ...string) error {
	line := strings.Join(append([]string{filepath.Base(program)}, args...), " ")
	fmt.Fprintln(u.Stderr, "running", line)
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = u.Stdout
	cmd.Stderr = u.Stderr
	// Let the test remove what it made.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("could not run %s: %w", line, err)
	}
	return nil
}

// candidateVersion returns a pre-release of the patch version after the one that
// the site has, so that CUE picks it and most ranges have it.
func candidateVersion(mv module.Version) (module.Version, error) {
	v := semver.Canonical(mv.Version())
	v = strings.TrimSuffix(v, semver.Prerelease(v))
	i := strings.LastIndex(v, ".") + 1
	patch, err := strconv.Atoi(v[i:])
	if err != nil {
		return module.Version{}, err
	}
	return module.NewVersion(mv.Path(), fmt.Sprintf("%s%d-0.update", v[:i], patch+1))
}

// setTested returns the module file of a meta-package with the version and the
// digest of each entry, as its dependency and as what was tested.
func setTested(data []byte, entries []entry) ([]byte, error) {
	f, err := parser.ParseFile(moduleFile, data, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	// Replace the strings in the text, since a formatter of another version than
	// the person's changes other lines too.  Only a new field needs it.
	type edit struct {
		start, end int
		text       string
	}
	var edits []edit
	added := false
	set := func(value string, path ...string) {
		if lit := findString(f.Decls, path...); lit != nil {
			edits = append(edits, edit{lit.Pos().Offset(), lit.End().Offset(), strconv.Quote(value)})
			lit.Value = strconv.Quote(value)
			return
		}
		added = true
		f.Decls = addString(f.Decls, value, path...)
	}
	for _, e := range entries {
		mpath := e.module.Path()
		set(e.module.Version(), "deps", mpath, "v")
		set(e.module.Version(), "custom", metaPackageKey, "components", mpath, "tested", "version")
		set(e.digest, "custom", metaPackageKey, "components", mpath, "tested", "digest")
	}
	after := slices.Clone(data)
	if added {
		if after, err = format.Node(f); err != nil {
			return nil, err
		}
	} else {
		slices.SortFunc(edits, func(a, b edit) int { return b.start - a.start })
		for _, e := range edits {
			after = slices.Replace(after, e.start, e.end, []byte(e.text)...)
		}
	}

	// Make sure that the file says what was meant.
	file, err := modfile.Parse(after, moduleFile)
	if err != nil {
		return nil, err
	}
	meta, err := parseMetaPackage(file)
	if err != nil {
		return nil, err
	}
	deps := file.DepVersions()
	for _, e := range entries {
		t := meta.Components[e.module.Path()].Tested
		if !slices.Contains(deps, e.module) || t == nil || t.Version != e.module.Version() || t.Digest != e.digest {
			return nil, fmt.Errorf("could not write %s to %s", e.module, moduleFile)
		}
	}
	return after, nil
}

// findString returns the string at the path, or nil.
func findString(decls []ast.Decl, path ...string) *ast.BasicLit {
	for _, decl := range decls {
		f, ok := decl.(*ast.Field)
		if !ok || labelOf(f) != path[0] {
			continue
		}
		switch v := f.Value.(type) {
		case *ast.BasicLit:
			if len(path) == 1 {
				return v
			}
		case *ast.StructLit:
			if len(path) > 1 {
				if lit := findString(v.Elts, path[1:]...); lit != nil {
					return lit
				}
			}
		}
	}
	return nil
}

// addString adds the string at the path, in the structs that are there.
func addString(decls []ast.Decl, value string, path ...string) []ast.Decl {
	label := ast.NewStringLabel(path[0])
	if len(path) == 1 {
		return append(decls, &ast.Field{Label: label, Value: ast.NewString(value)})
	}
	for _, decl := range decls {
		if f, ok := decl.(*ast.Field); ok && labelOf(f) == path[0] {
			if s, ok := f.Value.(*ast.StructLit); ok {
				s.Elts = addString(s.Elts, value, path[1:]...)
				return decls
			}
		}
	}
	return append(decls, &ast.Field{Label: label, Value: &ast.StructLit{Elts: addString(nil, value, path[1:]...)}})
}

func labelOf(f *ast.Field) string {
	name, _, _ := ast.LabelName(f.Label)
	return name
}

// copyDir copies the directory src to dst, without its Git repository.
func copyDir(dst, src string) error {
	if err := os.MkdirAll(dst, 0o777); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == ".git" {
			continue
		}
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		info, err := os.Stat(from)
		if errors.Is(err, fs.ErrNotExist) {
			continue // a symlink to nowhere
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			err = os.CopyFS(to, os.DirFS(from))
		} else {
			err = copyFile(to, from, info.Mode().Perm())
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func copyFile(dst, src string, perm fs.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, perm)
}
