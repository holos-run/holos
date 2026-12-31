package policy

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3" // of holos.NewEncoder, which calls MarshalYAML
)

// Resources is what holos unifies with the policy of a component.  The first key
// is the type.  Below object, the next two are the kind and the name of a
// Kubernetes object, with the object below them.  Below any other type, the next
// is the path of a data file, with its path, format and data (resources.md V1).
type Resources map[string]map[string]any

// NewResources returns the resources of files, which [Policy.Apply] unifies with
// a policy.  problems are the reasons why holos stops at a file whatever the
// policy says, and there are no resources then.  A data file that holos cannot
// read stops a render only when a rule selects it, so it is in unread, and in the
// resources without its data.
func NewResources(files []File) (r Resources, problems, unread []Problem) {
	r = make(Resources)
	paths := make(map[string]string) // of each object
	for _, f := range files {
		if !f.isObject() {
			entry, _, err := f.entry()
			if err != nil {
				unread = append(unread, Problem{File: f.Path, Text: err.Error()})
			}
			r.set(f.Type, f.Path, entry)
			continue
		}
		docs, err := f.parse()
		if err != nil {
			problems = append(problems, Problem{File: f.Path, Text: err.Error()})
			continue
		}
		for _, doc := range docs {
			for _, o := range doc.objects {
				value := o.value()
				if path, ok := paths[o.String()]; ok && !same(r.object(o), value) {
					problems = append(problems, Problem{
						File:   f.Path,
						Object: o.String(),
						Text:   fmt.Sprintf("the file %s has the object too, with other content, and the output has one place for both", path),
					})
					continue
				}
				paths[o.String()] = f.Path
				r.setObject(o, value)
			}
		}
	}
	if len(problems) > 0 {
		return nil, problems, unread
	}
	return r, nil, unread
}

// set sets the value at the two keys.
func (r Resources) set(first, second string, value any) {
	if r[first] == nil {
		r[first] = make(map[string]any)
	}
	r[first][second] = value
}

// object returns the object with the keys of o, or nil.
func (r Resources) object(o object) any {
	names, _ := r[objectType][o.kind].(map[string]any)
	return names[o.name]
}

func (r Resources) setObject(o object, value any) {
	names, ok := r[objectType][o.kind].(map[string]any)
	if !ok {
		names = make(map[string]any)
		r.set(objectType, o.kind, names)
	}
	names[o.name] = value
}

// MarshalYAML implements [yaml.Marshaler].  The encoder would
// write a json.Number as a string, and lose the first newline of some strings.
func (r Resources) MarshalYAML() (any, error) {
	types := make(map[string]any, len(r))
	for name, keys := range r {
		types[name] = yamlValue(keys)
	}
	return types, nil
}

// yamlValue returns v with a YAML node for each value that the encoder would change.  It
// does not see to a map key.
func yamlValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(v))
		for key, field := range v {
			m[key] = yamlValue(field)
		}
		return m
	case []any:
		list := make([]any, len(v))
		for i, item := range v {
			list[i] = yamlValue(item)
		}
		return list
	case json.Number:
		return &yaml.Node{Kind: yaml.ScalarNode, Value: v.String()}
	case string:
		// The encoder writes "<<" as a merge key, and a string of several lines
		// that starts with a space as a block that reads as another string.
		r, _ := utf8.DecodeRuneInString(v)
		if v == "<<" || unicode.IsSpace(r) && strings.Contains(v, "\n") {
			return &yaml.Node{Kind: yaml.ScalarNode, Style: yaml.DoubleQuotedStyle, Value: v}
		}
	}
	return v
}
