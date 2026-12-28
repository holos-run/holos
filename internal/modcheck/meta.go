package modcheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"cuelang.org/go/mod/modfile"
	"cuelang.org/go/mod/module"
	"golang.org/x/mod/semver"
)

const (
	// packageKey is the field of custom, in the module file of a package that
	// the holospkg converter made, that has the upstream version.
	packageKey = "holos.run/package@v0"
	// metaPackageKey is the field of custom that makes a module a meta-package.
	metaPackageKey = "holos.run/meta-package@v0"
)

// metaPackage is what a meta-package says about the modules it depends on, in
// the custom block of its module file:
//
//	custom: "holos.run/meta-package@v0": components: "packages.holos.run/coredns@v0": {
//		upstream: {min: "1.45.0", before: "1.49.0"}
//		tested: {version: "v0.1.0", digest: "sha256:..."}
//	}
type metaPackage struct {
	// Components has the module path with its major version as the key.
	Components map[string]component `json:"components"`
}

// component is what a meta-package says about one module.
type component struct {
	// Upstream is the range of supported upstream versions.
	Upstream *versionRange `json:"upstream"`
	// Package is the range of supported versions of the package itself, such
	// as for one that has no upstream.
	Package *versionRange `json:"package"`
	// Tested is the version that ran in the meta-package's tests.
	Tested *struct {
		Version string `json:"version"`
		Digest  string `json:"digest"`
	} `json:"tested"`
}

// versionRange has the versions from Min up to but without Before.  A
// pre-release of Before is not in the range.
type versionRange struct {
	Min    string `json:"min"`
	Before string `json:"before"`
}

// parseMetaPackage returns nil when the module is not a meta-package.
func parseMetaPackage(file *modfile.File) (*metaPackage, error) {
	custom, ok := file.Custom[metaPackageKey]
	if !ok {
		return nil, nil
	}
	data, err := json.Marshal(custom)
	if err != nil {
		return nil, err
	}
	meta := &metaPackage{}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields() // A misspelled range would be no range.
	if err := d.Decode(meta); err != nil {
		return nil, fmt.Errorf("bad %s: %w", metaPackageKey, err)
	}
	deps := make(map[string]bool)
	for _, dep := range file.DepVersions() {
		deps[dep.Path()] = true
	}
	for path, c := range meta.Components {
		if !deps[path] {
			return nil, fmt.Errorf("bad %s: %s is not a dependency", metaPackageKey, path)
		}
		for _, r := range []*versionRange{c.Upstream, c.Package} {
			if r != nil && (!semver.IsValid(canonical(r.Min)) || !semver.IsValid(canonical(r.Before))) {
				return nil, fmt.Errorf("bad %s: %s: a range needs the versions min and before", metaPackageKey, path)
			}
		}
		if c.Tested != nil {
			if _, err := module.NewVersion(path, c.Tested.Version); err != nil || !digestRE.MatchString(c.Tested.Digest) {
				return nil, fmt.Errorf("bad %s: %s: tested needs a version and a digest", metaPackageKey, path)
			}
		}
	}
	return meta, nil
}

// inRange returns an error that has the range when a module with the version, and
// the upstream version or "", is outside it.
func (c component) inRange(version, upstream string) error {
	if r := c.Package; r != nil && !r.has(version) {
		return fmt.Errorf("the package versions %v", r)
	}
	if r := c.Upstream; r != nil && !r.has(upstream) {
		return fmt.Errorf("the upstream versions %v, and this one has %q", r, upstream)
	}
	return nil
}

// ranges describes both ranges to a person, or is "" when there is none.
func (c component) ranges() string {
	var s []string
	if c.Package != nil {
		s = append(s, fmt.Sprintf("package %v", c.Package))
	}
	if c.Upstream != nil {
		s = append(s, fmt.Sprintf("upstream %v", c.Upstream))
	}
	return strings.Join(s, ", ")
}

func (r *versionRange) String() string {
	return fmt.Sprintf("from %s to before %s", r.Min, r.Before)
}

func (r *versionRange) has(v string) bool {
	v = canonical(v)
	if !semver.IsValid(v) {
		return false
	}
	release := v[:len(v)-len(semver.Prerelease(v)+semver.Build(v))]
	return semver.Compare(v, canonical(r.Min)) >= 0 && semver.Compare(release, canonical(r.Before)) < 0
}

// upstreamVersion returns the upstream version of a package, or "".
func upstreamVersion(file *modfile.File) string {
	upstream, _ := file.Custom[packageKey]["upstream"].(map[string]any)
	v, _ := upstream["version"].(string)
	return v
}

// canonical returns the version with the v that semver wants and that many
// upstream projects leave out.
func canonical(v string) string {
	if v != "" && v[0] != 'v' {
		return "v" + v
	}
	return v
}
