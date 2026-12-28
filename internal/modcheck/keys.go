package modcheck

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"cuelang.org/go/mod/module"
)

// key is a public key that may sign modules.
type key struct {
	public *ecdsa.PublicKey
	// id is the hex SHA-256 of the key's PEM file, as sha256sum prints it.
	id string
}

// keyLine is one line of holos.keys.
type keyLine struct {
	// path is a module path without its major version.
	path string
	// tree is set when the line ends in /... and covers the paths below path.
	tree bool
	key  key
}

// keyring holds the lines of holos.keys.
type keyring []keyLine

// readKeys reads the file holos.keys of the module at root.  Each line has a
// module path without its major version, and a public key: the base64 lines of
// its PEM file joined into one.  A path that ends in /... covers every module
// below it.  A # starts a comment line.
func readKeys(root string) (keyring, error) {
	name := filepath.Join(root, KeysFile)
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("could not read the keys that modules are checked with: %w", err)
	}
	var keys keyring
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("%s:%d: want a module path and a public key", name, i+1)
		}
		path, tree := strings.CutSuffix(fields[0], "/...")
		if err := module.CheckPathWithoutVersion(path); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, i+1, err)
		}
		k, err := parseKey(fields[1])
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, i+1, err)
		}
		keys = append(keys, keyLine{path: path, tree: tree, key: k})
	}
	return keys, nil
}

// parseKey parses the base64 of an ECDSA P-256 public key, the kind that
// cosign makes.
func parseKey(s string) (key, error) {
	der, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return key{}, fmt.Errorf("bad public key: %w", err)
	}
	public, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return key{}, fmt.Errorf("bad public key: %w", err)
	}
	ec, ok := public.(*ecdsa.PublicKey)
	if !ok || ec.Curve != elliptic.P256() {
		return key{}, errors.New("bad public key: want an ECDSA P-256 key")
	}
	sum := sha256.Sum256(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	return key{public: ec, id: hex.EncodeToString(sum[:])}, nil
}

// trusted returns the keys trusted for the module path, which has no major
// version.  Only the lines with the longest path that covers it count, and a
// line without /... is longer than one with it.  So a key for a whole tree
// can't sign a module that has a line of its own.
func (r keyring) trusted(path string) []key {
	var keys []key
	best := -1
	for _, l := range r {
		n := 2 * len(l.path)
		switch {
		case !l.tree && path == l.path:
			n++
		case l.tree && strings.HasPrefix(path, l.path+"/"):
		default:
			continue
		}
		if n > best {
			best, keys = n, nil
		}
		if n == best {
			keys = append(keys, l.key)
		}
	}
	return keys
}
