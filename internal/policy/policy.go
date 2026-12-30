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

// objectType is the first key of the rules for Kubernetes objects.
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
}

// Load returns the policy src, or nil when it has no rule.  It fails when a rule
// is not a type, a kind, a name and a struct, or when CUE cannot decide a level
// above the object, so that no rule is skipped without a word.  Apply calls
// reload to evaluate the component again.  Positions in errors are relative to
// root.
func Load(src Source, root string, reload func() (Source, error)) (*Policy, error) {
	rules, err := checkShape(src.Policy, root)
	if err != nil || len(rules) == 0 {
		return nil, err
	}
	return &Policy{copied: copyValue(src, rules), reload: reload, root: root}, nil
}

// copyValue copies the policy src, which has rules, into a new cue.Context.  It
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
	if got, err := checkShape(c, ""); err != nil || !slices.Equal(got, rules) {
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
// objects, and so each struct of each rule.  The syntax of v does not say so.  It
// also reports true for a policy that a definition passes on.
func inDefinition(v cue.Value) bool {
	if v.IsClosedRecursively() {
		return true
	}
	types, _ := level(v, "", "")
	return slices.ContainsFunc(types, func(t rule) bool {
		kinds, _ := level(t.value, "", "")
		return t.value.IsClosedRecursively() ||
			slices.ContainsFunc(kinds, func(k rule) bool { return k.value.IsClosedRecursively() })
	})
}

// rule is a field or a pattern of one level of a policy.
type rule struct {
	// label is the key as an error shows it.
	label string
	// exact holds the keys that the rule names, none for another pattern.
	exact []string
	value cue.Value
	// at is the rule itself, for its position.
	at cue.Value
}

// checkShape returns the path of each rule of the policy v.
func checkShape(v cue.Value, root string) ([]string, error) {
	var paths []string
	types, err := level(v, "spec.policy", root)
	if err != nil {
		return nil, err
	}
	for _, t := range types {
		path := "spec.policy" + t.label
		for _, name := range t.exact {
			if name != objectType {
				return nil, errors.Format("%s: %s is not a type that holos knows%s: the type of Kubernetes objects is %s", path, name, position(t.at.Pos(), root), objectType)
			}
		}
		kinds, err := level(t.value, path, root)
		if err != nil {
			return nil, err
		}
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
			for _, n := range names {
				path := path + n.label
				// CUE may know the body only with the object, so an error
				// in it counts when the rule selects one.
				if kind := n.value.IncompleteKind(); kind != cue.BottomKind && kind&cue.StructKind == 0 {
					return nil, errors.Format("%s is of type %s%s: the policy of an object is a struct", path, kind, position(n.at.Pos(), root))
				}
				paths = append(paths, path)
			}
		}
	}
	return paths, nil
}

// level returns the rules of the struct v, which is above the objects.  It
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
		return nil, errors.Format("%s is of type %s%s: the keys of a policy are a type, a kind and a name, such as object: [\"apps/v1/Deployment\"]: [\"kube-system/coredns\"]", path, v.IncompleteKind(), position(v.Pos(), root))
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
			rules = append(rules, rule{fmt.Sprintf("[%v]", p), exactKeys(p), value, p})
			continue
		}
		if sel.IsConstraint() {
			return nil, errors.Format("%s.%s%s: a key above the object has no ? and no !: use brackets, such as [%q]", path, sel, position(value.Pos(), root), sel.Unquoted())
		}
		rules = append(rules, rule{"." + sel.String(), []string{sel.Unquoted()}, value, value})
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

// exactKeys returns the keys that the pattern p names, which is a string or a
// disjunction of strings, and none for any other pattern.
func exactKeys(p cue.Value) []string {
	op, args := p.Expr()
	if op != cue.OrOp {
		if s, err := p.String(); err == nil {
			return []string{s}
		}
		return nil
	}
	var keys []string
	for _, arg := range args {
		keys = append(keys, exactKeys(arg)...)
	}
	return keys
}

// isKind reports whether s is <version>/<kind> or <group>/<version>/<kind>.
func isKind(s string) bool {
	parts := strings.Split(s, "/")
	return (len(parts) == 2 || len(parts) == 3) && !slices.Contains(parts, "")
}

// Types returns the types of data that the policy has rules for.
func (p *Policy) Types() []string { return []string{objectType} }
