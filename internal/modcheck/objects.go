package modcheck

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/holos-run/holos/internal/manifest"
	"gopkg.in/yaml.v3"
)

// object is the part of a Kubernetes object that says which one it is.
type object struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		Namespace string `yaml:"namespace"`
		Name      string `yaml:"name"`
	} `yaml:"metadata"`
	Items []object `yaml:"items"`
}

// id returns the identity of the object in a cluster, which has one object for
// all versions of an API group.
func (o object) id() string {
	group, _, ok := strings.Cut(o.APIVersion, "/")
	if !ok {
		group = "" // such as v1
	}
	kind := o.Kind
	if group != "" {
		kind += "." + group
	}
	return kind + " " + path.Join(o.Metadata.Namespace, o.Metadata.Name)
}

// DuplicateObjects returns a problem for each Kubernetes object that two
// components have in the output that holos render platform wrote to dir.
func DuplicateObjects(dir string) ([]string, error) {
	prev, err := manifest.Read(dir)
	if err != nil {
		return nil, err
	}
	if prev == nil {
		return nil, fmt.Errorf("%s has no %s", dir, manifest.Name)
	}
	owners := make(map[string]string)
	var problems []string
	for _, e := range prev.Manifest.Entries {
		if ext := path.Ext(e.Path); ext != ".yaml" && ext != ".yml" && ext != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(e.Path)))
		if err != nil {
			return nil, err
		}
		objects, err := parseObjects(data)
		if err != nil {
			return nil, fmt.Errorf("could not read the objects of %s: %w", e.Path, err)
		}
		for _, o := range objects {
			owner, ok := owners[o.id()]
			if ok && owner != e.Component {
				problems = append(problems, fmt.Sprintf("%s: the components %s and %s both have it", o.id(), owner, e.Component))
			}
			owners[o.id()] = e.Component
		}
	}
	slices.Sort(problems)
	return problems, nil
}

// parseObjects returns the Kubernetes objects of a YAML stream, and those in
// its lists.  It leaves out what has no kind or no name, such as a Helm values
// file.
func parseObjects(data []byte) ([]object, error) {
	var objects []object
	d := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var node yaml.Node
		if err := d.Decode(&node); err == io.EOF {
			return objects, nil
		} else if err != nil {
			return nil, err
		}
		var o object
		// A document that is not an object gives an error and no kind.  An
		// object whose other fields differ gives an error too, and has a kind.
		var typeErr *yaml.TypeError
		if err := node.Decode(&o); err != nil && !errors.As(err, &typeErr) {
			return nil, err
		}
		for _, o := range append(o.Items, o) {
			if o.APIVersion != "" && o.Kind != "" && o.Metadata.Name != "" {
				objects = append(objects, o)
			}
		}
	}
}
