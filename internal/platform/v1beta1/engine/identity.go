package engine

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/identity"
)

// task is one v1beta1 task of the platform graph, with what its identity is
// computed from (identity.md I1 to I4).
type task struct {
	// id is the canonical ID of the task.
	id   string
	name string
	unit *unit
	task core.Task
	// exported is the JSON cue exported for the task, decoded with UseNumber.
	exported map[string]any
	// chartDir is the chart directory of a Helm task.
	chartDir string
}

// optionsField names the kind-specific config object of each kind that may
// share a run.
var optionsField = map[string]string{
	"Resources": "resources",
	"Data":      "data",
	"Helm":      "helm",
	"File":      "file",
	"Kustomize": "kustomize",
	"Join":      "join",
}

// identity returns the identity of the task, the one its manifest entries
// record, and the key it shares a run under (identity.md I5, I9).  A task
// shares a run only when dedupe is true.  With a user identity the key is
// that string, namespaced by kind, so tasks of two kinds never share.
// Without one holos computes the identity from the actual input bytes when
// the task is dispatched, and the identity is the key.  A task that runs
// alone (I6) returns an [*identity.AloneError] saying why.  A task that sets
// dedupe but holos cannot hash, because it is not hermetic, returns a
// [*notHermeticError].
func (t *task) identity() (ident, key string, err error) {
	if !t.task.Dedupe {
		return "", "", identity.Alone("dedupe is false")
	}
	if t.task.Kind == "Artifact" {
		return "", "", identity.Alone("kind Artifact always runs alone")
	}
	if user := t.task.Identity; user != "" {
		return user, userKey(t.task.Kind, user), nil
	}
	ident, err = t.computed()
	return ident, ident, err
}

// userKey returns the key a task with a user identity shares a run under:
// the kind and the string, which a computed identity, 64 hex digits, never
// equals.
func userKey(kind, user string) string {
	return "user\x00" + kind + "\x00" + user
}

// notHermeticError reports a task that sets dedupe without a user identity,
// while holos cannot compute its identity because the task may read more
// than its inputs (identity.md I6).  It fails the task.
// The scheduler names the task when it reports the error.
type notHermeticError struct {
	kind   string
	reason string
}

func (e *notHermeticError) Error() string {
	return fmt.Sprintf("dedupe is true, but kind %s is not hermetic: %s: set identity to share its run, or set dedupe to false", e.kind, e.reason)
}

// computed returns the identity holos computes from the kind, the options
// and the input digests of the task (identity.md I1 to I4).
func (t *task) computed() (string, error) {
	if t.task.Kind == "Command" {
		return "", &notHermeticError{kind: t.task.Kind, reason: "a command may read any file and the network"}
	}
	field, ok := optionsField[t.task.Kind]
	if !ok {
		return "", identity.Alone("kind %s always runs alone", t.task.Kind)
	}
	if t.exported == nil {
		return "", identity.Alone("no exported task")
	}
	options := t.exported[field]
	var inputs []identity.Input
	var err error
	switch t.task.Kind {
	case "Helm":
		options, err = helmOptions(options)
		if err != nil {
			return "", err
		}
		inputs, err = t.chartInput()
	case "File":
		inputs, err = t.fileInput()
	case "Kustomize":
		if err := t.hermetic(options); err != nil {
			if alone, ok := errAlone(err); ok {
				return "", &notHermeticError{kind: t.task.Kind, reason: alone.Reason}
			}
			return "", err
		}
		inputs, err = t.storeInputs()
	case "Join":
		inputs, err = t.storeInputs()
	}
	if err != nil {
		return "", err
	}
	return identity.Of(t.task.Kind, options, inputs)
}

// helmOptions returns the helm options without chart.version and
// chart.repository, which the chart digest replaces; repository.auth may
// hold a literal password (identity.md I3, I4).  It leaves out pull, which
// configures the pull task, not the render (I10).
func helmOptions(options any) (any, error) {
	helm, ok := options.(map[string]any)
	if !ok {
		return nil, identity.Alone("helm options are not an object")
	}
	helm = maps.Clone(helm)
	if chart, ok := helm["chart"].(map[string]any); ok {
		chart = maps.Clone(chart)
		delete(chart, "version")
		delete(chart, "repository")
		helm["chart"] = chart
	}
	// The pull is a task of its own, which does not change the render.
	delete(helm, "pull")
	return helm, nil
}

// chartInput hashes the chart directory helm template reads, after its
// vendor node pulled it (identity.md I3).
func (t *task) chartInput() ([]identity.Input, error) {
	if t.chartDir == "" {
		return nil, identity.Alone("no chart directory")
	}
	digest, err := identity.Dir(t.chartDir)
	if err != nil {
		return nil, err
	}
	return []identity.Input{{Name: "chart", Digest: digest}}, nil
}

// fileInput hashes the source a File task reads from its component
// directory.  The name is the source path as written, so two components that
// read config.yaml with different bytes do not share (identity.md I2).
func (t *task) fileInput() ([]identity.Input, error) {
	source := string(t.task.File.Source)
	data, err := os.ReadFile(filepath.Join(t.unit.opts.AbsLeaf(), source))
	if err != nil {
		return nil, identity.Alone("could not read %s: %s", source, err)
	}
	return []identity.Input{{Name: source, Digest: identity.Digest(data)}}, nil
}

// keyer lists the paths of an artifact store.
type keyer interface {
	Keys() []string
}

// storeInputs hashes each declared input from the component's store, in the
// declared order, named by the store path as declared: the sha256 of a file,
// or the tree digest of a directory (identity.md I2).
func (t *task) storeInputs() ([]identity.Input, error) {
	inputs := make([]identity.Input, 0, len(t.task.Inputs))
	for _, input := range t.task.Inputs {
		digest, err := t.storeDigest(string(input))
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, identity.Input{Name: string(input), Digest: digest})
	}
	return inputs, nil
}

func (t *task) storeDigest(input string) (string, error) {
	store := t.unit.opts.Store
	if data, ok := store.Get(input); ok {
		return identity.Digest(data), nil
	}
	files, err := storeTree(store, input)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", identity.Alone("input %s is not in the store", input)
	}
	digests := make(map[string]string, len(files))
	for rel, data := range files {
		digests[rel] = identity.Digest(data)
	}
	return identity.Tree(digests)
}

// storeTree returns the files of the store under the directory dir, by their
// paths relative to dir.
func storeTree(store interface{ Get(string) ([]byte, bool) }, dir string) (map[string][]byte, error) {
	k, ok := store.(keyer)
	if !ok {
		return nil, identity.Alone("the store cannot list %s", dir)
	}
	files := make(map[string][]byte)
	prefix := dir + "/"
	for _, key := range k.Keys() {
		if rel, ok := strings.CutPrefix(key, prefix); ok {
			if data, ok := store.Get(key); ok {
				files[rel] = data
			}
		}
	}
	return files, nil
}

// kustomizeFields is the allowlist of top-level Kustomization fields of
// identity.md I6.  Any other field makes the task run alone.
var kustomizeFields = map[string]bool{
	"apiVersion": true, "kind": true, "metadata": true, "resources": true,
	"components": true, "crds": true, "namespace": true, "namePrefix": true,
	"nameSuffix": true, "labels": true, "commonLabels": true,
	"commonAnnotations": true, "images": true, "replicas": true,
	"patches": true, "patchesStrategicMerge": true, "patchesJson6902": true,
	"configMapGenerator": true, "secretGenerator": true,
	"generatorOptions": true, "replacements": true, "sortOptions": true,
}

// kustomizationNames are the file names kustomize reads as a
// kustomization.
var kustomizationNames = []string{"kustomization.yaml", "kustomization.yml", "Kustomization"}

// hermetic reports, as an [*identity.AloneError], why a Kustomize task may
// read more than its declared inputs and files (identity.md I6).
func (t *task) hermetic(options any) error {
	kustomize, ok := options.(map[string]any)
	if !ok {
		return identity.Alone("kustomize options are not an object")
	}
	kz, ok := kustomize["kustomization"].(map[string]any)
	if !ok {
		return identity.Alone("kustomization is not an object")
	}
	roots := make([]string, 0, len(t.task.Inputs))
	for _, input := range t.task.Inputs {
		roots = append(roots, string(input))
	}
	files, _ := kustomize["files"].(map[string]any)
	fileKeys := slices.Sorted(maps.Keys(files))
	for _, name := range fileKeys {
		// holos writes each file at the cleaned path, so a key that is not
		// clean could name a path the checks below do not see.
		if !cleanPath(name) {
			return identity.Alone("kustomize file %q is not a clean relative path", name)
		}
		roots = append(roots, name)
	}
	// A kustomization nested in an input or a file is read by kustomize with
	// fields the allowlist never sees, such as a remote resource.
	if err := t.nestedKustomization(fileKeys); err != nil {
		return err
	}
	c := pathCheck{roots: roots, files: fileKeys, store: t.unit.opts.Store}
	for _, field := range slices.Sorted(maps.Keys(kz)) {
		if !kustomizeFields[field] {
			return identity.Alone("kustomization field %s is not in the allowlist", field)
		}
		value := kz[field]
		switch field {
		case "resources", "components", "crds":
			c.resources(field, value)
		case "patchesStrategicMerge":
			c.strings(field, value, true)
		case "patches", "patchesJson6902", "replacements":
			c.objects(field, value, func(at string, obj map[string]any) {
				c.optional(at+".path", obj["path"])
			})
		case "configMapGenerator", "secretGenerator":
			c.objects(field, value, func(at string, obj map[string]any) {
				c.generatorFiles(at+".files", obj["files"])
				if obj["envs"] != nil {
					c.strings(at+".envs", obj["envs"], false)
				}
				c.optional(at+".env", obj["env"])
			})
		}
		if c.err != nil {
			return c.err
		}
	}
	return nil
}

// nestedKustomization returns an [*identity.AloneError] when an input or
// one of files holds a kustomization of its own.
func (t *task) nestedKustomization(files []string) error {
	paths := slices.Clone(files)
	for _, input := range t.task.Inputs {
		paths = append(paths, string(input))
		tree, err := storeTree(t.unit.opts.Store, string(input))
		if err != nil {
			return err
		}
		for rel := range tree {
			paths = append(paths, rel)
		}
	}
	for _, p := range paths {
		base := path.Base(p)
		for _, name := range kustomizationNames {
			// Case-insensitive, for a case-insensitive file system.
			if strings.EqualFold(base, name) {
				return identity.Alone("input %s is a kustomization", p)
			}
		}
	}
	return nil
}

// pathCheck checks the paths a Kustomization names: each must be a clean
// relative path that is one of roots, the declared inputs and the keys of
// files, or a path under one.
type pathCheck struct {
	roots []string
	// files holds the keys of the Kustomize task's files.
	files []string
	store interface{ Get(string) ([]byte, bool) }
	err   error
}

// resources checks the entries of resources, components and crds.  Each must
// name a file: a key of files, or a store file that is a declared input or
// under one.  kustomize reads a directory entry as a kustomization root, and
// a directory name shaped like github.com/org/repo as a git remote, so a
// directory entry runs alone.
func (c *pathCheck) resources(at string, value any) {
	c.strings(at, value, false)
	if c.err != nil {
		return
	}
	for _, item := range value.([]any) {
		p := item.(string)
		if slices.Contains(c.files, p) {
			continue
		}
		if _, ok := c.store.Get(p); !ok {
			c.fail("kustomization %s entry %q is not a file", at, p)
			return
		}
	}
}

func (c *pathCheck) fail(format string, args ...any) {
	if c.err == nil {
		c.err = identity.Alone(format, args...)
	}
}

// strings checks a list of paths.  With inline set, an entry holding a
// newline is inline patch content, not a path.
func (c *pathCheck) strings(at string, value any, inline bool) {
	list, ok := value.([]any)
	if !ok {
		c.fail("kustomization %s is not a list", at)
		return
	}
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			c.fail("kustomization %s holds a value that is not a string", at)
			return
		}
		if inline && strings.Contains(s, "\n") {
			continue
		}
		c.path(at, s)
	}
}

// objects calls fn with each object of a list.
func (c *pathCheck) objects(at string, value any, fn func(string, map[string]any)) {
	list, ok := value.([]any)
	if !ok {
		c.fail("kustomization %s is not a list", at)
		return
	}
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			c.fail("kustomization %s holds a value that is not an object", at)
			return
		}
		fn(at, obj)
	}
}

// optional checks a path field that may be absent.
func (c *pathCheck) optional(at string, value any) {
	if value == nil {
		return
	}
	s, ok := value.(string)
	if !ok {
		c.fail("kustomization %s is not a string", at)
		return
	}
	c.path(at, s)
}

// generatorFiles checks the files of a generator, each a path or key=path.
func (c *pathCheck) generatorFiles(at string, value any) {
	if value == nil {
		return
	}
	list, ok := value.([]any)
	if !ok {
		c.fail("kustomization %s is not a list", at)
		return
	}
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			c.fail("kustomization %s holds a value that is not a string", at)
			return
		}
		if _, p, ok := strings.Cut(s, "="); ok {
			s = p
		}
		c.path(at, s)
	}
}

// path checks one path: no scheme, no //, no .. element, no leading /, clean,
// and one of the roots or under one.
func (c *pathCheck) path(at, p string) {
	if !cleanPath(p) {
		c.fail("kustomization %s path %q is not a clean relative path", at, p)
		return
	}
	for _, root := range c.roots {
		if p == root || strings.HasPrefix(p, root+"/") {
			return
		}
	}
	c.fail("kustomization %s path %q is not a declared input or file", at, p)
}

// cleanPath reports whether p is a clean relative path: no scheme, no //, no
// .. element, no leading /, no ? or \.
func cleanPath(p string) bool {
	return p != "" && p != "." && !strings.Contains(p, "://") && !strings.Contains(p, "//") &&
		!strings.HasPrefix(p, "/") && !strings.ContainsAny(p, "?\\") &&
		path.Clean(p) == p && !slices.Contains(strings.Split(p, "/"), "..")
}

// errAlone reports whether err says a task runs alone.
func errAlone(err error) (*identity.AloneError, bool) {
	var alone *identity.AloneError
	if errors.As(err, &alone) {
		return alone, true
	}
	return nil, false
}
