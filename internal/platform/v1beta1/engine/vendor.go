package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	core "github.com/holos-run/holos/api/core/v1beta1"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/logger"
	platform "github.com/holos-run/holos/internal/platform/v1beta1"
)

// ChartCacheDir returns the chart cache shared by every platform of the user,
// holos/charts under [os.UserCacheDir], which honors XDG_CACHE_HOME.  Each
// shared pull task pulls into the subdirectory named by the full SHA-256 of
// its chart key, so repeated renders reuse pulled charts (rendering.md R6).
// The cache is outside the platform repository, so a render leaves no
// untracked cache files in it.
func ChartCacheDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", errors.Format("could not find the user cache directory for the chart cache: %w", err)
	}
	return filepath.Join(dir, "holos", "charts"), nil
}

// vendorKey is the chart key of a chart pull: (repository.url, chart.name,
// chart.version).  It leaves out the credentials: chart identity is content,
// not access (rendering.md step 3).
type vendorKey struct {
	url, name, version string
}

func (k vendorKey) digest() string {
	sum := sha256.Sum256([]byte(k.url + "\n" + k.name + "\n" + k.version))
	return hex.EncodeToString(sum[:])
}

func chartKey(chart core.Chart) vendorKey {
	return vendorKey{url: chart.Repository.URL, name: chart.Name, version: chart.Version}
}

// pullKey is the key of one pull task (identity.md I10).  Exactly one field
// is set: chart for a pull that dedupes by chart key, user for one that
// dedupes by a user identity, and task, the canonical ID of the Helm task,
// for a pull with dedupe false.  The fields keep the three kinds of key apart.
type pullKey struct {
	chart vendorKey
	user  string
	task  string
}

// sortKey orders the pull tasks of a platform.
func (k pullKey) sortKey() string {
	switch {
	case k.task != "":
		return "task\x00" + k.task
	case k.user != "":
		return "user\x00" + k.user
	default:
		return "chart\x00" + k.chart.digest()
	}
}

// vendor is one pull task: the chart it pulls and the Helm tasks that read
// it.
type vendor struct {
	key   pullKey
	chart core.Chart
	// auth is the repository auth every Helm task sharing a chart key
	// declared, and owner the first of them, for the conflict error.  Under
	// a user identity owner is the least canonical ID, whose chart and auth
	// the pull uses for every task that shares it.
	auth  core.Auth
	owner string
	uses  []vendorUse
}

// vendorUse is one Helm task that reads the chart of a pull task.
type vendorUse struct {
	// id is the canonical ID of the Helm task.
	id    string
	chart core.Chart
	// dest is the component's vendor/<version>/<chart> directory the Helm
	// task reads, which does not exist yet.  Two component keys may share it.
	dest string
}

// vendors collects the pull tasks of a platform.
type vendors struct {
	// cache is the chart cache directory, found when the first chart needs
	// a pull, so a platform with no such chart needs no user cache directory.
	cache string
	byKey map[pullKey]*vendor
	// chartDirs holds the chart directory of each Helm task, by canonical
	// ID, that reads the chart of another chart key under a shared pull
	// identity: the owner's chart in the cache, not its own vendor
	// directory.  addNodes writes it before the graph runs, so the tasks
	// read it without a lock.
	chartDirs map[string]string
	err       error
}

func newVendors() *vendors {
	return &vendors{byKey: make(map[pullKey]*vendor), chartDirs: make(map[string]string)}
}

// chartDir returns the chart directory the Helm task id reads: dest, its
// component's vendor directory, unless it shares the pull of another chart
// key under a pull identity.
func (v *vendors) chartDir(id, dest string) string {
	if dir, ok := v.chartDirs[id]; ok {
		return dir
	}
	return dest
}

// add records that the Helm task id reads chart from dest, its component's
// vendor/<version>/<chart> directory, which does not exist yet.  The pull
// task pulls the chart, then copies it to dest, so a render vendors a new
// chart into the component for committing, as holos render component does.
// Under a pull identity, a Helm task whose chart key is not the owner's
// reads the owner's chart from the cache instead, and dest is left alone.
//
// pull says which pull task the Helm task shares (identity.md I10).  With
// dedupe false the Helm task gets a pull task of its own.  With dedupe true
// it shares the pull task of its chart key, or of its user identity when
// one is set.  Helm tasks sharing a chart key must declare the same
// repository auth; a conflict is reported by addNodes.
func (v *vendors) add(id string, chart core.Chart, pull core.Pull, dest string) {
	var key pullKey
	switch {
	case !pull.Dedupe:
		key.task = id
	case pull.Identity != "":
		key.user = pull.Identity
	default:
		key.chart = chartKey(chart)
	}
	vt, ok := v.byKey[key]
	switch {
	case !ok:
		vt = &vendor{key: key, chart: chart, auth: chart.Repository.Auth, owner: id}
		v.byKey[key] = vt
	case key.user != "":
		// The least canonical ID owns the pull, whatever the order of add.
		if id < vt.owner {
			vt.chart, vt.auth, vt.owner = chart, chart.Repository.Auth, id
		}
	case vt.auth != chart.Repository.Auth && v.err == nil:
		v.err = errors.Format("helm tasks %s and %s pull chart %s version %s from %s with different repository auth", vt.owner, id, chart.Name, chart.Version, chart.Repository.URL)
	}
	vt.uses = append(vt.uses, vendorUse{id: id, chart: chart, dest: dest})
}

// cacheRoot returns the chart cache directory.
func (v *vendors) cacheRoot() (string, error) {
	if v.cache == "" {
		cache, err := ChartCacheDir()
		if err != nil {
			return "", err
		}
		v.cache = cache
	}
	return v.cache, nil
}

// cacheDir returns the cache directory of a chart key.
func (v *vendors) cacheDir(key vendorKey) (string, error) {
	cache, err := v.cacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, key.digest()), nil
}

// VendorTaskName returns the task name of the pull task of a chart key
// (R6): pull-, the sanitized chart name, -, and the first 12 hex digits of
// the SHA-256 of the key.
func VendorTaskName(url, name, version string) string {
	key := vendorKey{url: url, name: name, version: version}
	return "pull-" + sanitize(filepath.Base(name)) + "-" + key.digest()[:12]
}

// taskName returns the task name of a pull task.  A pull that dedupes by
// chart key keeps [VendorTaskName].  A pull of one Helm task digests its
// canonical ID, and a pull under a user identity digests the identity; each
// digest has a prefix of its own, so the kinds of key do not collide.
func (vt *vendor) taskName() string {
	var sum [32]byte
	switch {
	case vt.key.task != "":
		sum = sha256.Sum256([]byte("task\x00" + vt.key.task))
	case vt.key.user != "":
		sum = sha256.Sum256([]byte("user\x00Pull\x00" + vt.key.user))
	default:
		return VendorTaskName(vt.key.chart.url, vt.key.chart.name, vt.key.chart.version)
	}
	return "pull-" + sanitize(filepath.Base(vt.chart.Name)) + "-" + hex.EncodeToString(sum[:])[:12]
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

// addNodes adds one pull task under the reserved component key
// holos.internal for each distinct pull key, with an edge to every Helm task
// reading it.  The truncated digest of a node name cannot guarantee
// uniqueness, so the mapping from key to node is checked to be injective.
func (v *vendors) addNodes(g *dag.Graph) error {
	if v.err != nil {
		return v.err
	}
	owners := make(map[string]*vendor, len(v.byKey))
	keys := slices.SortedFunc(maps.Keys(v.byKey), func(a, b pullKey) int {
		return strings.Compare(a.sortKey(), b.sortKey())
	})
	for _, key := range keys {
		vt := v.byKey[key]
		id := CanonicalID(platform.InternalComponentKey, vt.taskName())
		if prev, ok := owners[id]; ok {
			return errors.Format("pull task %s: pull keys collide: the pulls of %s and %s", id, prev.owner, vt.owner)
		}
		owners[id] = vt
		if g.Has(id) {
			return errors.Format("pull task %s: the ID is taken by a platform component; a component key must not start with %s:", id, platform.InternalComponentKey)
		}
		run, err := v.pull(id, vt)
		if err != nil {
			return err
		}
		if err := g.Add(id, run); err != nil {
			return errors.Wrap(err)
		}
		for _, use := range vt.uses {
			if err := g.Edge(id, use.id); err != nil {
				return errors.Wrap(err)
			}
		}
	}
	return nil
}

// pull returns the run of the pull task id.  A shared pull pulls the chart
// into its cache directory unless it is there, then copies it into the
// vendor directory of each Helm task of the same chart key that is missing
// it.  The mkdir lock of [v1beta1.PullChart] still guards the cache
// directory, so concurrent holos processes never collide on it.
//
// Under a pull identity the pull takes the owner's chart.  A Helm task of
// another chart key reads the owner's chart from the cache for this render,
// and nothing is written to its vendor directory, which holds the committed
// chart of its own key (identity.md I10).
//
// The pull of one Helm task pulls and unpacks a copy of its own in a new
// directory of holos/charts-tmp, beside the chart cache, copies it into the
// vendor directory, and removes the new directory.
func (v *vendors) pull(id string, vt *vendor) (dag.RunFunc, error) {
	key := chartKey(vt.chart)
	var dests []string
	for _, use := range vt.uses {
		if chartKey(use.chart) == key {
			dests = append(dests, use.dest)
		}
	}
	slices.Sort(dests)
	dests = slices.Compact(dests)
	if vt.key.task == "" {
		dir, err := v.cacheDir(key)
		if err != nil {
			return nil, err
		}
		src := filepath.Join(dir, filepath.Base(vt.chart.Name))
		for _, use := range vt.uses {
			if chartKey(use.chart) != key {
				v.chartDirs[use.id] = src
			}
		}
		return func(ctx context.Context) error {
			src, err := v1beta1.PullChart(ctx, vt.chart, dir)
			if err != nil {
				return err
			}
			return copyCharts(src, dests)
		}, nil
	}
	cache, err := v.cacheRoot()
	if err != nil {
		return nil, err
	}
	tmpRoot := filepath.Join(filepath.Dir(cache), "charts-tmp")
	return func(ctx context.Context) error {
		logger.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("task %s runs alone: dedupe is false", id), "task", id)
		if err := os.MkdirAll(tmpRoot, 0o777); err != nil {
			return errors.Wrap(err)
		}
		dir, err := os.MkdirTemp(tmpRoot, "pull-")
		if err != nil {
			return errors.Wrap(err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		src, err := v1beta1.PullChart(ctx, vt.chart, dir)
		if err != nil {
			return err
		}
		return copyCharts(src, dests)
	}, nil
}

// copyCharts copies the chart directory src to each of dests.
func copyCharts(src string, dests []string) error {
	for _, dest := range dests {
		if err := copyChart(src, dest); err != nil {
			return err
		}
	}
	return nil
}

// copyChart copies the chart directory src to dest unless dest exists.  The
// copy is materialized in a new directory beside dest, named
// <chart>.holos-new-<random>, and renamed into place only once it is whole,
// so dest is never a partial chart.  Each copy has a directory of its own,
// so several pull tasks, in this process or another, may copy to one dest
// at the same time: the first rename wins, and the others find dest and
// remove their copy.
func copyChart(src, dest string) error {
	if exists(dest) {
		return nil
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o777); err != nil {
		return errors.Wrap(err)
	}
	tmp, err := os.MkdirTemp(parent, filepath.Base(dest)+v1beta1.NewSuffix+"-")
	if err != nil {
		return errors.Wrap(err)
	}
	// After the rename tmp no longer exists, and RemoveAll does nothing.
	defer func() { _ = os.RemoveAll(tmp) }()
	// MkdirTemp makes the directory 0700; a vendored chart is read by all.
	if err := os.Chmod(tmp, 0o755); err != nil {
		return errors.Wrap(err)
	}
	if err := os.CopyFS(tmp, os.DirFS(src)); err != nil {
		return errors.Format("could not copy chart %s to %s: %w", src, dest, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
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
