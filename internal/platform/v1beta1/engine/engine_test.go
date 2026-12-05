package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
				"helm": {Kind: "Helm", Output: "out.yaml", Helm: core.Helm{Chart: chart}},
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

	// A save into a build temp directory passes through, unrecorded.
	temp := t.TempDir()
	require.NoError(t, project.opts.Store.Save(temp, "resources.yaml"))
	assert.FileExists(t, filepath.Join(temp, "resources.yaml"))

	require.NoError(t, project.opts.Store.Save(writeTo, "projects/x"))
	require.NoError(t, planboard.opts.Store.Save(writeTo, "projects/x"))
	// A component may write its own file again.
	require.NoError(t, project.opts.Store.Save(writeTo, "projects/x/sa.yaml"))

	for file, want := range map[string]string{"namespace.yaml": "ns\n", "sa.yaml": "sa\n", "authz.yaml": "authz\n"} {
		data, err := os.ReadFile(filepath.Join(writeTo, "projects/x", file))
		require.NoError(t, err)
		assert.Equal(t, want, string(data))
	}
	assert.NoFileExists(t, filepath.Join(writeTo, "projects/y/other.yaml"))
	assert.Equal(t, []string{
		filepath.Join(writeTo, "projects/x/namespace.yaml"),
		filepath.Join(writeTo, "projects/x/sa.yaml"),
	}, project.Written())
	assert.Equal(t, []string{filepath.Join(writeTo, "projects/x/authz.yaml")}, planboard.Written())
	assert.NotContains(t, project.Written(), filepath.Join(temp, "resources.yaml"))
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
	// The second writer overwrote nothing and recorded nothing.
	data, err := os.ReadFile(filepath.Join(writeTo, "shared/same.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "b\n", string(data))
	assert.Empty(t, a.Written())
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
		v.add(use.id, chart, use.dest)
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
