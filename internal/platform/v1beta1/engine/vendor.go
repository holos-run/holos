package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	core "github.com/holos-run/holos/api/core/v1beta1"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/errors"
	platform "github.com/holos-run/holos/internal/platform/v1beta1"
)

// ChartCacheDir returns the chart cache shared by every platform of the user,
// holos/charts under [os.UserCacheDir], which honors XDG_CACHE_HOME.  Each
// shared vendor task pulls into the subdirectory named by the full SHA-256 of
// its dedup key, so repeated renders reuse pulled charts (rendering.md R6).
// The cache is outside the platform repository, so a render leaves no
// untracked cache files in it.
func ChartCacheDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", errors.Format("could not find the user cache directory for the chart cache: %w", err)
	}
	return filepath.Join(dir, "holos", "charts"), nil
}

// vendorKey is the dedup key of a chart pull: (repository.url, chart.name,
// chart.version).  It leaves out the credentials: chart identity is content,
// not access (rendering.md step 3).
type vendorKey struct {
	url, name, version string
}

func (k vendorKey) digest() string {
	sum := sha256.Sum256([]byte(k.url + "\n" + k.name + "\n" + k.version))
	return hex.EncodeToString(sum[:])
}

// vendor is one shared vendor task: the chart it pulls, the Helm tasks, by
// canonical ID, that read it, and the component vendor directories it copies
// the chart into.
type vendor struct {
	key   vendorKey
	chart core.Chart
	// auth is the repository auth every Helm task sharing the key declared,
	// and owner the first of them, for the conflict error.
	auth  core.Auth
	owner string
	users []string
	// dests holds each consuming component's vendor/<version>/<chart>
	// directory, once each, since two component keys may share a path.
	dests map[string]struct{}
}

// vendors collects the shared vendor tasks of a platform.
type vendors struct {
	// cache is the chart cache directory, found when the first chart needs
	// a pull, so a platform with no such chart needs no user cache directory.
	cache string
	byKey map[vendorKey]*vendor
	err   error
}

func newVendors() *vendors {
	return &vendors{byKey: make(map[vendorKey]*vendor)}
}

// add records that the Helm task id reads chart from dest, its component's
// vendor/<version>/<chart> directory, which does not exist yet.  The shared
// vendor task pulls the chart into the cache, then copies it to dest, so a
// render vendors a new chart into the component for committing, as holos
// render component does.  Helm tasks sharing a key must declare the same
// repository auth; a conflict is reported by addNodes.
func (v *vendors) add(id string, chart core.Chart, dest string) {
	key := vendorKey{url: chart.Repository.URL, name: chart.Name, version: chart.Version}
	vt, ok := v.byKey[key]
	if !ok {
		vt = &vendor{key: key, chart: chart, auth: chart.Repository.Auth, owner: id, dests: make(map[string]struct{})}
		v.byKey[key] = vt
	} else if vt.auth != chart.Repository.Auth && v.err == nil {
		v.err = errors.Format("helm tasks %s and %s pull chart %s version %s from %s with different repository auth", vt.owner, id, key.name, key.version, key.url)
	}
	vt.users = append(vt.users, id)
	vt.dests[dest] = struct{}{}
}

// cacheDir returns the cache directory of a dedup key.
func (v *vendors) cacheDir(key vendorKey) (string, error) {
	if v.cache == "" {
		cache, err := ChartCacheDir()
		if err != nil {
			return "", err
		}
		v.cache = cache
	}
	return filepath.Join(v.cache, key.digest()), nil
}

// VendorTaskName returns the task name of the shared vendor task of a dedup
// key (R6): pull-, the sanitized chart name, -, and the first 12 hex digits
// of the SHA-256 of the key.
func VendorTaskName(url, name, version string) string {
	key := vendorKey{url: url, name: name, version: version}
	return "pull-" + sanitize(filepath.Base(name)) + "-" + key.digest()[:12]
}

// sanitize folds upper case and maps every character outside [a-z0-9-] to -,
// so a chart name fits an RFC 1123 label.
func sanitize(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			return r
		default:
			return '-'
		}
	}, strings.ToLower(name))
}

// addNodes adds one node under the reserved component key holos.internal for
// each distinct dedup key, with an edge to every Helm task reading it.  The
// truncated digest of a node name cannot guarantee uniqueness, so the mapping
// from key to node is checked to be injective.
func (v *vendors) addNodes(g *dag.Graph) error {
	if v.err != nil {
		return v.err
	}
	owners := make(map[string]vendorKey, len(v.byKey))
	keys := slices.SortedFunc(maps.Keys(v.byKey), func(a, b vendorKey) int {
		return strings.Compare(a.digest(), b.digest())
	})
	for _, key := range keys {
		vt := v.byKey[key]
		id := CanonicalID(platform.InternalComponentKey, VendorTaskName(key.url, key.name, key.version))
		if prev, ok := owners[id]; ok {
			return errors.Format("vendor task %s: chart keys collide: (%s, %s, %s) and (%s, %s, %s)", id, prev.url, prev.name, prev.version, key.url, key.name, key.version)
		}
		owners[id] = key
		if g.Has(id) {
			return errors.Format("vendor task %s: the ID is taken by a platform component; a component key must not start with %s:", id, platform.InternalComponentKey)
		}
		dir, err := v.cacheDir(key)
		if err != nil {
			return err
		}
		if err := g.Add(id, v.pull(vt, dir)); err != nil {
			return errors.Wrap(err)
		}
		for _, user := range vt.users {
			if err := g.Edge(id, user); err != nil {
				return errors.Wrap(err)
			}
		}
	}
	return nil
}

// pull returns the run of a shared vendor task: pull the chart into the cache
// directory dir unless it is there, then copy it into each consuming
// component's vendor directory that is missing it.  The mkdir lock of
// [v1beta1.PullChart] still guards the cache directory, so concurrent holos
// processes never collide on it.
func (v *vendors) pull(vt *vendor, dir string) dag.RunFunc {
	dests := slices.Sorted(maps.Keys(vt.dests))
	return func(ctx context.Context) error {
		src, err := v1beta1.PullChart(ctx, vt.chart, dir)
		if err != nil {
			return err
		}
		for _, dest := range dests {
			if err := copyChart(src, dest); err != nil {
				return err
			}
		}
		return nil
	}
}

// copyChart copies the chart directory src to dest unless dest exists.  The
// copy is materialized at dest.holos-new and renamed into place, so dest is
// never a partial chart; another process that renamed first wins.
func copyChart(src, dest string) error {
	if exists(dest) {
		return nil
	}
	tmp := dest + v1beta1.NewSuffix
	if err := os.RemoveAll(tmp); err != nil {
		return errors.Wrap(err)
	}
	if err := os.MkdirAll(filepath.Dir(tmp), 0o777); err != nil {
		return errors.Wrap(err)
	}
	if err := os.CopyFS(tmp, os.DirFS(src)); err != nil {
		return errors.Format("could not copy chart %s to %s: %w", src, dest, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.RemoveAll(tmp)
		if exists(dest) {
			return nil
		}
		return errors.Wrap(err)
	}
	return nil
}

// exists reports whether path exists.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
