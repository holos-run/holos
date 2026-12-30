package engine

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/component/v1alpha6"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/holos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// helmTaskSet returns a unit holding one Helm task rendering chart, and the
// sink of its output.
func helmUnit(t *testing.T, root, key string, chart core.Chart) *unit {
	t.Helper()
	path := filepath.Join("components", key)
	require.NoError(t, os.MkdirAll(filepath.Join(root, path), 0o777))
	opts := holos.NewBuildOpts(root, path, "deploy", t.TempDir())
	ts := &v1beta1.TaskSet{
		TaskSet: core.TaskSet{
			Metadata: core.Metadata{Name: key},
			Spec: core.TaskSetSpec{Tasks: map[string]core.Task{
				"helm": {Kind: "Helm", Output: "out.yaml", Helm: core.Helm{Chart: chart, Pull: core.Pull{Dedupe: true}}},
				"deploy": {
					Kind:     "Artifact",
					Inputs:   []core.FileOrDirectoryPath{"out.yaml"},
					Artifact: core.Artifact{Path: core.FileOrDirectoryPath(filepath.Join(path, "out.yaml"))},
				},
			}},
		},
		Opts: opts,
	}
	return &unit{key: key, path: path, opts: opts, taskSet: ts, stderr: newLineWriter(&bytes.Buffer{}, &sync.Mutex{}, key+": ")}
}

func TestMergeSharedVendorNode(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	valkey := core.Chart{Name: "valkey", Version: "1.4.0", Repository: core.Repository{URL: "https://charts.example.com"}}
	argo := core.Chart{Name: "argo-cd", Version: "7.7.0", Repository: core.Repository{URL: "https://argoproj.github.io/argo-helm"}}
	units := []*unit{
		helmUnit(t, root, "argocd", argo),
		helmUnit(t, root, "committed", valkey),
		helmUnit(t, root, "valkey-cache", valkey),
		helmUnit(t, root, "valkey-sessions", valkey),
	}
	// The committed component holds its chart: no pull, no vendor edge.
	require.NoError(t, os.MkdirAll(v1beta1.ComponentChartDir(units[1].opts, core.Helm{Chart: valkey}), 0o777))

	e := &engine{cfg: Config{Root: root, WriteTo: "deploy"}}
	g, err := e.merge(t.Context(), units)
	require.NoError(t, err)

	pullValkey := "holos.internal:" + VendorTaskName(valkey.Repository.URL, valkey.Name, valkey.Version)
	pullArgo := "holos.internal:" + VendorTaskName(argo.Repository.URL, argo.Name, argo.Version)
	assert.Regexp(t, `^holos\.internal:pull-valkey-[0-9a-f]{12}$`, pullValkey)
	assert.Equal(t, []string{
		"argocd:deploy", "argocd:helm",
		"committed:deploy", "committed:helm",
		pullArgo, pullValkey,
		"valkey-cache:deploy", "valkey-cache:helm",
		"valkey-sessions:deploy", "valkey-sessions:helm",
	}, g.IDs())
	assert.Equal(t, []string{"valkey-cache:helm", "valkey-sessions:helm"}, g.Successors(pullValkey))
	assert.Equal(t, []string{"argocd:helm"}, g.Successors(pullArgo))
	assert.Empty(t, g.Predecessors("committed:helm"))
	assert.Equal(t, []string{"valkey-cache:helm"}, g.Predecessors("valkey-cache:deploy"))
}

// setPull sets the pull of the helm task of u.
func setPull(u *unit, pull core.Pull) *unit {
	helm := u.taskSet.Spec.Tasks["helm"]
	helm.Helm.Pull = pull
	u.taskSet.Spec.Tasks["helm"] = helm
	return u
}

// TestMergePullDedupeFalse checks that a Helm task with pull.dedupe false
// gets a pull task of its own, while the others share theirs (identity.md
// I10).
func TestMergePullDedupeFalse(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	valkey := core.Chart{Name: "valkey", Version: "1.4.0", Repository: core.Repository{URL: "https://charts.example.com"}}
	units := []*unit{
		setPull(helmUnit(t, root, "a", valkey), core.Pull{}),
		// An identity without dedupe has no effect.
		setPull(helmUnit(t, root, "b", valkey), core.Pull{Identity: "valkey"}),
		helmUnit(t, root, "c", valkey),
		helmUnit(t, root, "d", valkey),
	}
	e := &engine{cfg: Config{Root: root, WriteTo: "deploy"}}
	g, err := e.merge(t.Context(), units)
	require.NoError(t, err)

	shared := "holos.internal:" + VendorTaskName(valkey.Repository.URL, valkey.Name, valkey.Version)
	assert.Equal(t, []string{"c:helm", "d:helm"}, g.Successors(shared))
	var own []string
	for _, id := range g.IDs() {
		if strings.HasPrefix(id, "holos.internal:") && id != shared {
			assert.Regexp(t, `^holos\.internal:pull-valkey-[0-9a-f]{12}$`, id)
			own = append(own, g.Successors(id)...)
		}
	}
	assert.ElementsMatch(t, []string{"a:helm", "b:helm"}, own)
	assert.Len(t, g.Predecessors("a:helm"), 1)
	assert.Len(t, g.Predecessors("b:helm"), 1)
	assert.NotEqual(t, g.Predecessors("a:helm"), g.Predecessors("b:helm"))
}

// TestMergePullUserIdentity checks that Helm tasks with one pull identity
// share one pull task, even for two charts, and that the pull uses the chart
// of the least canonical ID (identity.md I10).
func TestMergePullUserIdentity(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	v14 := core.Chart{Name: "valkey", Version: "1.4.0", Repository: core.Repository{URL: "https://charts.example.com"}}
	v15 := v14
	v15.Version = "1.5.0"
	v15.Repository.Auth.Username.FromEnv = "USER"
	pull := core.Pull{Dedupe: true, Identity: "valkey"}
	e := &engine{cfg: Config{Root: root, WriteTo: "deploy"}}
	g, err := e.merge(t.Context(), []*unit{
		setPull(helmUnit(t, root, "b", v15), pull),
		setPull(helmUnit(t, root, "a", v14), pull),
		helmUnit(t, root, "c", v14),
	})
	require.NoError(t, err, "a user identity allows different auth")
	preds := g.Predecessors("a:helm")
	require.Len(t, preds, 1)
	assert.Equal(t, preds, g.Predecessors("b:helm"))
	assert.NotEqual(t, preds, g.Predecessors("c:helm"), "the chart key and the user identity are apart")

	v := newVendors()
	v.add("b:helm", v15, pull, "b")
	v.add("a:helm", v14, pull, "a")
	vt := v.byKey[pullKey{user: "valkey"}]
	assert.Equal(t, "a:helm", vt.owner)
	assert.Equal(t, "1.4.0", vt.chart.Version)

	// b reads the owner's chart from the cache, not its own vendor
	// directory, which would hold a chart of another version.
	g = dag.New()
	for _, id := range []string{"a:helm", "b:helm"} {
		require.NoError(t, g.Add(id, func(context.Context) error { return nil }))
	}
	require.NoError(t, v.addNodes(g))
	cacheDir, err := v.cacheDir(chartKey(v14))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(cacheDir, "valkey"), v.chartDir("b:helm", "b"))
	assert.Equal(t, "a", v.chartDir("a:helm", "a"))
}

// TestCopyChartConcurrent checks that pull tasks copying one chart to one
// vendor directory at the same time, as the per-task pulls of the instances
// of one component path do, all succeed and leave one whole chart.
func TestCopyChartConcurrent(t *testing.T) {
	src := filepath.Join(t.TempDir(), "valkey")
	for i := range 20 {
		p := filepath.Join(src, "templates", fmt.Sprintf("cm-%02d.yaml", i))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o777))
		require.NoError(t, os.WriteFile(p, []byte("kind: ConfigMap\n"), 0o666))
	}
	dest := filepath.Join(t.TempDir(), "vendor", "1.4.0", "valkey")
	for round := range 10 {
		require.NoError(t, os.RemoveAll(filepath.Dir(dest)))
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Go(func() { errs[i] = copyChart(src, dest) })
		}
		wg.Wait()
		for i, err := range errs {
			require.NoError(t, err, "round %d copy %d", round, i)
		}
		entries, err := os.ReadDir(filepath.Join(dest, "templates"))
		require.NoError(t, err)
		assert.Len(t, entries, 20)
		// No temporary copy is left beside the chart.
		siblings, err := os.ReadDir(filepath.Dir(dest))
		require.NoError(t, err)
		require.Len(t, siblings, 1)
		assert.Equal(t, "valkey", siblings[0].Name())
	}
}

// TestPullDedupeFalse checks that a pull task of one Helm task pulls its own
// copy from the repository, not the chart cache, copies it into the vendor
// directory, and removes its temporary directory.  A local repository
// serves the chart.
func TestPullDedupeFalse(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	helmHome := t.TempDir()
	t.Setenv("HELM_CACHE_HOME", filepath.Join(helmHome, "cache"))
	t.Setenv("HELM_CONFIG_HOME", filepath.Join(helmHome, "config"))
	t.Setenv("HELM_DATA_HOME", filepath.Join(helmHome, "data"))

	tgz := chartArchive(t, map[string]string{
		"valkey/Chart.yaml":               "apiVersion: v2\nname: valkey\nversion: 1.4.0\n",
		"valkey/templates/configmap.yaml": "kind: ConfigMap\n",
	})
	var gets atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.yaml":
			_, _ = io.WriteString(w, "apiVersion: v1\nentries:\n  valkey:\n  - apiVersion: v2\n    name: valkey\n    version: 1.4.0\n    urls:\n    - valkey-1.4.0.tgz\n")
		case "/valkey-1.4.0.tgz":
			gets.Add(1)
			_, _ = w.Write(tgz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	chart := core.Chart{Name: "valkey", Version: "1.4.0", Repository: core.Repository{URL: srv.URL}}

	// Seed the chart cache with other bytes: a pull with dedupe false must
	// not read it.
	cacheDir, err := ChartCacheDir()
	require.NoError(t, err)
	cached := filepath.Join(cacheDir, chartKey(chart).digest(), "valkey")
	require.NoError(t, os.MkdirAll(cached, 0o777))
	require.NoError(t, os.WriteFile(filepath.Join(cached, "Chart.yaml"), []byte("name: cached\n"), 0o666))

	root := t.TempDir()
	destA := filepath.Join(root, "components", "a", "vendor", "1.4.0", "valkey")
	v := newVendors()
	g := dag.New()
	for _, id := range []string{"east:a:helm", "west:a:helm"} {
		v.add(id, chart, core.Pull{}, destA)
		require.NoError(t, g.Add(id, func(context.Context) error { return nil }))
	}
	require.NoError(t, v.addNodes(g))
	require.Len(t, g.IDs(), 4, "each Helm task has a pull task of its own")
	require.NoError(t, g.Run(t.Context(), dag.Options{Concurrency: 2}))

	assert.Equal(t, int64(2), gets.Load(), "each pull task pulls its own copy")
	data, err := os.ReadFile(filepath.Join(destA, "Chart.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "apiVersion: v2\nname: valkey\nversion: 1.4.0\n", string(data))
	tmp, err := os.ReadDir(filepath.Join(cache, "holos", "charts-tmp"))
	require.NoError(t, err)
	assert.Empty(t, tmp, "the temporary pull directories are removed")
	siblings, err := os.ReadDir(filepath.Dir(destA))
	require.NoError(t, err)
	assert.Len(t, siblings, 1)
}

// chartArchive returns a gzipped tar of files.
func chartArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		body := files[name]
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}))
		_, err := io.WriteString(tw, body)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

func TestMergeVendorAuthConflict(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	chart := core.Chart{Name: "valkey", Version: "1.4.0", Repository: core.Repository{URL: "https://charts.example.com"}}
	other := chart
	other.Repository.Auth.Username.FromEnv = "USER"
	e := &engine{cfg: Config{Root: root, WriteTo: "deploy"}}
	_, err := e.merge(t.Context(), []*unit{helmUnit(t, root, "a", chart), helmUnit(t, root, "b", other)})
	assert.ErrorContains(t, err, "helm tasks a:helm and b:helm pull chart valkey version 1.4.0 from https://charts.example.com with different repository auth")
}

func TestMergeOverlappingSinks(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	a := helmUnit(t, root, "a", core.Chart{Name: "x", Version: "1"})
	b := helmUnit(t, root, "b", core.Chart{Name: "x", Version: "1"})
	deploy := b.taskSet.Spec.Tasks["deploy"]
	deploy.Artifact.Path = "components/a/out.yaml/nested"
	b.taskSet.Spec.Tasks["deploy"] = deploy
	e := &engine{cfg: Config{Root: root, WriteTo: "deploy"}}
	_, err := e.merge(t.Context(), []*unit{a, b})
	assert.ErrorContains(t, err, "artifact path components/a/out.yaml/nested declared by b:deploy overlaps artifact path components/a/out.yaml declared by a:deploy")
}

func TestVendorTaskName(t *testing.T) {
	name := VendorTaskName("oci://registry.example.com/charts", "oci://registry.example.com/charts/My_Chart", "1.0.0")
	assert.Regexp(t, `^pull-my-chart-[0-9a-f]{12}$`, name)
	assert.NotEqual(t, name, VendorTaskName("oci://registry.example.com/charts", "oci://registry.example.com/charts/My_Chart", "1.0.1"))
}

func TestLineWriter(t *testing.T) {
	var out bytes.Buffer
	mu := &sync.Mutex{}
	a := newLineWriter(&out, mu, "a: ")
	b := newLineWriter(&out, mu, "b: ")
	_, _ = a.Write([]byte("one\ntw"))
	_, _ = b.Write([]byte("three\n"))
	_, _ = a.Write([]byte("o\nfour"))
	a.Flush()
	assert.Equal(t, "a: one\nb: three\na: two\na: four\n", out.String())
	assert.False(t, strings.Contains(out.String(), "a: tw\n"))
}

// sinks returns the declarations of v1beta1 sinks by path.
func sinks(byPath map[string]string) map[string][]declarer {
	m := make(map[string][]declarer)
	for path, name := range byPath {
		m[path] = []declarer{{name: name}}
	}
	return m
}

func TestCheckSinksSkipsSiblings(t *testing.T) {
	m := &merger{sinks: sinks(map[string]string{"a": "x:a", "a-b": "x:ab", "a/c": "y:c"})}
	assert.ErrorContains(t, m.checkSinks(), "artifact path a/c declared by y:c overlaps artifact path a declared by x:a")
	m = &merger{sinks: sinks(map[string]string{"a": "x:a", "a-b": "x:ab", "ab/c": "y:c"})}
	assert.NoError(t, m.checkSinks())
}

// TestAddSinkLegacyShares checks that two or more opaque nodes may declare
// the same or overlapping paths; a v1beta1 sink stays exclusive against both.
func TestAddSinkLegacyShares(t *testing.T) {
	legacy := func(key string) declarer { return declarer{name: "render component " + key, legacy: true} }
	m := &merger{sinks: make(map[string][]declarer)}
	require.NoError(t, m.addSink("c/projects/x", legacy("planboard")))
	require.NoError(t, m.addSink("c/projects/x", legacy("project")))
	require.NoError(t, m.addSink("c/projects/x/extra.yaml", legacy("extra")))
	require.NoError(t, m.checkSinks())

	err := m.addSink("c/projects/x", declarer{name: "beta:deploy"})
	assert.ErrorContains(t, err, "duplicate artifact path c/projects/x: declared by render component planboard and beta:deploy")

	m.sinks["c/projects/x/y"] = []declarer{{name: "beta:deploy"}}
	assert.ErrorContains(t, m.checkSinks(), "artifact path c/projects/x/y declared by beta:deploy overlaps artifact path c/projects/x declared by render component planboard")

	m = &merger{sinks: make(map[string][]declarer)}
	require.NoError(t, m.addSink("c/projects", declarer{name: "beta:deploy"}))
	assert.ErrorContains(t, m.addSink("c/projects", legacy("project")), "duplicate artifact path c/projects: declared by beta:deploy and render component project")
	require.NoError(t, m.addSink("c/projects/x", legacy("project")))
	assert.ErrorContains(t, m.checkSinks(), "artifact path c/projects/x declared by render component project overlaps artifact path c/projects declared by beta:deploy")
}

// legacyUnit returns a unit with the recording store of an opaque node,
// whose store holds files.
func legacyUnit(t *testing.T, e *engine, root, key string, files map[string]string) *unit {
	t.Helper()
	u := &unit{key: key, opts: holos.NewBuildOpts(root, filepath.Join("components", key), "deploy", t.TempDir())}
	for path, data := range files {
		require.NoError(t, u.opts.Store.Set(path, []byte(data)))
	}
	e.hookLegacy(u)
	return u
}

func TestLegacyStoreSharedDirectory(t *testing.T) {
	root := t.TempDir()
	e := &engine{}
	project := legacyUnit(t, e, root, "project", map[string]string{
		"projects/x/namespace.yaml": "ns\n",
		"projects/x/sa.yaml":        "sa\n",
		"resources.yaml":            "all\n",
	})
	planboard := legacyUnit(t, e, root, "planboard", map[string]string{
		"projects/x/authz.yaml": "authz\n",
		"projects/y/other.yaml": "other\n",
	})
	writeTo := filepath.Join(root, "deploy")

	// A save into a build temp directory passes through, and is not held.
	temp := t.TempDir()
	require.NoError(t, project.opts.Store.Save(temp, "resources.yaml"))
	assert.FileExists(t, filepath.Join(temp, "resources.yaml"))

	require.NoError(t, project.opts.Store.Save(writeTo, "projects/x"))
	require.NoError(t, planboard.opts.Store.Save(writeTo, "projects/x"))
	// A component may write its own file again.
	require.NoError(t, project.opts.Store.Save(writeTo, "projects/x/sa.yaml"))

	// Save holds the files, and the write leaves those of the other component.
	assert.NoDirExists(t, writeTo)
	assert.Equal(t, map[string][]byte{
		"projects/x/namespace.yaml": []byte("ns\n"),
		"projects/x/sa.yaml":        []byte("sa\n"),
	}, project.held)
	assert.Equal(t, map[string][]byte{"projects/x/authz.yaml": []byte("authz\n")}, planboard.held)
	require.NoError(t, project.write(t.Context()))
	require.NoError(t, planboard.write(t.Context()))

	for file, want := range map[string]string{"namespace.yaml": "ns\n", "sa.yaml": "sa\n", "authz.yaml": "authz\n"} {
		data, err := os.ReadFile(filepath.Join(writeTo, "projects/x", file))
		require.NoError(t, err)
		assert.Equal(t, want, string(data))
	}
	assert.NoFileExists(t, filepath.Join(writeTo, "projects/y/other.yaml"))
}

// TestLegacyStoreUncleanPath checks that a file keeps its bytes when its store
// path is not clean.
func TestLegacyStoreUncleanPath(t *testing.T) {
	root := t.TempDir()
	u := legacyUnit(t, &engine{}, root, "c", map[string]string{"./a.yaml": "a\n", "dir//b.yaml": "b\n", "/c.yaml": "c\n"})
	writeTo := filepath.Join(root, "deploy")
	require.NoError(t, u.opts.Store.Save(writeTo, "./a.yaml"))
	require.NoError(t, u.opts.Store.Save(writeTo, "dir"))
	require.NoError(t, u.opts.Store.Save(writeTo, "/c.yaml"))
	assert.Equal(t, map[string][]byte{"a.yaml": []byte("a\n"), "dir/b.yaml": []byte("b\n"), "c.yaml": []byte("c\n")}, u.held)
}

func TestLegacyStoreCollision(t *testing.T) {
	root := t.TempDir()
	e := &engine{}
	b := legacyUnit(t, e, root, "b", map[string]string{"shared/a.yaml": "b-a\n", "shared/same.yaml": "b\n"})
	a := legacyUnit(t, e, root, "a", map[string]string{"shared/same.yaml": "a\n"})
	writeTo := filepath.Join(root, "deploy")

	require.NoError(t, b.opts.Store.Save(writeTo, "shared"))
	err := a.opts.Store.Save(writeTo, "shared/same.yaml")
	assert.ErrorContains(t, err, "artifact file shared/same.yaml: written by render component a and render component b")
	assert.Empty(t, a.held)
}

// TestWrittenFilesFileDirectoryClash checks that a file one component writes
// cannot be a directory of another component's file, in either order.
func TestWrittenFilesFileDirectoryClash(t *testing.T) {
	w := &writtenFiles{}
	require.NoError(t, w.claim("file", []string{"x/a"}))
	assert.ErrorContains(t, w.claim("dir", []string{"x/a/b.yaml"}), "artifact file x/a: written by render component dir and render component file")
	// A component may hold both: the file system refuses it, as before.
	require.NoError(t, w.claim("file", []string{"x/a/c.yaml"}))

	w = &writtenFiles{}
	require.NoError(t, w.claim("dir", []string{"x/a/b.yaml", "x/c.yaml"}))
	assert.ErrorContains(t, w.claim("file", []string{"x/a"}), "artifact file x/a: written by render component dir and render component file")
	assert.ErrorContains(t, w.claim("file", []string{"x"}), "artifact file x: written by render component dir and render component file")
	// Siblings and a shared parent directory are fine.
	require.NoError(t, w.claim("file", []string{"x/b.yaml", "x/a-b.yaml"}))
}

func TestVendorCopiesChartIntoComponents(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	root := t.TempDir()
	chart := core.Chart{Name: "valkey", Version: "1.4.0", Repository: core.Repository{URL: "https://charts.example.com"}}

	// Seed the cache, so the pull finds the chart and needs no network.
	cacheDir, err := ChartCacheDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(cache, "holos", "charts"), cacheDir)
	key := vendorKey{url: chart.Repository.URL, name: chart.Name, version: chart.Version}
	src := filepath.Join(cacheDir, key.digest(), "valkey")
	require.NoError(t, os.MkdirAll(filepath.Join(src, "templates"), 0o777))
	require.NoError(t, os.WriteFile(filepath.Join(src, "Chart.yaml"), []byte("name: valkey\n"), 0o666))
	require.NoError(t, os.WriteFile(filepath.Join(src, "templates", "cm.yaml"), []byte("kind: ConfigMap\n"), 0o666))

	// Two component keys share one component path, a third has its own.
	destA := filepath.Join(root, "components", "a", "vendor", "1.4.0", "valkey")
	destB := filepath.Join(root, "components", "b", "vendor", "1.4.0", "valkey")
	v := newVendors()
	g := dag.New()
	for _, use := range []struct{ id, dest string }{
		{"east:a:helm", destA}, {"west:a:helm", destA}, {"b:helm", destB},
	} {
		v.add(use.id, chart, core.Pull{Dedupe: true}, use.dest)
		require.NoError(t, g.Add(use.id, func(context.Context) error {
			// The Helm task reads its component's vendor directory.
			_, err := os.Stat(filepath.Join(use.dest, "Chart.yaml"))
			return err
		}))
	}
	require.NoError(t, v.addNodes(g))
	require.NoError(t, g.Run(t.Context(), dag.Options{Concurrency: 3}))

	for _, dest := range []string{destA, destB} {
		data, err := os.ReadFile(filepath.Join(dest, "templates", "cm.yaml"))
		require.NoError(t, err)
		assert.Equal(t, "kind: ConfigMap\n", string(data))
		assert.NoDirExists(t, dest+v1beta1.NewSuffix)
	}
	// Nothing lands in the platform root but the vendor directories.
	assert.NoDirExists(t, filepath.Join(root, ".holos"))

	// A chart already vendored is left as it is.
	require.NoError(t, os.WriteFile(filepath.Join(destB, "Chart.yaml"), []byte("name: kept\n"), 0o666))
	require.NoError(t, copyChart(src, destB))
	data, err := os.ReadFile(filepath.Join(destB, "Chart.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "name: kept\n", string(data))
}

// opaqueUnit returns a unit of a v1alpha6 component, an opaque node.
func opaqueUnit(key string) *unit {
	return &unit{key: key, buildPlan: &v1alpha6.BuildPlan{}, stderr: newLineWriter(&bytes.Buffer{}, &sync.Mutex{}, key+": ")}
}

func TestMergeOpaqueKeyCollidesWithTaskID(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	e := &engine{cfg: Config{Root: root, WriteTo: "deploy"}}
	// Component a has task deploy, canonical ID a:deploy, which is also the
	// key of a legacy component.
	_, err := e.merge(t.Context(), []*unit{helmUnit(t, root, "a", core.Chart{Name: "x", Version: "1"}), opaqueUnit("a:deploy")})
	assert.ErrorContains(t, err, "component a:deploy: its opaque node ID a:deploy collides with a task of component a")

	_, err = e.merge(t.Context(), []*unit{opaqueUnit("a:deploy"), helmUnit(t, root, "a", core.Chart{Name: "x", Version: "1"})})
	assert.ErrorContains(t, err, "component a: task ID a:deploy collides with the opaque node of component a:deploy")
}

func TestMergeDependsOnOpaqueNode(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	u := helmUnit(t, root, "app", core.Chart{Name: "x", Version: "1"})
	deploy := u.taskSet.Spec.Tasks["deploy"]
	deploy.DependsOn = map[string]core.Dependency{"legacy:app": {}}
	u.taskSet.Spec.Tasks["deploy"] = deploy
	e := &engine{cfg: Config{Root: root, WriteTo: "deploy"}}
	_, err := e.merge(t.Context(), []*unit{u, opaqueUnit("legacy:app")})
	assert.ErrorContains(t, err, "task app:deploy: dependsOn target legacy:app: component legacy:app is a v1alpha5 or v1alpha6 component")
}
