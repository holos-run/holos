package modcheck_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelabs.dev/go/oci/ociregistry/ocimem"
	"cuelabs.dev/go/oci/ociregistry/ociserver"
	"cuelang.org/go/mod/modcache"
	"cuelang.org/go/mod/modregistry"
	"cuelang.org/go/mod/module"
	"cuelang.org/go/mod/modzip"
	"github.com/holos-run/holos/internal/cli"
	"github.com/holos-run/holos/internal/cli/render"
	"github.com/holos-run/holos/internal/component"
	"github.com/holos-run/holos/internal/cue"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/modcheck"
	"github.com/holos-run/holos/internal/platform"
)

// registry is a registry of small modules on this computer.
type registry struct {
	t   *testing.T
	mem ociregistry.Interface
}

// newRegistry starts a registry and points CUE and its cache at new places.
func newRegistry(t *testing.T) *registry {
	r := &registry{t: t, mem: ocimem.New()}
	srv := httptest.NewServer(ociserver.New(r.mem, nil))
	t.Cleanup(srv.Close)
	t.Setenv("CUE_REGISTRY", strings.TrimPrefix(srv.URL, "http://")+"+insecure")
	cache := t.TempDir()
	t.Cleanup(func() { _ = modcache.RemoveAll(cache) }) // CUE makes it read-only
	t.Setenv("CUE_CACHE_DIR", cache)
	return r
}

// push publishes a module and returns the digest.  Header goes into its module
// file.
func (r *registry) push(path, version, header string, files map[string]string) string {
	r.t.Helper()
	dir := r.t.TempDir()
	write(r.t, dir, files)
	write(r.t, dir, map[string]string{"cue.mod/module.cue": moduleCUE(path, header)})
	mv := module.MustNewVersion(path, version)
	var zip bytes.Buffer
	must(r.t, modzip.CreateFromDir(&zip, mv, dir))
	c := modregistry.NewClient(r.mem)
	must(r.t, c.PutModule(r.t.Context(), mv, bytes.NewReader(zip.Bytes()), int64(zip.Len())))
	return r.digest(path, version)
}

func (r *registry) digest(path, version string) string {
	r.t.Helper()
	mv := module.MustNewVersion(path, version)
	desc, err := r.mem.ResolveTag(r.t.Context(), mv.BasePath(), version)
	must(r.t, err)
	return string(desc.Digest)
}

// sign adds a signature of the digest that names the module path and the
// version.
func (r *registry) sign(k *ecdsa.PrivateKey, digest, path, version string) {
	r.t.Helper()
	repo, _, _ := strings.Cut(path, "@")
	r.attach(repo, digest, r.bundle(k, digest, path, version))
}

// bundle returns a signature in the form that cosign 3 writes.
func (r *registry) bundle(k *ecdsa.PrivateKey, digest, path, version string) string {
	r.t.Helper()
	payload := fmt.Sprintf(`{"_type":"https://in-toto.io/Statement/v1","subject":[{"digest":{"sha256":%q},"annotations":{"module":%q,"version":%q}}],"predicateType":"https://sigstore.dev/cosign/sign/v1","predicate":{}}`,
		strings.TrimPrefix(digest, "sha256:"), path, version)
	const payloadType = "application/vnd.in-toto+json"
	hash := sha256.Sum256(fmt.Appendf(nil, "DSSEv1 %d %s %d %s", len(payloadType), payloadType, len(payload), payload))
	sig, err := ecdsa.SignASN1(rand.Reader, k, hash[:])
	must(r.t, err)
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf(`{"dsseEnvelope":{"payload":%q,"payloadType":%q,"signatures":[{"sig":%q}]}}`,
		b64([]byte(payload)), payloadType, b64(sig))
}

// attach stores a signature bundle as a referrer of the digest.
func (r *registry) attach(repo, digest, bundle string) {
	r.t.Helper()
	const bundleType = "application/vnd.dev.sigstore.bundle.v0.3+json"
	const manifestType = "application/vnd.oci.image.manifest.v1+json"
	subject, err := r.mem.ResolveManifest(r.t.Context(), repo, ociregistry.Digest(digest))
	must(r.t, err)
	push := func(mediaType, data string) ociregistry.Descriptor {
		desc := ociregistry.Descriptor{
			MediaType: mediaType,
			Size:      int64(len(data)),
			Digest:    ociregistry.Digest(fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(data)))),
		}
		_, err := r.mem.PushBlob(r.t.Context(), repo, desc, strings.NewReader(data))
		must(r.t, err)
		return desc
	}
	manifest, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     manifestType,
		"artifactType":  bundleType,
		"config":        push("application/vnd.oci.empty.v1+json", "{}"),
		"layers":        []any{push(bundleType, bundle)},
		"subject":       subject,
	})
	must(r.t, err)
	_, err = r.mem.PushManifest(r.t.Context(), repo, "", manifest, manifestType)
	must(r.t, err)
}

// release pushes and signs a module.
func (r *registry) release(k *ecdsa.PrivateKey, path, version, header string, files map[string]string) string {
	r.t.Helper()
	digest := r.push(path, version, header, files)
	r.sign(k, digest, path, version)
	return digest
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	return k
}

// keyLine returns a line of holos.keys.
func keyLine(t *testing.T, path string, k *ecdsa.PrivateKey) string {
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	must(t, err)
	return path + " " + base64.StdEncoding.EncodeToString(der) + "\n"
}

func moduleCUE(path, header string) string {
	return fmt.Sprintf("module: %q\nlanguage: version: \"v0.17.0\"\nsource: kind: \"self\"\n%s\n", path, header)
}

// deps returns the deps of a module file, from pairs of a path and a version.
func deps(pairs ...string) string {
	var s strings.Builder
	for i := 0; i < len(pairs); i += 2 {
		fmt.Fprintf(&s, "deps: %q: v: %q\n", pairs[i], pairs[i+1])
	}
	return s.String()
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		name = filepath.Join(dir, name)
		must(t, os.MkdirAll(filepath.Dir(name), 0o777))
		must(t, os.WriteFile(name, []byte(data), 0o666))
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// newSite makes a site with the header in its module file, and holos.keys.
func newSite(t *testing.T, header, keys string) string {
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"cue.mod/module.cue": moduleCUE("example.com/site@v0", header),
		modcheck.KeysFile:    "# The keys of the test.\n" + keys,
	})
	return dir
}

const (
	alpha = "packages.example.com/alpha@v0"
	beta  = "packages.example.com/beta@v0"
	meta  = "packages.example.com/meta@v0"
	tree  = "packages.example.com/..."

	// The shared module, with two major versions.
	shared0    = "packages.holos.run/package@v0"
	shared1    = "packages.holos.run/package@v1"
	sharedTree = "packages.holos.run/..."
)

// upstream is the custom block that the holospkg converter writes.
const upstream = `custom: "holos.run/package@v0": upstream: version: "1.48.2"` + "\n"

// supports is the custom block of a meta-package that supports alpha.
func supports(alphaFields string) string {
	return fmt.Sprintf("custom: \"holos.run/meta-package@v0\": components: %q: {%s}\n", alpha, alphaFields)
}

func tested(version, digest string) string {
	return fmt.Sprintf("tested: {version: %q, digest: %q}", version, digest)
}

func TestCheck(t *testing.T) {
	otherDigest := "sha256:" + strings.Repeat("0", 64)
	tests := []struct {
		name string
		// setup makes the modules and returns the site.
		setup   func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string
		problem string // in the problems or the error, "" to pass
		warning string // in the warnings
	}{
		{
			name: "tested version and digest",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				d := r.release(k, alpha, "v0.1.0", upstream, nil)
				r.release(k, meta, "v0.1.0", deps(alpha, "v0.1.0")+supports(`upstream: {min: "1.45.0", before: "1.49.0"}, `+tested("v0.1.0", d)), nil)
				return newSite(t, deps(alpha, "v0.1.0", meta, "v0.1.0"), keyLine(t, tree, k))
			},
		},
		{
			name: "untested version in range, in a site",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.2.0", upstream, nil)
				r.release(k, meta, "v0.1.0", deps(alpha, "v0.1.0")+supports(tested("v0.1.0", otherDigest)), nil)
				return newSite(t, deps(alpha, "v0.2.0", meta, "v0.1.0"), keyLine(t, tree, k))
			},
			warning: alpha + ".2.0: " + meta + " did not test this version",
		},
		{
			name: "untested version in range, in the meta-package's own release",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.2.0", upstream, nil)
				return newSite(t, deps(alpha, "v0.2.0")+supports(tested("v0.1.0", otherDigest)), keyLine(t, tree, k))
			},
			problem: "example.com/site@v0 did not test this version",
		},
		{
			name: "upstream version out of range",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", upstream, nil)
				r.release(k, meta, "v0.1.0", deps(alpha, "v0.1.0")+supports(`upstream: {min: "1.45.0", before: "1.48.0"}`), nil)
				return newSite(t, deps(alpha, "v0.1.0", meta, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: meta + ` supports the upstream versions from 1.45.0 to before 1.48.0, and this one has "1.48.2"`,
		},
		{
			name: "package version out of range",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.3.0", "", nil)
				r.release(k, meta, "v0.1.0", deps(alpha, "v0.1.0")+supports(`package: {min: "v0.1.0", before: "v0.3.0"}`), nil)
				return newSite(t, deps(alpha, "v0.3.0", meta, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: meta + " supports the package versions from v0.1.0 to before v0.3.0",
		},
		{
			name: "upstream range for a package without upstream",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", "", nil)
				r.release(k, meta, "v0.1.0", deps(alpha, "v0.1.0")+supports(`upstream: {min: "1.45.0", before: "1.49.0"}`), nil)
				return newSite(t, deps(alpha, "v0.1.0", meta, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: `and this one has ""`,
		},
		{
			name: "misspelled range",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", upstream, nil)
				r.release(k, meta, "v0.1.0", deps(alpha, "v0.1.0")+supports(`upstrem: {min: "1.45.0", before: "1.49.0"}`), nil)
				return newSite(t, deps(alpha, "v0.1.0", meta, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: "upstrem",
		},
		{
			name: "below a stated minimum",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", "", nil)
				r.release(k, beta, "v0.1.0", deps(alpha, "v0.2.0"), nil)
				return newSite(t, deps(alpha, "v0.1.0", beta, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: beta + " asks for v0.2.0 or later",
		},
		{
			name: "two major versions",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", "", nil)
				r.release(k, "packages.example.com/alpha@v1", "v1.0.0", "", nil)
				return newSite(t, deps(alpha, "v0.1.0", "packages.example.com/alpha@v1", "v1.0.0"), keyLine(t, tree, k))
			},
			problem: "packages.example.com/alpha: two major versions, v0.1.0 and v1.0.0",
		},
		{
			name: "another major version than the meta-package supports",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				d := r.release(k, alpha, "v0.1.0", "", nil)
				r.release(k, "packages.example.com/alpha@v1", "v1.0.0", "", nil)
				r.release(k, meta, "v0.1.0", deps(alpha, "v0.1.0")+supports(tested("v0.1.0", d)), nil)
				return newSite(t, deps("packages.example.com/alpha@v1", "v1.0.0", meta, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: "two major versions, since " + meta + " asks for packages.example.com/alpha@v0.1.0",
		},
		{
			name: "two major versions of the shared module",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, shared0, "v0.1.0", "", nil)
				r.release(k, shared1, "v1.0.0", "", nil)
				r.release(k, alpha, "v0.1.0", deps(shared0, "v0.1.0"), nil)
				r.release(k, beta, "v0.1.0", deps(shared1, "v1.0.0"), nil)
				return newSite(t, deps(shared0, "v0.1.0", shared1, "v1.0.0", alpha, "v0.1.0", beta, "v0.1.0"), keyLine(t, tree, k)+keyLine(t, sharedTree, k))
			},
		},
		{
			name: "another major version of the shared module than a package asks for",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, shared1, "v1.0.0", "", nil)
				r.release(k, alpha, "v0.1.0", deps(shared0, "v0.1.0"), nil)
				return newSite(t, deps(shared1, "v1.0.0", alpha, "v0.1.0"), keyLine(t, tree, k)+keyLine(t, sharedTree, k))
			},
		},
		{
			name: "two major versions of the shared module, one without a signature",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, shared0, "v0.1.0", "", nil)
				r.push(shared1, "v1.0.0", "", nil)
				return newSite(t, deps(shared0, "v0.1.0", shared1, "v1.0.0"), keyLine(t, sharedTree, k))
			},
			problem: "packages.holos.run/package@v1.0.0: no signature",
		},
		{
			name: "two major versions of the shared module, one below a stated minimum",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, shared0, "v0.1.0", "", nil)
				r.release(k, shared1, "v1.0.0", "", nil)
				r.release(k, beta, "v0.1.0", deps(shared1, "v1.1.0"), nil)
				return newSite(t, deps(shared0, "v0.1.0", shared1, "v1.0.0", beta, "v0.1.0"), keyLine(t, tree, k)+keyLine(t, sharedTree, k))
			},
			problem: "packages.holos.run/package@v1.0.0: " + beta + " asks for v1.1.0 or later",
		},
		{
			name: "two major versions of a module below the path of the shared module",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, "packages.holos.run/package/sub@v0", "v0.1.0", "", nil)
				r.release(k, "packages.holos.run/package/sub@v1", "v1.0.0", "", nil)
				return newSite(t, deps("packages.holos.run/package/sub@v0", "v0.1.0", "packages.holos.run/package/sub@v1", "v1.0.0"), keyLine(t, sharedTree, k))
			},
			problem: "packages.holos.run/package/sub: two major versions, v0.1.0 and v1.0.0",
		},
		{
			name: "tested version with another digest",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", "", nil)
				r.release(k, meta, "v0.1.0", deps(alpha, "v0.1.0")+supports(tested("v0.1.0", otherDigest)), nil)
				return newSite(t, deps(alpha, "v0.1.0", meta, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: meta + " tested it with the digest " + otherDigest,
		},
		{
			name: "digest differs from holos.sum",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", "", nil)
				site := newSite(t, deps(alpha, "v0.1.0"), keyLine(t, tree, k))
				res, err := modcheck.Check(t.Context(), site)
				must(t, err)
				if len(res.Problems) > 0 {
					t.Fatal(res.Problems)
				}
				// The same version again, with other content and a good signature.
				must(t, r.mem.DeleteTag(t.Context(), "packages.example.com/alpha", "v0.1.0"))
				r.release(k, alpha, "v0.1.0", "", map[string]string{"new.cue": "package alpha\n"})
				return site
			},
			problem: "and cue.mod/holos.sum has sha256:",
		},
		{
			name: "no signature",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.push(alpha, "v0.1.0", "", nil)
				return newSite(t, deps(alpha, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: "no signature",
		},
		{
			name: "signed by another key",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(newKey(t), alpha, "v0.1.0", "", nil)
				return newSite(t, deps(alpha, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: "signed by a key that cue.mod/holos.keys does not trust",
		},
		{
			name: "signed by the key of the tree and not of the path",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", "", nil)
				return newSite(t, deps(alpha, "v0.1.0"), keyLine(t, tree, k)+keyLine(t, "packages.example.com/alpha", newKey(t)))
			},
			problem: "signed by a key that cue.mod/holos.keys does not trust",
		},
		{
			name: "no key for the path",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", "", nil)
				return newSite(t, deps(alpha, "v0.1.0"), keyLine(t, "packages.example.com/alph", k))
			},
			problem: "cue.mod/holos.keys has no key for it",
		},
		{
			name: "one of two keys, and a bad signature beside the good one",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				d := r.push(alpha, "v0.1.0", "", nil)
				r.attach("packages.example.com/alpha", d, "{}")
				r.sign(k, d, alpha, "v0.1.0")
				return newSite(t, deps(alpha, "v0.1.0"), keyLine(t, tree, newKey(t))+keyLine(t, tree, k))
			},
		},
		{
			name: "an old version served as a newer one",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", "", nil)
				rd, err := r.mem.GetTag(t.Context(), "packages.example.com/alpha", "v0.1.0")
				must(t, err)
				var data bytes.Buffer
				_, err = data.ReadFrom(rd)
				must(t, err)
				_, err = r.mem.PushManifest(t.Context(), "packages.example.com/alpha", "v0.2.0", data.Bytes(), rd.Descriptor().MediaType)
				must(t, err)
				return newSite(t, deps(alpha, "v0.2.0"), keyLine(t, tree, k))
			},
			problem: `the version "v0.1.0"`,
		},
		{
			name: "a signature for another path",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				d := r.push(alpha, "v0.1.0", "", nil)
				repo, _, _ := strings.Cut(alpha, "@")
				r.attach(repo, d, r.bundle(k, d, beta, "v0.1.0"))
				return newSite(t, deps(alpha, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: `the signature is for the module "packages.example.com/beta@v0"`,
		},
		{
			name: "a signature for another digest",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				d := r.push(alpha, "v0.1.0", "", nil)
				repo, _, _ := strings.Cut(alpha, "@")
				r.attach(repo, d, r.bundle(k, otherDigest, alpha, "v0.1.0"))
				return newSite(t, deps(alpha, "v0.1.0"), keyLine(t, tree, k))
			},
			problem: "the signature is for the digest " + otherDigest,
		},
		{
			name: "a replaced module",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				r.release(k, alpha, "v0.1.0", "", nil)
				site := newSite(t, deps(alpha, "v0.1.0"), keyLine(t, tree, k))
				write(t, site, map[string]string{"cue.mod/local-module.cue": deps(alpha, "v0.1.0")})
				return site
			},
			problem: "local-module.cue can replace a module",
		},
		{
			name: "a vendored package",
			setup: func(t *testing.T, r *registry, k *ecdsa.PrivateKey) string {
				site := newSite(t, "", keyLine(t, tree, k))
				write(t, site, map[string]string{"cue.mod/pkg/packages.example.com/alpha/alpha.cue": "package alpha\n"})
				return site
			},
			problem: "has CUE that is not checked",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			site := tt.setup(t, newRegistry(t), newKey(t))
			sumFile := filepath.Join(site, modcheck.SumFile)
			before, _ := os.ReadFile(sumFile)
			res, err := modcheck.Check(t.Context(), site)
			if err != nil {
				res = &modcheck.Result{Problems: []string{err.Error()}}
			}
			problems, warnings := strings.Join(res.Problems, "\n"), strings.Join(res.Warnings, "\n")
			if tt.problem == "" && problems != "" || !strings.Contains(problems, tt.problem) {
				t.Errorf("got the problems %q, want %q", problems, tt.problem)
			}
			if tt.warning == "" && warnings != "" || !strings.Contains(warnings, tt.warning) {
				t.Errorf("got the warnings %q, want %q", warnings, tt.warning)
			}
			after, _ := os.ReadFile(sumFile)
			if changed := !bytes.Equal(before, after); changed != (tt.problem == "") {
				t.Errorf("holos.sum changed: %v, with the problem %q", changed, tt.problem)
			}
		})
	}
}

// typeMeta makes a directory of a site a v1beta1 component.
const typeMeta = `@extern(embed)
package holos

import "encoding/json"

holos: _ @embed(file=typemeta.yaml)
holos: {
	_buildContext: string | *"{}" @tag(holos_build_context, type=string)
	buildContext: json.Unmarshal(_buildContext)
}

// The render sets these tags.
_tags: {
	name:        string | *"" @tag(holos_component_name)
	path:        string | *"" @tag(holos_component_path)
	labels:      string | *"" @tag(holos_component_labels)
	annotations: string | *"" @tag(holos_component_annotations)
}
`

// componentCUE is a component that renders the ConfigMap of a package, such as
// alpha.
func componentCUE(pkg, name, configMap string) string {
	return fmt.Sprintf(`package holos

import "packages.example.com/%[3]s"

holos: {
	metadata: name: %[1]q
	spec: tasks: {
		resources: {
			kind:   "Resources"
			output: "out.yaml"
			"resources": ConfigMap: %[2]q: %[3]s.configMap & {metadata: name: %[2]q}
		}
		deploy: {
			kind: "Artifact"
			inputs: ["out.yaml"]
			artifact: path: "components/%[1]s/%[1]s.gen.yaml"
		}
	}
}
`, name, configMap, pkg)
}

// newPlatform makes a site with two components, one and two, that import
// alpha, and releases alpha.
func newPlatform(t *testing.T, configMapOfTwo string) string {
	r, k := newRegistry(t), newKey(t)
	r.release(k, alpha, "v0.1.0", "", map[string]string{
		"alpha.cue": `@extern(embed)
package alpha

configMap: _ @embed(file=configmap.yaml)
configMap: metadata: name: string
`,
		"configmap.yaml": "apiVersion: v1\nkind: ConfigMap\ndata:\n  from: signed\n",
	})
	site := newSite(t, deps(alpha, "v0.1.0"), keyLine(t, tree, k))
	writePlatform(t, site, map[string]string{
		"one": componentCUE("alpha", "one", "one"),
		"two": componentCUE("alpha", "two", configMapOfTwo),
	})
	return site
}

// writePlatform writes a platform with the components one and two to the site,
// from the CUE of each, and changes to its directory.
func writePlatform(t *testing.T, site string, components map[string]string) {
	t.Helper()
	files := map[string]string{
		"platform/typemeta.yaml": "apiVersion: v1beta1\nkind: Platform\n",
		"platform/platform.cue": `package holos

holos: {
	apiVersion: "v1beta1"
	kind:       "Platform"
	metadata: name: "test"
	spec: components: {
		one: {name: "one", path: "components/one"}
		two: {name: "two", path: "components/two", labels: cluster: "b"}
	}
}
`}
	for name, component := range components {
		dir := "components/" + name + "/"
		files[dir+"typemeta.yaml"] = "apiVersion: v1beta1\nkind: TaskSet\n"
		files[dir+"typemeta.cue"] = typeMeta
		files[dir+name+".cue"] = component
	}
	write(t, site, files)
	t.Chdir(site)
}

func moduleCheck(t *testing.T, args ...string) (stderr string, err error) {
	var out bytes.Buffer
	cfg := platform.NewConfig()
	cfg.Stdout, cfg.Stderr = &out, &out
	cmd := cli.NewModuleCmd(cfg)
	cmd.SetArgs(append([]string{"check"}, args...))
	err = cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func renderPlatform(t *testing.T, args ...string) error {
	cmd := render.NewRenderPlatformCommand(holos.New(), platform.NewConfig())
	cmd.SetArgs(args)
	return cmd.ExecuteContext(t.Context())
}

func wantError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("got the error %v, want %q", err, want)
	}
}

func TestRender(t *testing.T) {
	site := newPlatform(t, "two")
	out := filepath.Join(site, "deploy/components/one/one.gen.yaml")

	// Without holos.sum the site renders as before.
	must(t, renderPlatform(t))
	want, err := os.ReadFile(out)
	must(t, err)

	msg, err := moduleCheck(t)
	if err != nil {
		t.Fatal(err, msg)
	}
	must(t, os.RemoveAll("deploy"))
	must(t, renderPlatform(t))
	got, err := os.ReadFile(out)
	must(t, err)
	if !bytes.Equal(got, want) || !strings.Contains(string(got), "signed") {
		t.Errorf("got %s, want %s", got, want)
	}

	// A wrong digest alone changes nothing that the render uses, since it
	// compares the content.  The check compares it with the registry.
	sum, err := os.ReadFile(modcheck.SumFile)
	must(t, err)
	must(t, os.WriteFile(modcheck.SumFile, regexp.MustCompile(`sha256:[0-9a-f]{64}`).ReplaceAll(sum, []byte("sha256:"+strings.Repeat("0", 64))), 0o666))
	must(t, renderPlatform(t))
	if msg, err := moduleCheck(t); err == nil || !strings.Contains(msg, "the registry has the digest") {
		t.Errorf("got the error %v and %q, want a wrong digest", err, msg)
	}
	must(t, os.WriteFile(modcheck.SumFile, sum, 0o666))

	// Change a file that the module embeds, in CUE's cache.
	cached := filepath.Join(os.Getenv("CUE_CACHE_DIR"), "mod/extract/packages.example.com/alpha@v0.1.0/configmap.yaml")
	must(t, os.Chmod(cached, 0o666)) // CUE makes it read-only
	must(t, os.WriteFile(cached, []byte("apiVersion: v1\nkind: ConfigMap\ndata:\n  from: changed\n"), 0o666))
	const changed = "packages.example.com/alpha@v0.1.0 has changed content"
	err = renderPlatform(t)
	wantError(t, err, changed)
	// The reason stands alone, without CUE's error about an import.
	if err != nil && strings.Contains(err.Error(), "cannot find package") {
		t.Errorf("got the error %v, want only the refusal", err)
	}
	_, err = moduleCheck(t)
	wantError(t, err, changed)
	// The loaders of v1alpha5 and v1alpha6 refuse it too.
	_, err = cue.BuildInstance(site, "components/one", nil)
	wantError(t, err, changed)
	_, err = component.BuildInstance(site, "components/one", nil)
	wantError(t, err, changed)

	// Without holos.sum nothing checks it, which is why the file exists.
	must(t, os.Remove(modcheck.SumFile))
	must(t, renderPlatform(t))

	must(t, os.WriteFile(modcheck.SumFile, nil, 0o666))
	wantError(t, renderPlatform(t), "packages.example.com/alpha@v0.1.0 is not in cue.mod/holos.sum")

	// A key that the site no longer trusts.
	must(t, os.WriteFile(modcheck.SumFile, sum, 0o666))
	must(t, os.WriteFile(modcheck.KeysFile, []byte(keyLine(t, tree, newKey(t))), 0o666))
	wantError(t, renderPlatform(t), "which cue.mod/holos.keys does not trust")
	must(t, os.Remove(modcheck.KeysFile))
	wantError(t, renderPlatform(t), "could not read the keys")
}

// TestRenderTwoMajorVersions renders a site whose packages use two major versions
// of the shared module.
func TestRenderTwoMajorVersions(t *testing.T) {
	r, k := newRegistry(t), newKey(t)
	for path, version := range map[string]string{shared0: "v0.1.0", shared1: "v1.0.0"} {
		r.release(k, path, version, "", map[string]string{
			"package.cue": fmt.Sprintf("package package\n\n#Data: shape: %q\n", version),
		})
	}
	for name, imports := range map[string][2]string{"alpha": {shared0, "v0.1.0"}, "beta": {shared1, "v1.0.0"}} {
		r.release(k, "packages.example.com/"+name+"@v0", "v0.1.0", deps(imports[0], imports[1]), map[string]string{
			name + ".cue": fmt.Sprintf(`package %s

import shape %q

configMap: {
	apiVersion: "v1"
	kind:       "ConfigMap"
	metadata: name: string
	data: shape.#Data
}
`, name, imports[0]+":package"),
		})
	}
	site := newSite(t, deps(alpha, "v0.1.0", beta, "v0.1.0", shared0, "v0.1.0", shared1, "v1.0.0"), keyLine(t, tree, k)+keyLine(t, sharedTree, k))
	writePlatform(t, site, map[string]string{
		"one": componentCUE("alpha", "one", "one"),
		"two": componentCUE("beta", "two", "two"),
	})

	if msg, err := moduleCheck(t); err != nil {
		t.Fatal(err, msg)
	}
	must(t, renderPlatform(t))
	for name, version := range map[string]string{"one": "v0.1.0", "two": "v1.0.0"} {
		got, err := os.ReadFile(filepath.Join("deploy/components", name, name+".gen.yaml"))
		must(t, err)
		if !strings.Contains(string(got), "shape: "+version) {
			t.Errorf("got %s, want the shape of %s", got, version)
		}
	}

	// The render checks each of the two versions.
	sum, err := os.ReadFile(modcheck.SumFile)
	must(t, err)
	for path, version := range map[string]string{shared0: "v0.1.0", shared1: "v1.0.0"} {
		line := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(path+" "+version) + ` .*\n`)
		if !line.Match(sum) {
			t.Fatalf("got no line for %s in %s", path, sum)
		}
		must(t, os.WriteFile(modcheck.SumFile, line.ReplaceAll(sum, nil), 0o666))
		wantError(t, renderPlatform(t), "packages.holos.run/package@"+version+" is not in cue.mod/holos.sum")
	}
}

func TestDuplicateObject(t *testing.T) {
	site := newPlatform(t, "one")
	const same = "ConfigMap one: the components one and two both have it"

	// Without holos.sum the site renders as before.
	must(t, renderPlatform(t))
	must(t, os.RemoveAll("deploy"))

	_, err := moduleCheck(t)
	wantError(t, err, same)
	// The components that a selector chooses.
	if msg, err := moduleCheck(t, "--selector", "cluster==b"); err != nil {
		t.Error(err, msg)
	}

	// The check wrote holos.sum, so the render stops and writes nothing.
	if !modcheck.HasSum(site) {
		t.Fatal("got no holos.sum")
	}
	wantError(t, renderPlatform(t), same)
	if _, err := os.Stat("deploy"); !os.IsNotExist(err) {
		t.Errorf("got the error %v, want no deploy directory", err)
	}
	// Nor does it change what an earlier render wrote.
	must(t, renderPlatform(t, "--selector", "cluster==b"))
	before := readTree(t, "deploy")
	wantError(t, renderPlatform(t), same)
	if after := readTree(t, "deploy"); !maps.Equal(before, after) {
		t.Errorf("got %v, want %v", after, before)
	}
}

// TestDuplicateObjectOfClusters renders the same object for two clusters.
func TestDuplicateObjectOfClusters(t *testing.T) {
	site := newPlatform(t, "one")
	for name, base := range map[string]string{"one": "clusters/a", "two": "clusters/b"} {
		file := filepath.Join(site, "components", name, name+".cue")
		data, err := os.ReadFile(file)
		must(t, err)
		must(t, os.WriteFile(file, bytes.Replace(data, []byte(`path: "components/`), []byte(`path: "`+base+`/components/`), 1), 0o666))
	}
	must(t, renderPlatform(t))
	want := readTree(t, "deploy")
	must(t, os.RemoveAll("deploy"))

	if msg, err := moduleCheck(t); err != nil {
		t.Fatal(err, msg)
	}
	must(t, renderPlatform(t))
	got := readTree(t, "deploy")
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want the output without holos.sum, %v", got, want)
	}
	if got["clusters/b/components/two/two.gen.yaml"] == "" {
		t.Errorf("got no output for cluster b: %v", got)
	}
}

func TestDuplicateObjects(t *testing.T) {
	const pod = "apiVersion: v1\nkind: Pod\nmetadata: {name: x}\n"
	file := func(component, path string) modcheck.File {
		return modcheck.File{Component: component, Name: component, Path: path, Data: []byte(pod)}
	}
	same := []string{"Pod x: the components a and b both have it"}
	tests := []struct {
		name              string
		files             []modcheck.File
		problems, skipped []string
	}{
		{"one base", []modcheck.File{file("a", "components/a/a.yaml"), file("b", "components/b/b.yaml")}, same, nil},
		{"one cluster", []modcheck.File{file("a", "east/components/a/a.yaml"), file("b", "east/components/b/sub/b.yaml")}, same, nil},
		{"a package", []modcheck.File{file("a", "a/resources.yaml"), file("b", "components/b/b.yaml")}, same, nil},
		{"a package of a cluster", []modcheck.File{file("a", "east/a/a.yaml"), file("b", "east/components/b/b.yaml")}, same, nil},
		{"packages of two clusters", []modcheck.File{file("a", "east/a/a.yaml"), file("b", "west/b/b.yaml")}, nil, nil},
		{"two clusters", []modcheck.File{file("a", "east/components/a/a.yaml"), file("b", "west/components/b/b.yaml")}, nil, nil},
		{"one component", []modcheck.File{file("a", "components/a/1.yaml"), file("a", "components/a/2.yaml")}, nil, nil},
		{"beside the component", []modcheck.File{
			file("a", "east/gitops/a.yaml"), {Component: "a", Name: "a", Path: "east/components/a/README.md"},
			file("b", "east/components/b/b.yaml"),
		}, same, nil},
		{"no base", []modcheck.File{file("a", "east/a.yaml"), file("b", "west/b.yaml")}, nil, []string{"a", "b"}},
		{"two bases", []modcheck.File{
			file("a", "east/components/a/a.yaml"), file("a", "west/components/a/a.yaml"), file("a", "gitops/a.yaml"),
			file("b", "north/components/b/b.yaml"),
		}, nil, []string{"a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems, skipped, err := modcheck.DuplicateObjects(tt.files)
			must(t, err)
			if !slices.Equal(problems, tt.problems) || !slices.Equal(skipped, tt.skipped) {
				t.Errorf("got %q and skipped %q, want %q and %q", problems, skipped, tt.problems, tt.skipped)
			}
		})
	}
}

// readTree returns the content of each file below dir, by path.
func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	must(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = string(data)
		return err
	}))
	return files
}

func TestSumMissing(t *testing.T) {
	site := newSite(t, "", "")
	if !modcheck.SumMissing(site) {
		t.Error("got false with holos.keys and no holos.sum")
	}
	must(t, os.Remove(filepath.Join(site, modcheck.KeysFile)))
	if modcheck.SumMissing(site) {
		t.Error("got true with neither file")
	}
}
