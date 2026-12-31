package policy

import (
	"bytes"
	"encoding/json"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/cuecontext"
	cuejson "cuelang.org/go/encoding/json"
	"github.com/holos-run/holos/internal/errors"
)

// objectFile is the file name of each position in an object or a data file.
const objectFile = "holos:object"

// Apply unifies each Kubernetes object and each data file of files with the
// policy.  It returns the content of each file that the policy adds something
// to, by path, and modifies no file.  It returns no content when there is a
// problem.  When there is none, it also finds what [Unused] and
// [Policy.ObjectFiles] report.
func (p *Policy) Apply(files []File) (map[string][]byte, []Problem, error) {
	e, changed, problems, err := p.apply(files)
	if err != nil || len(problems) > 0 {
		return nil, problems, err
	}
	if err := p.findUsed(e); err != nil {
		return nil, nil, err
	}
	p.findObjectFiles(files)
	return changed, nil, nil
}

// apply returns what Apply does, and the evaluator that decided it.
func (p *Policy) apply(files []File) (*evaluator, map[string][]byte, []Problem, error) {
	if p.copied.Exists() {
		e := &evaluator{policy: p.copied, root: p.root}
		changed, problems, err := e.apply(files)
		if err != nil || !e.refused {
			return e, changed, problems, err
		}
	}
	src, err := p.reload()
	if err != nil {
		return nil, nil, nil, errors.Format("could not evaluate the component again for its policy: %w", err)
	}
	e := &evaluator{policy: src.Policy, files: src.Files, root: p.root}
	changed, problems, err := e.apply(files)
	return e, changed, problems, err
}

// evaluator unifies files with one value of a policy.
type evaluator struct {
	policy cue.Value
	files  []*ast.File
	root   string
	// above holds the rules of each kind and of each type of data file, so
	// that a subject is unified with the rules for its own only.
	above map[string]cue.Value
	// refused is set once the policy refuses a subject.
	refused bool
	// seenObjects holds the name of each object by its kind, and seenFiles the path
	// of each data file by its type.
	seenObjects, seenFiles map[string]map[string]bool
}

func (e *evaluator) apply(files []File) (map[string][]byte, []Problem, error) {
	e.seenObjects, e.seenFiles = make(map[string]map[string]bool), make(map[string]map[string]bool)
	changed := make(map[string][]byte)
	var problems []Problem
	for _, f := range files {
		unify := e.data
		if f.isObject() {
			unify = e.objects
		}
		data, found := unify(f)
		for _, problem := range found {
			problem.File = f.Path
			problems = append(problems, problem)
		}
		if data != nil {
			changed[f.Path] = data
		}
	}
	if len(problems) > 0 {
		return nil, problems, nil
	}
	return changed, nil, nil
}

// objects unifies each Kubernetes object of f with the policy.  It returns the
// content of the file when the policy adds something.
func (e *evaluator) objects(f File) ([]byte, []Problem) {
	docs, err := f.parse()
	if err != nil {
		return nil, []Problem{{Text: err.Error()}}
	}
	var problems []Problem
	changed := false
	values := make([]any, len(docs))
	for i, doc := range docs {
		values[i] = doc.data
		for j, o := range doc.objects {
			data, added, found := e.object(o)
			for _, problem := range found {
				problem.Object = o.String()
				problems = append(problems, problem)
			}
			if !added {
				continue
			}
			changed = true
			if doc.list {
				doc.data["items"].([]any)[j] = data
			} else {
				values[i] = data
			}
		}
	}
	if !changed || len(problems) > 0 {
		return nil, problems
	}
	data, err := f.marshal(values)
	if err != nil {
		return nil, []Problem{{Text: err.Error()}}
	}
	return data, nil
}

// object returns the object with what the policy adds, and whether it adds
// anything.
func (e *evaluator) object(o object) (map[string]any, bool, []Problem) {
	note(e.seenObjects, o.kind, o.name)
	s := o.subject()
	rule, err := e.rule(s)
	if err != nil {
		return nil, false, e.problems(s, cue.Value{}, err)
	}
	if !rule.Exists() {
		return nil, false, nil
	}
	result, err := unify(rule, o.value())
	if err != nil {
		return nil, false, e.problems(s, rule, err)
	}
	if err := result.Validate(cue.Concrete(true)); err != nil {
		return nil, false, e.problems(s, rule, err)
	}
	value, err := decodeValue(result)
	if err != nil {
		return nil, false, e.problems(s, rule, err)
	}
	merged, added := add(o.data, value)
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

// subject is an object or a data file, as the policy selects it.
type subject struct {
	// keys are the type and the keys below it.
	keys []string
	// secret is set when no error may show a value.
	secret bool
}

// rule returns what the policy has for s, which does not exist when the policy
// has nothing.  An optional selector also finds the patterns that fit, and
// evaluates no rule for another subject.
func (e *evaluator) rule(s subject) (cue.Value, error) {
	above, last := s.keys[:len(s.keys)-1], s.keys[len(s.keys)-1]
	id := strings.Join(above, "\x00")
	v, ok := e.above[id]
	if !ok {
		v = e.policy
		for _, key := range above {
			var err error
			if v, err = decided(v); err != nil {
				return absent(v, err)
			}
			v = v.LookupPath(optional(key))
		}
		if e.above == nil {
			e.above = make(map[string]cue.Value)
		}
		e.above[id] = v
	}
	v, err := decided(v)
	if err != nil {
		return absent(v, err)
	}
	return v.LookupPath(optional(last)), nil
}

func optional(key string) cue.Path { return cue.MakePath(cue.Str(key).Optional()) }

// absent returns no error for a value that does not exist.
func absent(v cue.Value, err error) (cue.Value, error) {
	if !v.Exists() {
		return cue.Value{}, nil
	}
	return v, err
}

// value returns what a rule for the object is unified with.
func (o object) value() map[string]any { return withoutNull(o.data) }

// withoutNull returns the object data without labels and annotations that are
// null, which count as absent.
func withoutNull(data map[string]any) map[string]any {
	metadata, ok := data["metadata"].(map[string]any)
	if !ok {
		return data
	}
	for _, key := range []string{"labels", "annotations"} {
		if v, ok := metadata[key]; ok && v == nil {
			metadata = without(metadata, key)
		}
	}
	data = without(data, "metadata")
	data["metadata"] = metadata
	return data
}

// unify returns data unified with rule.
func unify(rule cue.Value, data map[string]any) (cue.Value, error) {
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

// decodeValue returns v, which is concrete, as decodeJSON does.
func decodeValue(v cue.Value) (any, error) {
	data, err := v.MarshalJSON()
	if err != nil {
		return nil, err
	}
	values, err := decodeJSON(data)
	if err != nil {
		return nil, err
	}
	return values[0], nil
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
