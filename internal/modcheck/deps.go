package modcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"cuelang.org/go/mod/modconfig"
	"cuelang.org/go/mod/modfile"
	"cuelang.org/go/mod/modregistry"
	"cuelang.org/go/mod/module"
	"golang.org/x/mod/semver"
	"golang.org/x/sync/errgroup"
)

// Newer is a newer version of a module that the site or meta-package depends on.
type Newer struct {
	// Current is the version that cue.mod/module.cue has.
	Current module.Version
	// CurrentUpstream is the upstream version that the package holds, or "".
	CurrentUpstream string
	// Version is the newer version.
	Version string
	// Upstream is the upstream version that the newer one holds, or "".
	Upstream string
	// Ranged is true when a meta-package states a range for the module.
	Ranged bool
	// Outside has the meta-packages whose range the newer version is outside of.
	Outside []string
}

// Request is what one module asks of another one.
type Request struct {
	// By is the module that asks.  It has no version when it is the module at
	// the root.
	By string
	// Min is the lowest version that it accepts.
	Min string
	// Range is what a meta-package supports, or "".
	Range string
	// Tested is the version that a meta-package tested, or "".
	Tested string
}

// dependencies has the module at a root and the modules that it depends on.
type dependencies struct {
	site   *modfile.File
	client *modregistry.Client
	// files are the module files of the modules that site depends on, by module
	// path with the major version.
	files map[string]*modfile.File
}

// readModuleFile reads the module file of the module at root.
func readModuleFile(root string) (*modfile.File, error) {
	name := filepath.Join(root, moduleFile)
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return modfile.Parse(data, name)
}

// loadDependencies gets the module file of each module that the one at root
// depends on.  It verifies nothing: what it returns is only shown to a person.
func loadDependencies(ctx context.Context, root string) (*dependencies, error) {
	site, err := readModuleFile(root)
	if err != nil {
		return nil, err
	}
	resolver, err := modconfig.NewResolver(&modconfig.Config{ClientType: "holos"})
	if err != nil {
		return nil, err
	}
	d := &dependencies{
		site:   site,
		client: modregistry.NewClientWithResolver(resolver),
		files:  make(map[string]*modfile.File),
	}
	picks := site.DepVersions()
	files, err := d.moduleFiles(ctx, picks)
	if err != nil {
		return nil, err
	}
	for i, mv := range picks {
		d.files[mv.Path()] = files[i]
	}
	return d, nil
}

// moduleFiles gets the module file of each module from its registry.
func (d *dependencies) moduleFiles(ctx context.Context, mvs []module.Version) ([]*modfile.File, error) {
	files := make([]*modfile.File, len(mvs))
	eg, ctx := errgroup.WithContext(ctx)
	eg.SetLimit(8)
	for i, mv := range mvs {
		eg.Go(func() error {
			m, err := d.client.GetModule(ctx, mv)
			if err != nil {
				return fmt.Errorf("could not get %s: %w", mv, err)
			}
			data, err := m.ModuleFile(ctx)
			if err != nil {
				return fmt.Errorf("could not get the module file of %s: %w", mv, err)
			}
			files[i], err = modfile.Parse(data, mv.String()+"/"+moduleFile)
			return err
		})
	}
	return files, eg.Wait()
}

// modules returns the module at the root and the modules it depends on, each
// with its name for a person.
func (d *dependencies) modules(yield func(name string, file *modfile.File) bool) {
	if !yield(d.site.QualifiedModule(), d.site) {
		return
	}
	for _, mv := range d.site.DepVersions() {
		if !yield(mv.String(), d.files[mv.Path()]) {
			return
		}
	}
}

// Outdated returns the newer versions of each module that the module at root
// depends on, the oldest first.  It leaves out pre-releases and other major
// versions.
func Outdated(ctx context.Context, root string) ([]Newer, error) {
	d, err := loadDependencies(ctx, root)
	if err != nil {
		return nil, err
	}
	metas := make(map[string]*metaPackage)
	var names []string
	for name, file := range d.modules {
		meta, err := parseMetaPackage(file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if meta != nil {
			metas[name] = meta
			names = append(names, name)
		}
	}

	picks := d.site.DepVersions()
	versions := make([][]string, len(picks))
	eg, egCtx := errgroup.WithContext(ctx)
	eg.SetLimit(8)
	for i, mv := range picks {
		eg.Go(func() (err error) {
			versions[i], err = newerReleases(egCtx, d.client, mv)
			return err
		})
	}
	if err := eg.Wait(); err != nil {
		return nil, err
	}

	var newer []Newer
	var mvs []module.Version
	for i, mv := range picks {
		for _, v := range versions[i] {
			next, err := module.NewVersion(mv.Path(), v)
			if err != nil {
				return nil, err
			}
			mvs = append(mvs, next)
			newer = append(newer, Newer{Current: mv, CurrentUpstream: upstreamVersion(d.files[mv.Path()]), Version: v})
		}
	}
	files, err := d.moduleFiles(ctx, mvs)
	if err != nil {
		return nil, err
	}
	for i := range newer {
		n := &newer[i]
		n.Upstream = upstreamVersion(files[i])
		for _, name := range names {
			c := metas[name].Components[n.Current.Path()]
			n.Ranged = n.Ranged || c.Upstream != nil || c.Package != nil
			if c.inRange(n.Version, n.Upstream) != nil {
				n.Outside = append(n.Outside, name)
			}
		}
	}
	return newer, nil
}

// newerReleases returns the versions of the module that are newer than mv and no
// pre-releases, the oldest first.
func newerReleases(ctx context.Context, client *modregistry.Client, mv module.Version) ([]string, error) {
	all, err := client.ModuleVersions(ctx, mv.Path())
	if err != nil {
		return nil, fmt.Errorf("could not list the versions of %s: %w", mv.Path(), err)
	}
	var newer []string
	for _, v := range all {
		if semver.Prerelease(v) == "" && semver.Compare(v, mv.Version()) > 0 {
			newer = append(newer, v)
		}
	}
	return newer, nil
}

// Why returns the version of a component that the module at root uses, and what
// each module asks of it.  The component is a module path, or its last element.
func Why(ctx context.Context, root, name string) (module.Version, []Request, error) {
	site, err := readModuleFile(root)
	if err != nil {
		return module.Version{}, nil, err
	}
	picked, err := findDependency(site, name)
	if err != nil {
		return module.Version{}, nil, err
	}
	d, err := loadDependencies(ctx, root)
	if err != nil {
		return module.Version{}, nil, err
	}
	var requests []Request
	for by, file := range d.modules {
		meta, err := parseMetaPackage(file)
		if err != nil {
			return module.Version{}, nil, fmt.Errorf("%s: %w", by, err)
		}
		if meta == nil && file == d.site {
			continue // A site lists every module, whoever asks for it.
		}
		for _, dep := range file.DepVersions() {
			if dep.Path() != picked.Path() {
				continue
			}
			r := Request{By: by, Min: dep.Version()}
			if meta != nil {
				c := meta.Components[dep.Path()]
				r.Range = c.ranges()
				if c.Tested != nil {
					r.Tested = c.Tested.Version
				}
			}
			requests = append(requests, r)
		}
	}
	return picked, requests, nil
}

// findDependency returns the module that file depends on by its path, with or
// without the major version, or by the last element of the path.
func findDependency(file *modfile.File, name string) (module.Version, error) {
	var found []string
	var dep module.Version
	for _, mv := range file.DepVersions() {
		switch name {
		case mv.Path():
			return mv, nil
		case mv.BasePath(), path.Base(mv.BasePath()):
			dep = mv
			found = append(found, mv.Path())
		}
	}
	switch len(found) {
	case 0:
		return dep, fmt.Errorf("%s does not depend on %s", file.QualifiedModule(), name)
	case 1:
		return dep, nil
	}
	return dep, errors.New(name + " can be any of " + strings.Join(found, ", ") + ": give the module path")
}
