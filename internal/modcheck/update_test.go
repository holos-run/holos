package modcheck_test

import (
	"bytes"
	"crypto/ecdsa"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/holos-run/holos/cmd"
	"github.com/holos-run/holos/internal/cli"
	"github.com/holos-run/holos/internal/platform"
)

// TestMain lets the test binary stand in for the holos program that an update
// runs.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "holos" {
		os.Exit(cmd.MakeMain()())
	}
	os.Exit(m.Run())
}

// holosOnPath puts the holos program of this test first on PATH.
func holosOnPath(t *testing.T) {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	dir := t.TempDir()
	must(t, os.Symlink(exe, filepath.Join(dir, "holos")))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// moduleCommand runs a holos module command in the directory.
func moduleCommand(t *testing.T, dir string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Chdir(dir)
	var out, errOut bytes.Buffer
	cfg := platform.NewConfig()
	cfg.Stdout, cfg.Stderr = &out, &errOut
	c := cli.NewModuleCmd(cfg)
	c.SetArgs(args)
	err = c.ExecuteContext(t.Context())
	return out.String(), errOut.String(), err
}

const (
	other = "packages.example.com/other@v0"
	top   = "packages.example.com/top@v0"
)

// holds is the custom block of a package that holds the upstream version.
func holds(version string) string {
	return `custom: "holos.run/package@v0": upstream: version: "` + version + "\"\n"
}

// alphaCUE is a package with one version of a ConfigMap.
func alphaCUE(version string) map[string]string {
	return map[string]string{"alpha.cue": `package alpha

configMap: {
	apiVersion: "v1"
	kind:       "ConfigMap"
	metadata: name: string
	data: version: "` + version + `"
}
`}
}

// metaCUE is a meta-package that passes the ConfigMap of alpha on.
func metaCUE(name string) map[string]string {
	return map[string]string{name + ".cue": "package " + name + `

import "packages.example.com/alpha"

configMap: alpha.configMap & {metadata: labels: from: "` + name + `"}
`}
}

// layer has a site that uses two meta-packages, and both use alpha.  The
// registry has alpha v0.1.0 to v0.3.0 and a pre-release.
type layer struct {
	*registry
	key    *ecdsa.PrivateKey
	meta   string // the directory of the meta-package
	site   string
	digest map[string]string // of each version of alpha
}

func newLayer(t *testing.T) *layer {
	holosOnPath(t)
	l := &layer{registry: newRegistry(t), key: newKey(t), digest: make(map[string]string)}
	for version, upstream := range map[string]string{"v0.1.0": "1.48.2", "v0.2.0": "1.48.5", "v0.3.0": "1.49.0", "v0.4.0-rc.1": "1.49.0"} {
		l.digest[version] = l.release(l.key, alpha, version, holds(upstream), alphaCUE(version))
	}
	header := func(before string) string {
		return deps(alpha, "v0.1.0") + "// Why this range.\n" +
			supports(`upstream:  {min:  "1.48.0", before: "`+before+`"}, `+tested("v0.1.0", l.digest["v0.1.0"]))
	}
	l.release(l.key, meta, "v0.1.0", header("2.0.0"), metaCUE("meta"))
	l.release(l.key, other, "v0.1.0", header("1.49.0"), metaCUE("other"))

	l.meta = t.TempDir()
	write(t, l.meta, map[string]string{"cue.mod/module.cue": moduleCUE(meta, header("2.0.0"))})
	write(t, l.meta, metaCUE("meta"))

	l.site = newSite(t, deps(alpha, "v0.1.0", meta, "v0.1.0", other, "v0.1.0"), keyLine(t, tree, l.key))
	component := strings.NewReplacer(`import "packages.example.com/alpha"`, "import (\n\t\"packages.example.com/meta\"\n\t\"packages.example.com/other\"\n)",
		"alpha.configMap", "meta.configMap", "metadata: name: \"one\"}", "metadata: name: \"one\"}\n\t\t\t\"resources\": ConfigMap: two: other.configMap & {metadata: name: \"two\"}")
	write(t, l.site, map[string]string{
		"platform/typemeta.yaml": "apiVersion: v1beta1\nkind: Platform\n",
		"platform/platform.cue": `package holos

holos: {
	apiVersion: "v1beta1"
	kind:       "Platform"
	metadata: name: "test"
	spec: components: one: {name: "one", path: "components/one"}
}
`,
		"components/one/typemeta.yaml": "apiVersion: v1beta1\nkind: TaskSet\n",
		"components/one/typemeta.cue":  typeMeta,
		"components/one/one.cue":       component.Replace(componentCUE("alpha", "one", "one")),
	})
	// The test keeps the render, and passes unless the file fail exists.
	write(t, l.site, map[string]string{"test/cluster.sh": "#!/bin/sh\nset -e\ncat \"$1\"/components/one/*.yaml\ntest ! -e fail\n"})
	must(t, os.Chmod(filepath.Join(l.site, "test/cluster.sh"), 0o777))
	return l
}

func (l *layer) moduleFile() string {
	l.t.Helper()
	data, err := os.ReadFile(filepath.Join(l.meta, "cue.mod/module.cue"))
	must(l.t, err)
	return string(data)
}

func wantText(t *testing.T, got string, wants ...string) {
	t.Helper()
	got = strings.Join(strings.FieldsFunc(got, func(r rune) bool { return r == ' ' }), " ")
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("got %q, want %q in it", got, want)
		}
	}
}

func TestOutdated(t *testing.T) {
	l := newLayer(t)
	stdout, _, err := moduleCommand(t, l.site, "outdated")
	must(t, err)
	wantText(t, stdout,
		alpha+" v0.1.0 1.48.2 v0.2.0 1.48.5 inside\n",
		alpha+" v0.1.0 1.48.2 v0.3.0 1.49.0 outside "+other+".1.0\n")
	if n := strings.Count(stdout, "\n"); n != 3 {
		t.Errorf("got %d lines, want a header and two: %s", n, stdout)
	}

	// A module that no meta-package has a range for.
	l.release(l.key, meta, "v0.2.0", deps(alpha, "v0.1.0"), nil)
	stdout, _, err = moduleCommand(t, l.site, "outdated")
	must(t, err)
	wantText(t, stdout, meta+" v0.1.0 - v0.2.0 - -\n")

	site := newSite(t, deps(alpha, "v0.3.0"), "")
	stdout, stderr, err := moduleCommand(t, site, "outdated")
	must(t, err)
	if stdout != "" {
		t.Errorf("got %q, want nothing", stdout)
	}
	wantText(t, stderr, "every module has its newest version")

	_, _, err = moduleCommand(t, newSite(t, deps(beta, "v0.1.0"), ""), "outdated")
	wantError(t, err, "could not get "+beta+".1.0")
}

func TestWhy(t *testing.T) {
	l := newLayer(t)
	for _, name := range []string{"alpha", "packages.example.com/alpha", alpha} {
		stdout, _, err := moduleCommand(t, l.site, "why", name)
		must(t, err)
		wantText(t, stdout, alpha+".1.0\n",
			meta+".1.0 v0.1.0 v0.1.0 upstream from 1.48.0 to before 2.0.0\n",
			other+".1.0 v0.1.0 v0.1.0 upstream from 1.48.0 to before 1.49.0\n")
	}
	_, stderr, err := moduleCommand(t, l.site, "why", "meta")
	must(t, err)
	wantText(t, stderr, "no other module asks for it")
	_, _, err = moduleCommand(t, l.site, "why", "beta")
	wantError(t, err, "example.com/site@v0 does not depend on beta")

	// In the meta-package itself.
	stdout, _, err := moduleCommand(t, l.meta, "why", "alpha")
	must(t, err)
	wantText(t, stdout, meta+" v0.1.0 v0.1.0 upstream from")
}

func TestUpdate(t *testing.T) {
	l := newLayer(t)
	before, site := l.moduleFile(), readTree(t, l.site)
	stdout, stderr, err := moduleCommand(t, l.meta, "update", "--site", l.site, "alpha@v0.2.0")
	if err != nil {
		t.Fatal(err, stderr)
	}
	// The test got a render with the new alpha, from the meta-package here.
	wantText(t, stdout, alpha+": v0.1.0 -> v0.2.0\n", "version: v0.2.0", "from: meta", "wrote the tested versions")
	// Only the versions and the digest change.
	want := strings.NewReplacer("v: \"v0.1.0\"", "v: \"v0.2.0\"", tested("v0.1.0", l.digest["v0.1.0"]), tested("v0.2.0", l.digest["v0.2.0"])).Replace(before)
	if got := l.moduleFile(); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if after := readTree(t, l.site); !maps.Equal(site, after) {
		t.Errorf("the update changed the site: %v", after)
	}
	if strings.Contains(stderr, "warning") {
		t.Errorf("got %s, want no warning", stderr)
	}

	// The newest version is no pre-release.  It is outside the range of the
	// other meta-package, which is a warning.
	stdout, stderr, err = moduleCommand(t, l.meta, "update", "--site", l.site, "alpha")
	if err != nil {
		t.Fatal(err, stderr)
	}
	wantText(t, stdout, alpha+": v0.2.0 -> v0.3.0\n")
	wantText(t, stderr, "warning: "+alpha+".3.0: "+other+" supports the upstream versions from 1.48.0 to before 1.49.0")
	wantText(t, l.moduleFile(), tested("v0.3.0", l.digest["v0.3.0"]))

	stdout, _, err = moduleCommand(t, l.meta, "update", "--site", l.site, "alpha")
	must(t, err)
	wantText(t, stdout, alpha+".3.0 is the newest version, and it is tested")
}

// TestUpdateLocalChange changes the meta-package's own CUE together with a
// version, as a component with other parameters needs.
func TestUpdateLocalChange(t *testing.T) {
	l := newLayer(t)
	file := metaCUE("meta")
	file["meta.cue"] = strings.Replace(file["meta.cue"], `from: "meta"`, `from: "here"`, 1)
	write(t, l.meta, file)
	stdout, stderr, err := moduleCommand(t, l.meta, "update", "--site", l.site, "alpha@v0.2.0")
	if err != nil {
		t.Fatal(err, stderr)
	}
	wantText(t, stdout, "from: here")
}

// TestUpdateNewDependency raises a component that needs a module that the
// meta-package did not have.
func TestUpdateNewDependency(t *testing.T) {
	l := newLayer(t)
	d := l.release(l.key, beta, "v0.1.0", "", map[string]string{"beta.cue": "package beta\n\nx: 1\n"})
	files := alphaCUE("v0.5.0")
	files["beta.cue"] = "package alpha\n\nimport \"packages.example.com/beta\"\n\n_x: beta.x\n"
	l.release(l.key, alpha, "v0.5.0", deps(beta, "v0.1.0")+holds("1.48.9"), files)
	stdout, stderr, err := moduleCommand(t, l.meta, "update", "--site", l.site, "alpha")
	if err != nil {
		t.Fatal(err, stderr)
	}
	wantText(t, stdout, beta+": none -> v0.1.0")
	wantText(t, l.moduleFile(), "// Why this range.", `"`+beta+`": v: "v0.1.0"`, d)
}

func TestUpdateRefuses(t *testing.T) {
	tests := []struct {
		name string
		// setup changes the layer and returns the arguments after update.
		setup func(t *testing.T, l *layer) []string
		want  string
	}{
		{
			name: "a failed test",
			setup: func(t *testing.T, l *layer) []string {
				write(t, l.site, map[string]string{"fail": ""})
				return []string{"--site", l.site, "alpha"}
			},
			want: "could not run cluster.sh",
		},
		{
			name: "no signature",
			setup: func(t *testing.T, l *layer) []string {
				l.push(alpha, "v0.5.0", "", alphaCUE("v0.5.0"))
				return []string{"--site", l.site, "alpha"}
			},
			want: "no signature",
		},
		{
			name: "a tested version with other content",
			setup: func(t *testing.T, l *layer) []string {
				must(t, l.mem.DeleteTag(t.Context(), "packages.example.com/alpha", "v0.1.0"))
				l.release(l.key, alpha, "v0.1.0", holds("1.48.2"), alphaCUE("changed"))
				return []string{"--site", l.site, "alpha@v0.1.0"}
			},
			want: "it was tested with the digest",
		},
		{
			name: "content that differs from holos.sum",
			setup: func(t *testing.T, l *layer) []string {
				_, _, err := moduleCommand(t, l.site, "check")
				must(t, err)
				must(t, l.mem.DeleteTag(t.Context(), "packages.example.com/alpha", "v0.1.0"))
				l.release(l.key, alpha, "v0.1.0", holds("1.48.2"), alphaCUE("changed"))
				return []string{"--site", l.site, "alpha@v0.1.0"}
			},
			want: "and cue.mod/holos.sum has sha256:",
		},
		{
			name: "a change during the test",
			setup: func(t *testing.T, l *layer) []string {
				file := filepath.Join(l.meta, "new.cue")
				write(t, l.site, map[string]string{"test/cluster.sh": "#!/bin/sh\necho package meta > " + file + "\n"})
				return []string{"--site", l.site, "alpha"}
			},
			want: "the meta-package changed meanwhile",
		},
		{
			name: "a render that fails",
			setup: func(t *testing.T, l *layer) []string {
				l.release(l.key, alpha, "v0.5.0", "", map[string]string{"alpha.cue": "package alpha\n\nconfigMap: \"gone\"\n"})
				return []string{"--site", l.site, "alpha"}
			},
			want: "could not run holos render platform",
		},
		{
			name: "a site with a higher version",
			setup: func(t *testing.T, l *layer) []string {
				write(t, l.site, map[string]string{"cue.mod/module.cue": moduleCUE("example.com/site@v0", deps(alpha, "v0.3.0", meta, "v0.1.0", other, "v0.1.0"))})
				return []string{"--site", l.site, "alpha@v0.2.0"}
			},
			want: "the site uses " + alpha + ".3.0, so its test does not cover " + alpha + ".2.0",
		},
		{
			name: "a site without the meta-package",
			setup: func(t *testing.T, l *layer) []string {
				write(t, l.site, map[string]string{"cue.mod/module.cue": moduleCUE("example.com/site@v0", "")})
				return []string{"--site", l.site, "alpha"}
			},
			want: "does not use " + meta,
		},
		{
			name: "no test",
			setup: func(t *testing.T, l *layer) []string {
				return []string{"--site", l.site, "--test", "test/none.sh", "alpha"}
			},
			want: "could not find the test of the site",
		},
		{
			name: "an older version",
			setup: func(t *testing.T, l *layer) []string {
				write(t, l.meta, map[string]string{"cue.mod/module.cue": strings.Replace(l.moduleFile(), `v: "v0.1.0"`, `v: "v0.3.0"`, 1)})
				return []string{"--site", l.site, "alpha@v0.2.0"}
			},
			want: alpha + ".2.0 is older than v0.3.0",
		},
		{
			name: "a component that it does not have",
			setup: func(t *testing.T, l *layer) []string {
				return []string{"--site", l.site, "beta"}
			},
			want: meta + " does not depend on beta",
		},
		{
			name: "a site and no meta-package",
			setup: func(t *testing.T, l *layer) []string {
				l.meta = l.site
				return []string{"--site", l.site, "alpha"}
			},
			want: "is not a meta-package",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := newLayer(t)
			args := tt.setup(t, l)
			t.Setenv("TMPDIR", t.TempDir())
			before := l.moduleFile()
			_, stderr, err := moduleCommand(t, l.meta, append([]string{"update"}, args...)...)
			// Some reasons are in the output of a program that it ran.
			if err == nil || !strings.Contains(err.Error()+stderr, tt.want) {
				t.Errorf("got the error %v and %s, want %q", err, stderr, tt.want)
			}
			if after := l.moduleFile(); after != before {
				t.Errorf("the module file changed to %s", after)
			}
			if left, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil || len(left) > 0 {
				t.Errorf("got %v and %v, want no copies", left, err)
			}
		})
	}
}

// TestUpdateUntested records the test of a version that the meta-package has
// already, as after cue mod get.  CUE_REGISTRY names the meta-package itself.
func TestUpdateUntested(t *testing.T) {
	l := newLayer(t)
	all := os.Getenv("CUE_REGISTRY")
	t.Setenv("CUE_REGISTRY", strings.TrimSuffix(meta, "@v0")+"="+all+","+all)
	write(t, l.meta, map[string]string{"cue.mod/module.cue": strings.Replace(l.moduleFile(), `v: "v0.1.0"`, `v: "v0.3.0"`, 1)})
	_, stderr, err := moduleCommand(t, l.meta, "update", "--site", l.site, "alpha")
	if err != nil {
		t.Fatal(err, stderr)
	}
	wantText(t, l.moduleFile(), tested("v0.3.0", l.digest["v0.3.0"]))
}
