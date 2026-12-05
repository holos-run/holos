package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	core "github.com/holos-run/holos/api/core/v1beta1"
)

// The worked example of doc/design/v1beta1/manifest.md.
const (
	exampleValkey = `---
# Source: valkey/templates/configmap.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: valkey
data:
  maxmemory: "256mb"
`
	exampleLegacy = `apiVersion: v1
kind: Namespace
metadata:
  name: legacy
`
	exampleIdentity = "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78"
	exampleTree     = "af80da0e5fcde35aa364d065430149892487a2f71d7396adfcf7c042a9f40bae"
	exampleSidecar  = "a10f5fe38a276ddb55d4a9720f19c40e6fe15edd7d874bb8c02fff145e4c7aa3  holos.manifest.json\n"
	exampleManifest = `{
  "apiVersion": "v1beta1",
  "kind": "Manifest",
  "tree": "af80da0e5fcde35aa364d065430149892487a2f71d7396adfcf7c042a9f40bae",
  "entries": [
    {
      "path": "clusters/east/components/legacy/legacy.gen.yaml",
      "digest": {
        "sha256": "98030662fb34d155edfdd255f7102b9b150a5c7fdd2e8802e2301a9c77d1056c"
      },
      "component": "east:legacy"
    },
    {
      "path": "clusters/east/components/valkey/valkey.gen.yaml",
      "digest": {
        "sha256": "b58fe32da957b7066543a116e065dc69ba1fe83ab23def14c24be4303df001d7"
      },
      "component": "east:valkey",
      "task": "east:valkey:helm",
      "identity": "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78"
    },
    {
      "path": "clusters/west/components/valkey/valkey.gen.yaml",
      "digest": {
        "sha256": "b58fe32da957b7066543a116e065dc69ba1fe83ab23def14c24be4303df001d7"
      },
      "component": "west:valkey",
      "task": "west:valkey:helm",
      "identity": "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78"
    }
  ]
}
`
)

// exampleEntries returns the entries of the worked example, out of order, with
// the digests computed from the file bytes of the example.
func exampleEntries() []core.ManifestEntry {
	valkey := core.Digest{SHA256: FileDigest([]byte(exampleValkey))}
	return []core.ManifestEntry{
		{Path: "clusters/west/components/valkey/valkey.gen.yaml", Digest: valkey, Component: "west:valkey", Task: "west:valkey:helm", Identity: exampleIdentity},
		{Path: "clusters/east/components/valkey/valkey.gen.yaml", Digest: valkey, Component: "east:valkey", Task: "east:valkey:helm", Identity: exampleIdentity},
		{Path: "clusters/east/components/legacy/legacy.gen.yaml", Digest: core.Digest{SHA256: FileDigest([]byte(exampleLegacy))}, Component: "east:legacy"},
	}
}

func TestWorkedExample(t *testing.T) {
	m, err := New(exampleEntries())
	if err != nil {
		t.Fatal(err)
	}
	if m.Tree != exampleTree {
		t.Errorf("tree: have %s want %s", m.Tree, exampleTree)
	}
	data, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != exampleManifest {
		t.Errorf("manifest bytes differ:\nhave:\n%s\nwant:\n%s", data, exampleManifest)
	}
	if got := string(Sidecar(data)); got != exampleSidecar {
		t.Errorf("sidecar: have %q want %q", got, exampleSidecar)
	}

	// Decode gives back the same manifest.
	back, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Encode(back)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != exampleManifest {
		t.Errorf("decode and encode changed the bytes:\n%s", again)
	}
}

func TestEmpty(t *testing.T) {
	m, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	const emptyTree = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if m.Tree != emptyTree {
		t.Errorf("tree: have %s want %s", m.Tree, emptyTree)
	}
	data, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"apiVersion\": \"v1beta1\",\n  \"kind\": \"Manifest\",\n  \"tree\": \"" + emptyTree + "\",\n  \"entries\": []\n}\n"
	if string(data) != want {
		t.Errorf("have %q want %q", data, want)
	}
}

// lineSep is U+2028, which encoding/json escapes even without HTML escaping.
const lineSep = "\u2028"

func TestEscaping(t *testing.T) {
	digest := core.Digest{SHA256: FileDigest(nil)}
	m, err := New([]core.ManifestEntry{{Path: "a<b>&\"c" + lineSep + ".yaml", Digest: digest, Component: "x&y"}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"path": "a<b>&\"c\u2028.yaml"`) {
		t.Errorf("path not escaped as F2 says:\n%s", data)
	}
	if !strings.Contains(string(data), `"component": "x&y"`) {
		t.Errorf("component escaped:\n%s", data)
	}
}

func TestCheckPath(t *testing.T) {
	good := []string{"a", "a/b.yaml", "a b/c", "..a/b", "a/.b", "é/ü.yaml"}
	for _, p := range good {
		if err := CheckPath(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	bad := []string{"", ".", "./a", "a/", "/a", "a//b", "a/./b", "..", "../a", "a/../b", "a\\b", "a\nb", "a\x00b", "a\tb", "a\x7fb", "a\x1fb", "\xff"}
	for _, p := range bad {
		if err := CheckPath(p); err == nil {
			t.Errorf("%q: want error", p)
		}
	}
}

func TestNewRejects(t *testing.T) {
	digest := core.Digest{SHA256: FileDigest(nil)}
	for name, entries := range map[string][]core.ManifestEntry{
		"duplicate": {{Path: "a", Digest: digest, Component: "x"}, {Path: "a", Digest: digest, Component: "y"}},
		"reserved":  {{Path: Name, Digest: digest, Component: "x"}},
		"sidecar":   {{Path: SidecarName, Digest: digest, Component: "x"}},
		"under":     {{Path: Name + "/a", Digest: digest, Component: "x"}},
		"digest":    {{Path: "a", Digest: core.Digest{SHA256: strings.ToUpper(digest.SHA256)}, Component: "x"}},
		"component": {{Path: "a", Digest: digest}},
		"path":      {{Path: "a\\b", Digest: digest, Component: "x"}},
		"prefix":    {{Path: "a", Digest: digest, Component: "x"}, {Path: "a-b", Digest: digest, Component: "x"}, {Path: "a/b", Digest: digest, Component: "y"}},
		"temp":      {{Path: Name + ".holos-new", Digest: digest, Component: "x"}},
	} {
		if _, err := New(entries); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestDecodeRejects(t *testing.T) {
	for name, data := range map[string]string{
		"not json":   "nope",
		"kind":       `{"apiVersion":"v1beta1","kind":"TaskSet","tree":"","entries":[]}`,
		"version":    `{"apiVersion":"v1","kind":"Manifest","tree":"","entries":[]}`,
		"unknown":    `{"apiVersion":"v1beta1","kind":"Manifest","tree":"","entries":[],"extra":1}`,
		"trailing":   `{"apiVersion":"v1beta1","kind":"Manifest","tree":"","entries":[]} {}`,
		"dot-dot":    `{"apiVersion":"v1beta1","kind":"Manifest","tree":"","entries":[{"path":"../a","digest":{"sha256":"` + FileDigest(nil) + `"},"component":"x"}]}`,
		"absolute":   `{"apiVersion":"v1beta1","kind":"Manifest","tree":"","entries":[{"path":"/etc/passwd","digest":{"sha256":"` + FileDigest(nil) + `"},"component":"x"}]}`,
		"manifest":   `{"apiVersion":"v1beta1","kind":"Manifest","tree":"","entries":[{"path":"holos.manifest.json","digest":{"sha256":"` + FileDigest(nil) + `"},"component":"x"}]}`,
		"twice":      `{"apiVersion":"v1beta1","kind":"Manifest","tree":"","entries":[{"path":"a","digest":{"sha256":"` + FileDigest(nil) + `"},"component":"x"},{"path":"a","digest":{"sha256":"` + FileDigest(nil) + `"},"component":"y"}]}`,
		"dup key":    `{"apiVersion":"v1beta1","kind":"Manifest","kind":"Manifest","tree":"","entries":[]}`,
		"case":       `{"apiVersion":"v1beta1","Kind":"Manifest","tree":"","entries":[]}`,
		"entry case": `{"apiVersion":"v1beta1","kind":"Manifest","tree":"","entries":[{"Path":"a","digest":{"sha256":"` + FileDigest(nil) + `"},"component":"x"}]}`,
		"prefix":     `{"apiVersion":"v1beta1","kind":"Manifest","tree":"","entries":[{"path":"a","digest":{"sha256":"` + FileDigest(nil) + `"},"component":"x"},{"path":"a/b","digest":{"sha256":"` + FileDigest(nil) + `"},"component":"x"}]}`,
		"bad digest": `{"apiVersion":"v1beta1","kind":"Manifest","tree":"","entries":[{"path":"a","digest":{"sha256":"abc"},"component":"x"}]}`,
	} {
		if _, err := Decode([]byte(data)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestReadWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "deploy")

	// No write-to directory, then no manifest: a first render.
	if prev, err := Read(dir); err != nil || prev != nil {
		t.Fatalf("missing dir: have %v, %v", prev, err)
	}

	m, err := New(exampleEntries())
	if err != nil {
		t.Fatal(err)
	}
	data, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, data); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, Name))
	if err != nil || string(got) != exampleManifest {
		t.Fatalf("manifest: %v\n%s", err, got)
	}
	got, err = os.ReadFile(filepath.Join(dir, SidecarName))
	if err != nil || string(got) != exampleSidecar {
		t.Fatalf("sidecar: %v %q", err, got)
	}
	if _, err := os.Lstat(filepath.Join(dir, Name+newSuffix)); !os.IsNotExist(err) {
		t.Errorf("temporary file left: %v", err)
	}

	prev, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !prev.SidecarMatches || !prev.TreeMatches || len(prev.Manifest.Entries) != 3 {
		t.Errorf("previous: %+v", prev)
	}

	// A manifest that does not decode fails, and says not to delete it.
	if err := os.WriteFile(filepath.Join(dir, Name), []byte("{"), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil || !strings.Contains(err.Error(), "restore it with git checkout") || !strings.Contains(err.Error(), "do not delete it") {
		t.Errorf("bad manifest: %v", err)
	}
	// A manifest with git conflict markers says how to resolve the conflict.
	conflict := "<<<<<<< HEAD\n" + exampleManifest + "=======\n" + exampleManifest + ">>>>>>> other\n"
	if err := os.WriteFile(filepath.Join(dir, Name), []byte(conflict), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil || !strings.Contains(err.Error(), "has git conflict markers") || !strings.Contains(err.Error(), "git checkout --ours") {
		t.Errorf("conflict: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, Name), []byte(exampleManifest), 0o666); err != nil {
		t.Fatal(err)
	}

	// A sidecar that does not match is reported, not an error.
	if err := os.WriteFile(filepath.Join(dir, SidecarName), []byte("x\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if prev, err := Read(dir); err != nil || prev.SidecarMatches || prev.SidecarMissing {
		t.Errorf("bad sidecar: %+v %v", prev, err)
	}

	require := func(ok bool, msg string) {
		t.Helper()
		if !ok {
			t.Fatal(msg)
		}
	}
	require(os.Remove(filepath.Join(dir, SidecarName)) == nil, "remove sidecar")
	prev, err = Read(dir)
	require(err == nil && prev.SidecarMissing && !prev.SidecarMatches, "missing sidecar")

	// A manifest that does not parse is an error naming the file.
	if err := os.WriteFile(filepath.Join(dir, Name), []byte("{"), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil || !strings.Contains(err.Error(), filepath.Join(dir, Name)) {
		t.Errorf("bad manifest: %v", err)
	}
}
