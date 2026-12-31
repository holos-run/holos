package policy

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"cuelang.org/go/cue"
	"github.com/holos-run/holos/internal/errors"
	goyaml "go.yaml.in/yaml/v3"
)

// entryFields are the fields of the entry that a rule for a data file is
// unified with (resources.md V1).  Holos writes data only.
var entryFields = []string{"path", "format", "data"}

// data unifies the data file f with what the policy has for its type and path.
// It returns the content of the file when the policy adds something.  A file
// that no rule selects is not read.
func (e *evaluator) data(f File) ([]byte, []Problem) {
	note(e.seenFiles, f.Type, f.Path)
	s := subject{keys: []string{f.Type, f.Path}}
	rule, err := e.rule(s)
	if err != nil {
		return nil, e.problems(s, cue.Value{}, err)
	}
	if !rule.Exists() || isTop(rule) {
		return nil, nil
	}
	entry, node, err := f.entry()
	if err != nil {
		return nil, []Problem{{Text: err.Error()}}
	}
	s.secret = hasSecret(entry["data"])
	result, err := unify(rule, entry)
	if err != nil {
		return nil, e.problems(s, rule, err)
	}
	result, _ = result.Default()
	if problems := e.checkEntry(f, entry, result); len(problems) > 0 {
		return nil, problems
	}
	if err := result.Validate(cue.Concrete(true)); err != nil {
		return nil, e.problems(s, rule, err)
	}
	if entry["format"] == nil {
		return nil, nil
	}
	unified, err := decodeValue(result.LookupPath(cue.ParsePath("data")))
	if err != nil {
		return nil, e.problems(s, rule, err)
	}
	merged, added := add(entry["data"], unified)
	if !added {
		return nil, nil
	}
	var data []byte
	if node != nil {
		if err = addToNode(node.Content[0], entry["data"], unified); err == nil {
			data, err = f.marshalNode(node, merged)
		}
	} else {
		data, err = f.marshal([]any{merged})
	}
	if err != nil {
		return nil, []Problem{{Text: err.Error()}}
	}
	return data, nil
}

// entry returns what a rule for the data file f is unified with, and the node of a
// YAML file.  A file of another format has no format and no data.  With an error
// the entry has no data.
func (f File) entry() (entry map[string]any, node *goyaml.Node, err error) {
	entry = map[string]any{"path": f.Path}
	format := f.format()
	if format == "" {
		return entry, nil, nil
	}
	entry["format"] = format
	var value any
	if format == formatJSON {
		value, err = f.jsonValue()
	} else if node, err = f.dataNode(); err == nil && node != nil {
		value, err = nodeValue(node)
	}
	if err != nil {
		return entry, nil, err
	}
	entry["data"] = value
	return entry, node, nil
}

// checkEntry returns a problem for each field that the policy names and the
// entry of the file does not have, since holos would not write it.
func (e *evaluator) checkEntry(f File, entry map[string]any, result cue.Value) []Problem {
	iter, err := result.Fields(cue.Optional(true))
	if err != nil {
		return nil // Validate has the error
	}
	var problems []Problem
	for iter.Next() {
		sel := iter.Selector()
		name := sel.Unquoted()
		p := Problem{Field: name, Positions: positions(e.root, iter.Value().Pos())}
		switch {
		case !slices.Contains(entryFields, name):
			p.Text = "is not a field of a data file, which has path, format and data"
		case entry[name] != nil || name == "data" && entry["format"] != nil:
			continue
		case sel.ConstraintType() == cue.OptionalConstraint:
			continue
		default:
			p.Text = fmt.Sprintf("the name of the file says neither JSON nor YAML, so it has no %s: set artifact: format: on the task %s, or use a rule for its path alone", name, f.Task)
		}
		e.refused = true
		problems = append(problems, p)
	}
	return problems
}

// jsonValue returns the one value that a JSON data file holds.  Its errors never
// have a value of the file.
func (f File) jsonValue() (any, error) {
	values, err := decodeJSON(f.Data)
	if err != nil {
		return nil, err
	}
	if len(values) != 1 {
		return nil, fmt.Errorf("the file has %d values, and a policy can select a data file with one only", len(values))
	}
	// A reader can take either of two fields with one name, and decodeJSON
	// replaces a character that is not valid.
	if !jsontext.Value(f.Data).IsValid() {
		return nil, errors.New("the JSON has a field twice, or a character that is not valid Unicode")
	}
	return values[0], nil
}

// hasSecret reports whether v holds a Kubernetes Secret, which a data file may
// do, so that no error may show a value of it.
func hasSecret(v any) bool {
	switch v := v.(type) {
	case map[string]any:
		kind := fmt.Sprintf("%v/%v", v["apiVersion"], v["kind"])
		if kind == secretKind || kind == secretKind+"List" {
			return true
		}
		for _, field := range v {
			if hasSecret(field) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, hasSecret)
	}
	return false
}
