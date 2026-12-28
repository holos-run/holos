package modcheck

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"cuelang.org/go/mod/module"
)

// entry is one line of holos.sum: a module that holos module check verified.
type entry struct {
	module module.Version
	// digest is the digest of the module's manifest, which the signature
	// covers.
	digest string
	// content is the hash of the module's files, in the h1: form of go.sum.
	content string
	// key is the id of the key that signed the module.
	key string
}

func (e entry) String() string {
	return fmt.Sprintf("%s %s %s %s %s", e.module.Path(), e.module.Version(), e.digest, e.content, e.key)
}

var (
	digestRE  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	contentRE = regexp.MustCompile(`^h1:[A-Za-z0-9+/]{43}=$`)
	keyRE     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// readSum reads the file holos.sum of the module at root.  The error is
// [os.ErrNotExist] when there is none.
func readSum(root string) (map[string]entry, error) {
	name := filepath.Join(root, SumFile)
	data, err := os.ReadFile(name)
	if errors.Is(err, syscall.ENOTDIR) {
		return nil, os.ErrNotExist // cue.mod is a file in an old module
	}
	if err != nil {
		return nil, err
	}
	// The keys are module paths, since a site has one version of each.
	entries := make(map[string]entry)
	for i, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 5 || !digestRE.MatchString(f[2]) || !contentRE.MatchString(f[3]) || !keyRE.MatchString(f[4]) {
			return nil, fmt.Errorf("%s:%d: want a module path, a version, a digest, a content hash and a key", name, i+1)
		}
		mv, err := module.NewVersion(f[0], f[1])
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, i+1, err)
		}
		if _, ok := entries[mv.Path()]; ok {
			return nil, fmt.Errorf("%s:%d: %s has two lines", name, i+1, mv.Path())
		}
		entries[mv.Path()] = entry{module: mv, digest: f[2], content: f[3], key: f[4]}
	}
	return entries, nil
}

// writeSum writes the file holos.sum of the module at root, unless it has the
// entries already.
func writeSum(root string, entries []entry) error {
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		lines = append(lines, e.String()+"\n")
	}
	slices.Sort(lines)
	data := []byte(strings.Join(lines, ""))
	name := filepath.Join(root, SumFile)
	if old, err := os.ReadFile(name); err == nil && bytes.Equal(old, data) {
		return nil
	}
	return os.WriteFile(name, data, 0o666)
}
