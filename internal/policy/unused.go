package policy

import (
	"fmt"
	"slices"
	"strings"
)

// name is an exact name in a policy: a type other than object, a kind, or the
// name of an object or the path of a data file.  A misspelled one selects
// nothing.
type name struct {
	level nameLevel
	// above holds the types of a path, or the kinds of an object, that the
	// policy names.  It is empty below a pattern such as [_].
	above []string
	// in is the key above the name as a message shows it.
	in   string
	text string
	// used is set when the name selects a file or an object.
	used bool
	// lines are the lines of the policy that have the name.
	lines []string
}

type nameLevel int

const (
	typeName nameLevel = iota
	kindName
	objectKey
	pathKey
)

// id identifies the name in the policies of all components.
func (n name) id() string { return fmt.Sprintf("%d %s\x00%s", n.level, n.in, n.text) }

func (n name) String() string {
	var s string
	switch n.level {
	case typeName:
		s = "no file has the type " + n.text
	case kindName:
		s = "no object of the kind " + n.text
	case objectKey:
		s = "no object " + n.in + " " + n.text
	case pathKey:
		s = "no file of the type " + n.in + " has the path " + n.text
	}
	if len(n.lines) > 0 {
		s += " (" + strings.Join(n.lines, ", ") + ")"
	}
	return s
}

// key returns the key of the rule as a message shows it.
func (r rule) key() string {
	if len(r.exact) == 1 && !r.open {
		return r.exact[0]
	}
	return r.label
}

// exactNames returns the names that types, the rules of a policy, have.  objects
// holds the names of the objects by kind, and paths those of the data files by
// type.
func exactNames(types []rule, root string, objects, paths map[string]map[string]bool) []name {
	var names []name
	// add adds the names of rules, which stand below the rule above.
	add := func(level nameLevel, above rule, rules []rule, files map[string]map[string]bool) {
		var selected []map[string]bool
		for key, found := range files {
			if above.selects(key) {
				selected = append(selected, found)
			}
		}
		n := name{level: level, in: above.key()}
		if !above.open {
			n.above = above.exact
		}
		for _, r := range rules {
			n.lines = positions(root, r.at.Pos())
			for _, key := range r.exact {
				n.text = key
				n.used = slices.ContainsFunc(selected, func(found map[string]bool) bool { return found[key] })
				names = append(names, n)
			}
		}
	}
	for _, t := range types {
		if !t.objectOnly() {
			for _, key := range t.exact {
				names = append(names, name{level: typeName, text: key, used: len(paths[key]) > 0, lines: positions(root, t.at.Pos())})
			}
			add(pathKey, t, t.below, paths)
			continue
		}
		for _, k := range t.below {
			for _, key := range k.exact {
				names = append(names, name{level: kindName, text: key, used: len(objects[key]) > 0, lines: positions(root, k.at.Pos())})
			}
			add(objectKey, k, k.below, objects)
		}
	}
	return names
}

// note notes that key has name.
func note(names map[string]map[string]bool, key, name string) {
	if names[key] == nil {
		names[key] = make(map[string]bool)
	}
	names[key][name] = true
}

// findUsed sets which names of the policy select something that e unified.  The
// policy of e can be a copy, so the names keep their lines.
func (p *Policy) findUsed(e *evaluator) error {
	types, err := checkShape(e.policy, e.root)
	if err != nil {
		return err
	}
	used := make(map[string]bool)
	for _, n := range exactNames(types, e.root, e.seenObjects, e.seenFiles) {
		used[n.id()] = used[n.id()] || n.used
	}
	for i, n := range p.names {
		p.names[i].used = used[n.id()]
	}
	return nil
}

// Unused returns a warning for each type, object and path that policies name and
// that selects nothing in a component with that name in its policy.  It also
// returns the kinds that select nothing, but for one with a warning for each
// name below it.  Call it after [Policy.Apply] found no problem.
func Unused(policies []*Policy) (warnings, kinds []string) {
	var names []*name
	byID := make(map[string]*name)
	for _, p := range policies {
		for _, n := range p.names {
			first, ok := byID[n.id()]
			if !ok {
				names = append(names, &n)
				byID[n.id()] = &n
				continue
			}
			first.used = first.used || n.used
			for _, line := range n.lines {
				if !slices.Contains(first.lines, line) {
					first.lines = append(slices.Clone(first.lines), line)
				}
			}
		}
	}
	unused := func(level nameLevel) []*name {
		return slices.DeleteFunc(slices.Clone(names), func(n *name) bool { return n.used || n.level != level })
	}
	types := make(map[string]bool)
	for _, n := range unused(typeName) {
		types[n.text] = true
		warnings = append(warnings, n.String())
	}
	for _, n := range unused(pathKey) {
		// The warning for its type is enough.
		if len(n.above) == 0 || slices.ContainsFunc(n.above, func(s string) bool { return !types[s] }) {
			warnings = append(warnings, n.String())
		}
	}
	warned := make(map[string]bool)
	for _, n := range unused(objectKey) {
		warnings = append(warnings, n.String())
		for _, kind := range n.above {
			warned[kind] = true
		}
	}
	for _, n := range unused(kindName) {
		if !warned[n.text] {
			kinds = append(kinds, n.text)
		}
	}
	return warnings, kinds
}

// findObjectFiles finds the data files that hold a Kubernetes object, when the
// policy has a rule for objects.
func (p *Policy) findObjectFiles(files []File) {
	p.objectFiles = nil
	if !slices.Contains(p.types, objectType) {
		return
	}
	for _, f := range files {
		if !f.isObject() && f.holdsObject() {
			p.objectFiles = append(p.objectFiles, f)
		}
	}
}

// ObjectFiles returns the data files with a Kubernetes object, which no rule for
// objects selects, when the policy has such a rule.  Call it after
// [Policy.Apply] found no problem.
func (p *Policy) ObjectFiles() []File { return p.objectFiles }

// holdsObject reports whether a document of the data file is a Kubernetes object
// or a list of them.
func (f File) holdsObject() bool {
	if f.format() == "" {
		return false
	}
	values, err := f.values()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(values, func(v any) bool {
		doc, err := newDocument(v, "")
		return err == nil && len(doc.objects) > 0
	})
}
