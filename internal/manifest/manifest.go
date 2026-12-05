// Package manifest encodes, checks, reads and writes holos.manifest.json and
// its sidecar holos.manifest.json.sha256, the record of every file a render
// of a v1beta1 platform manages under the write-to directory.  See
// doc/design/v1beta1/manifest.md, decisions F1 to F8.
//
// The package knows nothing of components or tasks: the platform engine
// gathers the entries and decides which previous entries carry over.
package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/errors"
)

const (
	// Name is the file name of the manifest at the root of the write-to
	// directory (F1).
	Name = "holos.manifest.json"
	// SidecarName is the file name of the sidecar digest of the manifest
	// (F6).
	SidecarName = Name + ".sha256"
	// APIVersion is the apiVersion of a manifest (F1).
	APIVersion = "v1beta1"
	// Kind is the kind of a manifest (F1).
	Kind = "Manifest"

	// newSuffix names the temporary file a write materializes before it is
	// renamed into place, the suffix of rendering.md R8.
	newSuffix = ".holos-new"
)

// reserved lists the names at the root of the write-to directory that holos
// owns: the manifest, its sidecar, and the temporary file each write
// materializes.
var reserved = []string{Name, SidecarName, Name + newSuffix, SidecarName + newSuffix}

// ReservedNames returns the names at the root of the write-to directory
// that holos owns: the manifest, its sidecar, and the temporary file of each
// write.
func ReservedNames() []string {
	return slices.Clone(reserved)
}

// Reserved reports whether p, a slash-separated path relative to the
// write-to directory, is the manifest, its sidecar, the temporary file of
// either write, or a path under one of them.  No sink may declare such a
// path (F3).
func Reserved(p string) bool {
	p = path.Clean(p)
	for _, name := range reserved {
		if p == name || strings.HasPrefix(p, name+"/") {
			return true
		}
	}
	return false
}

// CheckPath returns an error unless p is a valid manifest entry path (F3):
// valid UTF-8, equal to path.Clean(p), local once converted with
// filepath.FromSlash, and holding no backslash, no C0 control character and
// no DEL.
func CheckPath(p string) error {
	if !utf8.ValidString(p) {
		return fmt.Errorf("path %q: not valid UTF-8", p)
	}
	for _, r := range p {
		switch {
		case r == '\\':
			return fmt.Errorf("path %q: holds a backslash", p)
		case r < 0x20 || r == 0x7f:
			return fmt.Errorf("path %q: holds a control character", p)
		}
	}
	if p == "" || p == "." || path.Clean(p) != p {
		return fmt.Errorf("path %q: not a clean relative path", p)
	}
	if !filepath.IsLocal(filepath.FromSlash(p)) {
		return fmt.Errorf("path %q: not local to the write-to directory", p)
	}
	return nil
}

// FileDigest returns the lowercase hex sha256 of data.
func FileDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// New returns the manifest of entries: sorted by the raw bytes of their
// paths, with the tree digest of F5.  It fails on an entry path that breaks
// F3, a reserved path, two entries with one path, an entry under the path
// of another, or a digest that is not lowercase hex sha256.
func New(entries []core.ManifestEntry) (*core.Manifest, error) {
	sorted := slices.Clone(entries)
	if sorted == nil {
		sorted = []core.ManifestEntry{}
	}
	slices.SortStableFunc(sorted, func(a, b core.ManifestEntry) int {
		return strings.Compare(a.Path, b.Path)
	})
	for _, e := range sorted {
		if err := checkEntry(e); err != nil {
			return nil, err
		}
	}
	if err := checkTree(sorted); err != nil {
		return nil, err
	}
	return &core.Manifest{
		APIVersion: APIVersion,
		Kind:       Kind,
		Tree:       Tree(sorted),
		Entries:    sorted,
	}, nil
}

// checkTree fails when two entries name one path, or one entry's path is a
// directory above another's: a file cannot be both.
func checkTree(entries []core.ManifestEntry) error {
	owner := make(map[string]string, len(entries))
	for _, e := range entries {
		if prev, ok := owner[e.Path]; ok {
			return fmt.Errorf("path %s: listed twice, by component %s and component %s", e.Path, prev, e.Component)
		}
		owner[e.Path] = e.Component
	}
	for _, e := range entries {
		for dir := path.Dir(e.Path); dir != "."; dir = path.Dir(dir) {
			if _, ok := owner[dir]; ok {
				return fmt.Errorf("path %s: under path %s, which is listed as a file", e.Path, dir)
			}
		}
	}
	return nil
}

// checkEntry checks one entry: its path (F3), not a reserved path, its
// digest and its component.
func checkEntry(e core.ManifestEntry) error {
	if err := CheckPath(e.Path); err != nil {
		return err
	}
	if Reserved(e.Path) {
		return fmt.Errorf("path %s: reserved for the manifest", e.Path)
	}
	if !isHexDigest(e.Digest.SHA256) {
		return fmt.Errorf("path %s: digest sha256 %q is not a lowercase hex sha256", e.Path, e.Digest.SHA256)
	}
	if e.Component == "" {
		return fmt.Errorf("path %s: no component", e.Path)
	}
	return nil
}

// isHexDigest reports whether s is 64 lowercase hex digits.
func isHexDigest(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Tree returns the tree digest of F5: the lowercase hex sha256 over the
// lines "<hex>  <path>\n", one for each entry, in the order given.
func Tree(entries []core.ManifestEntry) string {
	h := sha256.New()
	for _, e := range entries {
		_, _ = io.WriteString(h, e.Digest.SHA256+"  "+e.Path+"\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Encode returns the bytes of the manifest as F2 fixes them: a two-space
// indent, the key order of the Go types, Go string escaping without HTML
// escaping, LF line endings and one final newline.
func Encode(m *core.Manifest) ([]byte, error) {
	if m.Entries == nil {
		clone := *m
		clone.Entries = []core.ManifestEntry{}
		m = &clone
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, errors.Wrap(err)
	}
	return buf.Bytes(), nil
}

// Sidecar returns the sidecar of the manifest bytes data (F6), in the GNU
// sha256sum form "<hex>  holos.manifest.json\n".
func Sidecar(data []byte) []byte {
	return []byte(FileDigest(data) + "  " + Name + "\n")
}

// Previous is the manifest a render finds in the write-to directory before
// it runs.
type Previous struct {
	// Manifest is the decoded and checked manifest.
	Manifest *core.Manifest
	// SidecarMatches is set when the sidecar holds the sha256 of the
	// manifest bytes.
	SidecarMatches bool
	// SidecarMissing is set when there is no sidecar.
	SidecarMissing bool
	// TreeMatches is set when the tree digest is the one of the entries.
	TreeMatches bool
}

// conflictAdvice says how to resolve a merge conflict on the manifest: render
// once with each side's manifest, so each render prunes the files its side
// lists.
const conflictAdvice = "take " + Name + " and " + SidecarName + " from one side (git checkout --ours) and render, " +
	"then take both from the other side (git checkout --theirs) and render again, " +
	"so each render prunes the old files its side lists (see Merge conflicts in the v1beta1 upgrade guide); " +
	deleteCaveat

// deleteCaveat warns that deleting the manifest loses what it records.
const deleteCaveat = "do not delete it: without it holos no longer prunes the old files it lists"

// hasConflictMarkers reports whether data has a line that starts a git
// conflict.
func hasConflictMarkers(data []byte) bool {
	for _, line := range bytes.Split(data, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("<<<<<<< ")) || bytes.Equal(line, []byte("=======")) || bytes.HasPrefix(line, []byte(">>>>>>> ")) {
			return true
		}
	}
	return false
}

// Read reads and checks the manifest in the write-to directory dir through
// an [os.Root] (F7 rule 1).  It returns nil and no error when dir or the
// manifest does not exist: a first render.  The file comes from disk, so it
// is not trusted: a manifest that does not decode, that has another
// apiVersion or kind, or an entry that breaks a rule of F3, names the
// manifest or its sidecar, repeats a path or holds a digest that is not
// lowercase hex sha256, is an error naming the file and the entry.
func Read(dir string) (*Previous, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, errors.Format("could not open write-to directory %s: %w", dir, err)
	}
	defer root.Close()

	file := filepath.Join(dir, Name)
	data, err := root.ReadFile(Name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, errors.Format("could not read previous manifest %s: %w", file, err)
	}
	m, err := Decode(data)
	if err != nil {
		if hasConflictMarkers(data) {
			return nil, errors.Format("previous manifest %s has git conflict markers: %w; %s", file, err, conflictAdvice)
		}
		return nil, errors.Format("previous manifest %s: %w; restore it with git checkout and render again; %s", file, err, deleteCaveat)
	}
	sidecar, err := root.ReadFile(SidecarName)
	return &Previous{
		Manifest:       m,
		SidecarMissing: errors.Is(err, fs.ErrNotExist),
		SidecarMatches: err == nil && bytes.Equal(sidecar, Sidecar(data)),
		TreeMatches:    m.Tree == Tree(m.Entries),
	}, nil
}

// Decode decodes and checks manifest bytes.  Unknown fields, a key that
// differs from its field name in case, a key repeated in one object, and
// data after the object are errors.  The entries are returned in the order
// of the file.
func Decode(data []byte) (*core.Manifest, error) {
	if err := checkKeys(data); err != nil {
		return nil, fmt.Errorf("could not decode: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var m core.Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("could not decode: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("could not decode: data after the manifest object")
	}
	if m.APIVersion != APIVersion || m.Kind != Kind {
		return nil, fmt.Errorf("apiVersion %q kind %q: want apiVersion %q kind %q", m.APIVersion, m.Kind, APIVersion, Kind)
	}
	for idx, e := range m.Entries {
		if err := checkEntry(e); err != nil {
			return nil, fmt.Errorf("entry %d: %w", idx, err)
		}
	}
	if err := checkTree(m.Entries); err != nil {
		return nil, err
	}
	if m.Entries == nil {
		m.Entries = []core.ManifestEntry{}
	}
	return &m, nil
}

// keys lists every key of a manifest, as the field tags spell them.
// encoding/json matches keys without regard to case, and keeps the last of
// a repeated key, so checkKeys rejects both before it decodes.
var keys = map[string]bool{
	"apiVersion": true, "kind": true, "tree": true, "entries": true,
	"path": true, "digest": true, "component": true, "task": true, "identity": true,
	"sha256": true,
}

// checkKeys walks the JSON tokens of data and fails on a key that is not
// spelled as a manifest field, or one repeated in an object.  Unknown keys
// at the wrong level are left to DisallowUnknownFields.
func checkKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func() error
	walk = func() error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'):
			seen := make(map[string]bool)
			for dec.More() {
				tok, err := dec.Token()
				if err != nil {
					return err
				}
				key, _ := tok.(string)
				if !keys[key] {
					return fmt.Errorf("unknown key %q", key)
				}
				if seen[key] {
					return fmt.Errorf("key %q repeated", key)
				}
				seen[key] = true
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case json.Delim('['):
			for dec.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	return walk()
}

// Write writes the manifest bytes data, then its sidecar, at the root of the
// write-to directory dir, which it makes if it is missing (F8).  Each write
// materializes a temporary file under dir and renames it into place through
// an [os.Root], so a reader sees either the old file or the new one.
func Write(dir string, data []byte) error {
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return errors.Format("could not make write-to directory %s: %w", dir, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errors.Format("could not open write-to directory %s: %w", dir, err)
	}
	defer root.Close()
	if err := writeAtomic(root, Name, data); err != nil {
		return errors.Format("could not write %s: %w", filepath.Join(dir, Name), err)
	}
	if err := writeAtomic(root, SidecarName, Sidecar(data)); err != nil {
		return errors.Format("could not write %s: %w", filepath.Join(dir, SidecarName), err)
	}
	// Make the renames durable, as far as the platform allows.
	if d, err := root.Open("."); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// writeAtomic writes data to name in root: it materializes name.holos-new,
// then renames it over name.
func writeAtomic(root *os.Root, name string, data []byte) (err error) {
	tmp := name + newSuffix
	if err := root.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = root.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return root.Rename(tmp, name)
}
