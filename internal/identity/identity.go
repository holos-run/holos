// Package identity computes the identity of a v1beta1 task, the lowercase hex
// sha256 over the RFC 8785 JSON Canonicalization Scheme (JCS) form of the
// object {kind, options, inputs}.  See doc/design/v1beta1/identity.md, I1 to
// I4.  The platform DAG engine shares one run among the tasks of a render
// that have the same identity (I5).  A workflow task computes its input
// digest with the same helper (I8).
package identity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/gowebpki/jcs"
	"github.com/holos-run/holos/internal/errors"
)

// Input is one input of a task: its name and the lowercase hex sha256 of its
// bytes, or the tree digest of a directory (I2).
type Input struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

// AloneError reports why a task has no identity, so it runs alone (I6): a
// number not in its JCS form, or a chart file that is not a regular file.
type AloneError struct {
	Reason string
}

func (e *AloneError) Error() string {
	return e.Reason
}

// Alone returns an [*AloneError] with a formatted reason.
func Alone(format string, args ...any) error {
	return &AloneError{Reason: fmt.Sprintf(format, args...)}
}

// document is the object whose JCS form is hashed (I1).
type document struct {
	Kind    string  `json:"kind"`
	Options any     `json:"options"`
	Inputs  []Input `json:"inputs"`
}

// Canonical returns the JCS form of {kind, options, inputs}.  options must
// be decoded from JSON with [json.Decoder.UseNumber], so each number keeps
// its text.  A number whose text is not its JCS form, which canonicalizing
// would change, returns an [*AloneError] naming it (I4).  inputs keep their
// order; nil encodes as an empty list.
func Canonical(kind string, options any, inputs []Input) ([]byte, error) {
	if err := checkNumbers(options, "options"); err != nil {
		return nil, err
	}
	if inputs == nil {
		inputs = []Input{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(document{Kind: kind, Options: options, Inputs: inputs}); err != nil {
		return nil, errors.Format("could not encode identity document: %w", err)
	}
	data, err := jcs.Transform(buf.Bytes())
	if err != nil {
		return nil, errors.Format("could not canonicalize identity document: %w", err)
	}
	return data, nil
}

// Of returns the identity of a task: the lowercase hex sha256 of
// [Canonical].
func Of(kind string, options any, inputs []Input) (string, error) {
	data, err := Canonical(kind, options, inputs)
	if err != nil {
		return "", err
	}
	return Digest(data), nil
}

// Digest returns the lowercase hex sha256 of data.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Decode decodes JSON with [json.Decoder.UseNumber], the form [Canonical]
// takes options in.
func Decode(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(v)
}

// checkNumbers walks a value decoded with UseNumber and returns an
// [*AloneError] for the first number whose text is not its JCS form.  JCS
// writes every number in its IEEE 754 double form, so two distinct texts,
// such as 9007199254740993 and 9007199254740992, would otherwise give one
// identity.  A float64 means the value was not decoded with UseNumber.
func checkNumbers(v any, at string) error {
	switch v := v.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if err := checkNumbers(v[key], at+"."+key); err != nil {
				return err
			}
		}
	case []any:
		for idx, item := range v {
			if err := checkNumbers(item, fmt.Sprintf("%s[%d]", at, idx)); err != nil {
				return err
			}
		}
	case json.Number:
		if !IsCanonicalNumber(string(v)) {
			return Alone("number %s at %s is not in its JCS form", v, at)
		}
	case float64, float32:
		return errors.Format("number at %s was not decoded with UseNumber", at)
	case string, bool, nil:
	default:
		return errors.Format("unsupported value of type %T at %s", v, at)
	}
	return nil
}

// IsCanonicalNumber reports whether the JSON number text n is already its
// JCS form (RFC 8785 section 3.2.2.3), so canonicalizing leaves it as it is.
func IsCanonicalNumber(n string) bool {
	f, err := strconv.ParseFloat(n, 64)
	if err != nil {
		return false
	}
	s, err := jcs.NumberToJSON(f)
	if err != nil {
		return false
	}
	return s == n
}

// Tree returns the tree digest of files, which maps each path, relative to
// the tree's root with / separators, to the hex digest of its bytes: the
// sha256 over the sorted lines "<hex>  <path>\n" (I2), the form of Go's
// dirhash Hash1 printed as hex.  A path holding a newline has no line of its
// own, so it returns an [*AloneError].
func Tree(files map[string]string) (string, error) {
	paths := slices.Sorted(maps.Keys(files))
	h := sha256.New()
	for _, path := range paths {
		if strings.Contains(path, "\n") {
			return "", Alone("file name %q holds a newline", path)
		}
		fmt.Fprintf(h, "%s  %s\n", files[path], path)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Dir returns the tree digest of the directory dir (I3): every regular file
// under it, by its path relative to dir.  The walk does not follow
// symlinks: a symlink or any other file that is not a regular file returns
// an [*AloneError].
func Dir(dir string) (string, error) {
	files := make(map[string]string)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !d.Type().IsRegular() {
			return Alone("%s is not a regular file", rel)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = Digest(data)
		return nil
	})
	if err != nil {
		return "", err
	}
	return Tree(files)
}
