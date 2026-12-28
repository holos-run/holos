package modcheck

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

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

// File is a file that a component renders.
type File struct {
	// Component is the key of the component.
	Component string
	// Name is the metadata.name of the component's TaskSet or BuildPlan.
	Name string
	// Path is relative to the write-to directory, with slashes.
	Path string
	Data []byte
}

// DuplicateObjects returns a problem for each Kubernetes object that two
// components have, and the components that have an object it could not compare.
//
// An object does not say which cluster it is for, and a platform of several
// clusters rightly has the same object once for each.  So only components with
// the same output base directory are compared: <base> for a file below
// <base>/components/<name>/, where the author API writes, or <base>/<name>/,
// where a component package writes.  Any other file of the component, such as
// its Argo CD Application, belongs to that base directory too.  A component
// with no file there, or with files in several base directories, has no known
// one for its other files.
func DuplicateObjects(files []File) (problems, skipped []string, err error) {
	files = slices.SortedFunc(slices.Values(files), func(a, b File) int {
		return strings.Compare(a.Path, b.Path)
	})
	bases := make(map[string][]string) // by component
	for _, f := range files {
		if base, ok := f.baseDir(); ok && !slices.Contains(bases[f.Component], base) {
			bases[f.Component] = append(bases[f.Component], base)
		}
	}
	type key struct{ base, id string }
	owners := make(map[key]string)
	for _, f := range files {
		if ext := path.Ext(f.Path); ext != ".yaml" && ext != ".yml" && ext != ".json" {
			continue
		}
		objects, err := parseObjects(f.Data)
		if err != nil {
			return nil, nil, fmt.Errorf("could not read the objects of %s: %w", f.Path, err)
		}
		if len(objects) == 0 {
			continue
		}
		base, ok := f.baseDir()
		if !ok {
			if len(bases[f.Component]) != 1 {
				skipped = append(skipped, f.Component)
				continue
			}
			base = bases[f.Component][0]
		}
		for _, o := range objects {
			k := key{base, o.id()}
			if owner, ok := owners[k]; ok && owner != f.Component {
				both := []string{owner, f.Component}
				slices.Sort(both)
				problems = append(problems, fmt.Sprintf("%s: the components %s and %s both have it", k.id, both[0], both[1]))
			}
			owners[k] = f.Component
		}
	}
	slices.Sort(problems)
	slices.Sort(skipped)
	return slices.Compact(problems), slices.Compact(skipped), nil
}

// baseDir returns the output base directory of the file, and false when the
// file is not below a directory with the name of its component.
func (f File) baseDir() (base string, ok bool) {
	dirs := strings.Split(path.Dir(f.Path), "/")
	for i, dir := range slices.Backward(dirs) {
		if dir != f.Name {
			continue
		}
		if i > 0 && dirs[i-1] == "components" {
			i--
		}
		return path.Join(dirs[:i]...), true
	}
	return "", false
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
