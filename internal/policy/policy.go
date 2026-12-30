// Package policy unifies the final files of a component with its policy, the
// field spec.policy of a v1beta1 TaskSet (doc/design/v1beta1/resources.md).
//
// [Load] checks the shape of the policy and copies it into a cue.Context of its
// own, since a kept value of the component keeps the whole evaluated site in
// memory.  [Policy.Apply] unifies files with the copy.  CUE gives a copy no
// positions, so when the copy refuses an object, Apply evaluates the component
// again and lets the original decide.  Its errors name the lines of the site.
// The original also decides when a copy could mean something else.
package policy

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/format"
	"cuelang.org/go/cue/parser"
	"github.com/holos-run/holos/internal/errors"
	"golang.org/x/mod/semver"
)

// objectType is the first key of the rules for Kubernetes objects, which are
// selected by kind and name.  Under any other type, the next key is the path of a
// data file.
const objectType = "object"

// Source is a policy in the value of its component.
type Source struct {
	// Policy is the value of spec.policy.
	Policy cue.Value
	// Files are the CUE files of the component and of the packages it
	// imports.  They tell the text of an error() from a message of CUE.
	Files []*ast.File
}

// Policy is the policy of one component.  It is not safe for concurrent use.
type Policy struct {
	// copied is the copy of the policy.  It does not exist when a copy could
	// decide something else than the policy.
	copied cue.Value
	reload func() (Source, error)
	root   string
	types  []string
	// names are the exact names of the rules.
	names []name
	// objectFiles are the data files that hold a Kubernetes object.
	objectFiles []File
}

// Load returns the policy src, or nil when it has no rule.  It fails when a rule
// is not a type, the keys below it and a struct, or when CUE cannot decide a
// level above the struct, so that no rule is skipped without a word.  Apply calls
// reload to evaluate the component again.  Positions in errors are relative to
// root.
func Load(src Source, root string, reload func() (Source, error)) (*Policy, error) {
	types, err := checkShape(src.Policy, root)
	if err != nil || len(types) == 0 {
		return nil, err
	}
	return &Policy{
		copied: copyValue(src, rulePaths("", types)),
		reload: reload,
		root:   root,
		types:  typeNames(types),
		names:  exactNames(types, root, nil, nil),
	}, nil
}

// copyValue copies the policy src, which has rules at the paths rules, into a new cue.Context.  It
// returns the zero value when the copy is not known to decide as src does.
func copyValue(src Source, rules []string) cue.Value {
	version, ok := language(src.Files)
	if !ok || inDefinition(src.Policy) {
		return cue.Value{}
	}
	text, err := format.Node(src.Policy.Syntax(cue.All(), cue.Raw(), cue.InlineImports(true)))
	if err != nil {
		return cue.Value{}
	}
	file, err := parser.ParseFile("holos:policy", text, parser.Version(version))
	if err != nil {
		return cue.Value{}
	}
	c := cuecontext.New().BuildFile(file)
	if got, err := checkShape(c, ""); err != nil || !slices.Equal(rulePaths("", got), rules) {
		return cue.Value{}
	}
	return c
}

// language returns the CUE language version of files, and false when a copy of
// their values in one file could mean something else: the language decides what
// an embedded definition closes and how == compares structs.
func language(files []*ast.File) (string, bool) {
	var version string
	for _, f := range files {
		x := f.Pos().Experiment()
		v := x.LanguageVersion()
		if v == "" || len(x.Experiments()) > 0 {
			return "", false
		}
		if version != "" && semver.MajorMinor(v) != semver.MajorMinor(version) {
			return "", false
		}
		version = v
	}
	return version, version != ""
}

// inDefinition reports whether a definition may close the policy v above the
// rules, and so each struct of each rule.  The syntax of v does not say so.  It
// also reports true for a policy that a definition passes on.
func inDefinition(v cue.Value) bool {
	if v.IsClosedRecursively() {
		return true
	}
	types, _ := level(v, "", "")
	return slices.ContainsFunc(types, func(t rule) bool {
		if t.value.IsClosedRecursively() {
			return true
		}
		if t.dataOnly() {
			return false // the next level has the rules
		}
		kinds, _ := level(t.value, "", "")
		return slices.ContainsFunc(kinds, func(k rule) bool { return k.value.IsClosedRecursively() })
	})
}

// rule is a field or a pattern of one level of a policy.
type rule struct {
	// label is the key as an error shows it.
	label string
	// exact holds the keys that the rule names, none for another pattern.
	exact []string
	// open is set when the rule can also select a key that it does not name.
	open  bool
	value cue.Value
	// at is the rule itself, for its position.
	at cue.Value
	// below are the rules of the next level, none for an object or a data file.
	below []rule
}

// selects reports whether the rule selects key.
func (r rule) selects(key string) bool {
	return slices.Contains(r.exact, key) || r.open && matches(r.at, key)
}

// objectOnly reports whether the rule for a type is for Kubernetes objects only.
func (r rule) objectOnly() bool {
	return !r.open && !slices.ContainsFunc(r.exact, func(s string) bool { return s != objectType })
}

// dataOnly reports whether the rule for a type is for data files only.
func (r rule) dataOnly() bool {
	if !r.open {
		return !slices.Contains(r.exact, objectType)
	}
	return !matches(r.at, objectType)
}

// checkShape returns the rules of the policy v for each type, with the levels
// below them.  A type without a rule is left out.
func checkShape(v cue.Value, root string) ([]rule, error) {
	rules, err := level(v, "spec.policy", root)
	if err != nil {
		return nil, err
	}
	var types []rule
	for _, t := range rules {
		path := "spec.policy" + t.label
		keys, err := level(t.value, path, root)
		if err != nil {
			return nil, err
		}
		switch {
		case len(keys) == 0:
			continue
		case t.objectOnly():
			t.below, err = checkObjects(keys, path, root)
		case t.dataOnly():
			t.below, err = keys, checkFiles(keys, path, root)
		case !slices.ContainsFunc(keys, hasRules):
			continue // a schema, such as [string]: [string]: _
		default:
			err = errors.Format("%s%s selects Kubernetes objects and data files: write the rules for %s, which have a kind and a name, apart from those for other types, which have a path", path, position(t.at.Pos(), root), objectType)
		}
		if err != nil {
			return nil, err
		}
		if len(t.below) > 0 {
			types = append(types, t)
		}
	}
	return types, nil
}

// typeNames returns the types that types, the rules of a policy, are for,
// sorted.
func typeNames(types []rule) []string {
	var names []string
	for _, t := range types {
		if t.open {
			names = append(names, t.label)
			continue
		}
		names = append(names, t.exact...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// rulePaths returns the path of each object or data file that rules selects.
func rulePaths(path string, rules []rule) []string {
	var paths []string
	for _, r := range rules {
		if len(r.below) == 0 {
			paths = append(paths, path+r.label)
			continue
		}
		paths = append(paths, rulePaths(path+r.label, r.below)...)
	}
	return paths
}

// hasRules reports whether the value of r has a field or a pattern.
func hasRules(r rule) bool {
	rules, err := level(r.value, "", "")
	return err != nil || len(rules) > 0 || r.value.IsClosed()
}

// checkObjects returns the rules of kinds, the rules for objects at path, that
// have a rule for a name below them.
func checkObjects(kinds []rule, path, root string) ([]rule, error) {
	var found []rule
	for _, k := range kinds {
		path := path + k.label
		for _, name := range k.exact {
			if !isKind(name) {
				return nil, errors.Format("%s: %s is not <apiVersion>/<kind>, such as apps/v1/Deployment%s", path, name, position(k.at.Pos(), root))
			}
		}
		names, err := level(k.value, path, root)
		if err != nil {
			return nil, err
		}
		if err := checkStructs(names, path, root, "an object"); err != nil {
			return nil, err
		}
		if len(names) > 0 {
			k.below = names
			found = append(found, k)
		}
	}
	return found, nil
}

// checkFiles checks files, the rules for data files at path.
func checkFiles(files []rule, path, root string) error {
	for _, f := range files {
		for _, name := range f.exact {
			if !fs.ValidPath(name) || name == "." {
				return errors.Format("%s%s: %q is not the path of a file below the write-to directory, such as projects/books.json%s", path, f.label, name, position(f.at.Pos(), root))
			}
		}
	}
	return checkStructs(files, path, root, "a data file")
}

// checkStructs fails when the value of a rule cannot be a struct.
func checkStructs(rules []rule, path, root, what string) error {
	for _, r := range rules {
		// CUE may know the body only with the object, so an error in it
		// counts when the rule selects one.
		if kind := r.value.IncompleteKind(); kind != cue.BottomKind && kind&cue.StructKind == 0 {
			return errors.Format("%s is of type %s%s: the policy of %s is a struct", path+r.label, kind, position(r.at.Pos(), root), what)
		}
	}
	return nil
}

// level returns the rules of the struct v, which is above the objects and files.  It
// fails when v is anything else, or not decided.  CUE reports neither from
// Validate nor from Fields that it could not decide a condition.
func level(v cue.Value, path, root string) ([]rule, error) {
	v, err := decided(v)
	if err != nil {
		return nil, errors.Format("%s: %w", path, err)
	}
	if isTop(v) {
		return nil, nil
	}
	if v.Kind() != cue.StructKind {
		return nil, errors.Format("%s is of type %s%s: the keys of a policy are a type, a kind and a name, such as object: [\"apps/v1/Deployment\"]: [\"kube-system/coredns\"], or a type and a path, such as settings: [\"projects/books.json\"]", path, v.IncompleteKind(), position(v.Pos(), root))
	}
	iter, err := v.Fields(cue.Patterns(true), cue.Optional(true))
	if err != nil {
		return nil, errors.Format("%s: %w", path, err)
	}
	var rules []rule
	for iter.Next() {
		sel, value := iter.Selector(), iter.Value()
		if isTop(value) {
			continue
		}
		if sel.ConstraintType() == cue.PatternConstraint {
			p := sel.Pattern()
			if err := p.Err(); err != nil {
				return nil, errors.Format("%s: %w", path, err)
			}
			exact, open := exactKeys(p)
			rules = append(rules, rule{label: fmt.Sprintf("[%v]", p), exact: exact, open: open, value: value, at: p})
			continue
		}
		if sel.IsConstraint() {
			return nil, errors.Format("%s.%s%s: a key above the object or the file has no ? and no !: use brackets, such as [%q]", path, sel, position(value.Pos(), root), sel.Unquoted())
		}
		rules = append(rules, rule{label: "." + sel.String(), exact: []string{sel.Unquoted()}, value: value, at: value})
	}
	return rules, nil
}

// isTop reports whether v is _, such as in [string]: _ of a schema.  A validator
// such as matchN is of the same kind.
func isTop(v cue.Value) bool {
	if v.IncompleteKind() != cue.TopKind {
		return false
	}
	id, ok := v.Syntax(cue.Raw()).(*ast.Ident)
	return ok && id.Name == "_"
}

// decided returns the default of v, or an error when v is one or is not
// complete.
func decided(v cue.Value) (cue.Value, error) {
	if err := v.Err(); err != nil {
		return v, err
	}
	v, _ = v.Default()
	return v, v.Err()
}

// matches reports whether the pattern p selects key.
func matches(p cue.Value, key string) bool {
	return p.Unify(cuecontext.New().Encode(key)).Err() == nil
}

// exactKeys returns the keys that the pattern p names, which is a string or a
// disjunction of strings.  open is true when p has another part too, such as a
// regular expression.
func exactKeys(p cue.Value) (keys []string, open bool) {
	op, args := p.Expr()
	switch op {
	case cue.OrOp:
		for _, arg := range args {
			k, o := exactKeys(arg)
			keys, open = append(keys, k...), open || o
		}
		return keys, open
	case cue.AndOp:
		for _, arg := range args {
			k, o := exactKeys(arg)
			if o {
				continue
			}
			return slices.DeleteFunc(k, func(s string) bool { return !matches(p, s) }), false
		}
		return nil, true
	}
	if _, ok := p.Default(); ok {
		return nil, true // String returns the default only
	}
	if s, err := p.String(); err == nil {
		return []string{s}, false
	}
	return nil, true
}

// isKind reports whether s is <version>/<kind> or <group>/<version>/<kind>.
func isKind(s string) bool {
	parts := strings.Split(s, "/")
	return (len(parts) == 2 || len(parts) == 3) && !slices.Contains(parts, "")
}

// Types returns the types of data that the policy has rules for, sorted.  A
// pattern is in brackets.
func (p *Policy) Types() []string { return p.types }
