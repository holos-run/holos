package policy

import (
	"bytes"
	"encoding/json"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/cuecontext"
	cuejson "cuelang.org/go/encoding/json"
	"github.com/holos-run/holos/internal/errors"
)

// objectFile is the file name of each position in an object.
const objectFile = "holos:object"

// Apply unifies each Kubernetes object of files with the policy.  It returns
// the content of each file that the policy adds something to, by path, and
// modifies no file.  It returns no content when there is a problem.
func (p *Policy) Apply(files []File) (map[string][]byte, []Problem, error) {
	if p.copied.Exists() {
		e := &evaluator{policy: p.copied, root: p.root}
		changed, problems, err := e.apply(files)
		if err != nil || !e.refused {
			return changed, problems, err
		}
	}
	src, err := p.reload()
	if err != nil {
		return nil, nil, errors.Format("could not evaluate the component again for its policy: %w", err)
	}
	e := &evaluator{policy: src.Policy, files: src.Files, root: p.root}
	return e.apply(files)
}

// evaluator unifies objects with one value of a policy.
type evaluator struct {
	policy cue.Value
	files  []*ast.File
	root   string
	// kinds holds the rules of each kind, so that an object is unified with
	// the rules for its kind only.
	kinds map[string]cue.Value
	// refused is set once the policy refuses an object.
	refused bool
}

func (e *evaluator) apply(files []File) (map[string][]byte, []Problem, error) {
	changed := make(map[string][]byte)
	var problems []Problem
	for _, f := range files {
		docs, err := f.parse()
		if err != nil {
			problems = append(problems, Problem{File: f.Path, Text: err.Error()})
			continue
		}
		fileChanged := false
		for i, doc := range docs {
			for j, o := range doc.objects {
				data, added, found := e.unify(o)
				for _, problem := range found {
					problem.File, problem.Object = f.Path, o.String()
					problems = append(problems, problem)
				}
				if !added {
					continue
				}
				fileChanged = true
				if doc.list {
					doc.data["items"].([]any)[j] = data
				} else {
					docs[i].data = data
				}
			}
		}
		if !fileChanged || len(problems) > 0 {
			continue
		}
		if changed[f.Path], err = f.marshal(docs); err != nil {
			problems = append(problems, Problem{File: f.Path, Text: err.Error()})
		}
	}
	if len(problems) > 0 {
		return nil, problems, nil
	}
	return changed, nil, nil
}

// unify returns the object with what the policy adds, and whether it adds
// anything.
func (e *evaluator) unify(o object) (map[string]any, bool, []Problem) {
	rule, err := e.rule(o)
	if err != nil {
		return nil, false, e.problems(o, cue.Value{}, err)
	}
	if !rule.Exists() {
		return nil, false, nil
	}
	result, err := unify(rule, o)
	if err != nil {
		return nil, false, e.problems(o, rule, err)
	}
	if err := result.Validate(cue.Concrete(true)); err != nil {
		return nil, false, e.problems(o, rule, err)
	}
	data, err := result.MarshalJSON()
	if err != nil {
		return nil, false, e.problems(o, rule, err)
	}
	values, err := decodeJSON(data)
	if err != nil {
		return nil, false, e.problems(o, rule, err)
	}
	merged, added := add(o.data, values[0])
	if !added {
		return nil, false, nil
	}
	unified := merged.(map[string]any)
	if n, err := newObject(unified, o.where); err != nil || n.String() != o.String() {
		e.refused = true
		return nil, false, []Problem{{
			Field:     "metadata.namespace",
			Text:      "the policy cannot add it, since the policy selected the object without it",
			Positions: positions(e.root, rule.LookupPath(cue.ParsePath("metadata.namespace")).Pos()),
		}}
	}
	return unified, true, nil
}

// rule returns what the policy has for the object, which does not exist when
// the policy has nothing.  An optional selector also finds the patterns that
// fit, and evaluates no rule for another object.
func (e *evaluator) rule(o object) (cue.Value, error) {
	kind, ok := e.kinds[o.kind]
	if !ok {
		types, err := decided(e.policy.LookupPath(optional(objectType)))
		if err != nil {
			return absent(types, err)
		}
		kind = types.LookupPath(optional(o.kind))
		if e.kinds == nil {
			e.kinds = make(map[string]cue.Value)
		}
		e.kinds[o.kind] = kind
	}
	names, err := decided(kind)
	if err != nil {
		return absent(names, err)
	}
	return names.LookupPath(optional(o.name)), nil
}

func optional(key string) cue.Path { return cue.MakePath(cue.Str(key).Optional()) }

// absent returns no error for a value that does not exist.
func absent(v cue.Value, err error) (cue.Value, error) {
	if !v.Exists() {
		return cue.Value{}, nil
	}
	return v, err
}

// unify returns the object unified with rule.  Labels and annotations that are
// null count as absent.
func unify(rule cue.Value, o object) (cue.Value, error) {
	data := o.data
	if metadata, ok := data["metadata"].(map[string]any); ok {
		data = without(data, "metadata")
		for _, key := range []string{"labels", "annotations"} {
			if v, ok := metadata[key]; ok && v == nil {
				metadata = without(metadata, key)
			}
		}
		data["metadata"] = metadata
	}
	src, err := encode(data)
	if err != nil {
		return cue.Value{}, err
	}
	expr, err := cuejson.Extract(objectFile, src)
	if err != nil {
		return cue.Value{}, err
	}
	v := cuecontext.New().BuildExpr(expr)
	return rule.Unify(v), v.Err()
}

// without returns a copy of m that has no key.
func without(m map[string]any, key string) map[string]any {
	c := make(map[string]any, len(m))
	for k, v := range m {
		if k != key {
			c[k] = v
		}
	}
	return c
}

func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return buf.Bytes(), err
}

// add returns have with what unified has besides, and whether that is
// anything.  Unification only adds, so every value of have stays as the file
// has it, also a number that CUE would write in another way.
func add(have, unified any) (any, bool) {
	switch have := have.(type) {
	case nil:
		// Labels or annotations that are null, or null in both.
		if m, ok := unified.(map[string]any); ok && len(m) > 0 {
			return m, true
		}
	case map[string]any:
		unified, _ := unified.(map[string]any)
		result, added := without(have, ""), false
		if v, ok := have[""]; ok {
			result[""] = v
		}
		for key, u := range unified {
			h, ok := have[key]
			if !ok {
				result[key], added = u, true
				continue
			}
			v, a := add(h, u)
			result[key], added = v, added || a
		}
		return result, added
	case []any:
		unified, _ := unified.([]any)
		result, added := make([]any, len(have)), false
		copy(result, have)
		for i, u := range unified {
			if i >= len(have) {
				result, added = append(result, u), true
				continue
			}
			v, a := add(have[i], u)
			result[i], added = v, added || a
		}
		return result, added
	}
	return have, false
}
