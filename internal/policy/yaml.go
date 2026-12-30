package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/holos-run/holos/internal/errors"
	goyaml "go.yaml.in/yaml/v3"
)

// A YAML data file has readers that disagree about an unquoted on, 010 or 1.20,
// other than Kubernetes objects, which only kubectl reads.  So holos adds to the
// nodes of the file and keeps the text of every value, with its comment, tag and
// anchor.

// dataNode returns the root node of a YAML data file, or nil when the file is
// empty.  Its errors never have a value of the file.
func (f File) dataNode() (*goyaml.Node, error) {
	var root *goyaml.Node
	d := goyaml.NewDecoder(bytes.NewReader(f.Data))
	for {
		var doc goyaml.Node
		if err := d.Decode(&doc); err == io.EOF {
			return root, nil
		} else if err != nil {
			return nil, fmt.Errorf("not valid YAML%s", yamlLine(err))
		}
		if doc.Content[0].ShortTag() == "!!null" {
			continue // an empty document
		}
		if root != nil {
			return nil, errors.New("the file has several documents, and a policy can select a data file with one only")
		}
		// Decode finds an anchor that contains itself, or too many aliases.
		var v any
		if err := doc.Decode(&v); err != nil {
			return nil, fmt.Errorf("not valid YAML%s", yamlLine(err))
		}
		root = &doc
	}
}

// nodeValue returns the value of n, as decodeJSON does.  A key is the text that
// the file has, and so is a scalar that JSON has no type for, such as a date.
func nodeValue(n *goyaml.Node) (any, error) {
	switch n.Kind {
	case goyaml.DocumentNode:
		return nodeValue(n.Content[0])
	case goyaml.AliasNode:
		return nodeValue(n.Alias)
	case goyaml.MappingNode:
		return mappingValue(n)
	case goyaml.SequenceNode:
		list := make([]any, len(n.Content))
		for i, item := range n.Content {
			v, err := nodeValue(item)
			if err != nil {
				return nil, err
			}
			list[i] = v
		}
		return list, nil
	}
	switch n.ShortTag() {
	case "!!null":
		return nil, nil
	case "!!bool", "!!int", "!!float":
		if json.Valid([]byte(n.Value)) && n.ShortTag() != "!!bool" {
			return json.Number(n.Value), nil
		}
		var v any
		if err := n.Decode(&v); err != nil {
			return nil, fmt.Errorf("not valid YAML at its line %d", n.Line)
		}
		data, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("the number at line %d is not one that JSON can hold", n.Line)
		}
		values, err := decodeJSON(data)
		if err != nil {
			return nil, err
		}
		return values[0], nil
	}
	return n.Value, nil
}

// mappingValue returns the value of the mapping n, with what its merge keys add.
func mappingValue(n *goyaml.Node) (map[string]any, error) {
	m := make(map[string]any)
	seen := make(map[string]bool)
	var merges []*goyaml.Node
	for i := 0; i < len(n.Content); i += 2 {
		key, value := deref(n.Content[i]), n.Content[i+1]
		if key.ShortTag() == "!!merge" {
			// Readers disagree about any other form.
			if key.Value != "<<" || i > 0 {
				return nil, fmt.Errorf("the merge key at line %d is not the first key of its mapping", key.Line)
			}
			merges = append(merges, value)
			continue
		}
		if key.Kind != goyaml.ScalarNode {
			return nil, fmt.Errorf("the key at line %d is not a string", n.Content[i].Line)
		}
		id := keyID(key)
		if _, ok := m[key.Value]; ok || seen[id] {
			return nil, fmt.Errorf("the key at line %d is there twice", n.Content[i].Line)
		}
		v, err := nodeValue(value)
		if err != nil {
			return nil, err
		}
		m[key.Value], seen[id] = v, true
	}
	for _, merge := range merges {
		from := []*goyaml.Node{merge}
		if list := deref(merge); list.Kind == goyaml.SequenceNode {
			from = list.Content
		}
		for _, node := range from {
			v, err := nodeValue(node)
			if err != nil {
				return nil, err
			}
			added, ok := v.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("not valid YAML at its line %d", merge.Line)
			}
			for key, v := range added {
				if _, ok := m[key]; !ok {
					m[key] = v
				}
			}
		}
	}
	return m, nil
}

// keyID returns the same string for two keys that a reader can take for one, such
// as 1 and 0x1, or on and true.
func keyID(key *goyaml.Node) string {
	if key.Style&quotedStyle == 0 {
		switch strings.ToLower(key.Value) {
		case "true", "yes", "on":
			return "!!bool true"
		case "false", "no", "off":
			return "!!bool false"
		}
	}
	switch tag := key.ShortTag(); tag {
	case "!!null":
		return tag
	case "!!int", "!!float":
		var f float64
		if err := key.Decode(&f); err == nil {
			return fmt.Sprintf("!!float %g", f)
		}
	}
	return "!!str " + key.Value
}

// deref returns the node that n stands for.
func deref(n *goyaml.Node) *goyaml.Node {
	for n.Kind == goyaml.AliasNode {
		n = n.Alias
	}
	return n
}

// addToNode adds to n, which has the value have, what unified has besides.
func addToNode(n *goyaml.Node, have, unified any) error {
	n = deref(n)
	switch unified := unified.(type) {
	case map[string]any:
		have, _ := have.(map[string]any)
		for _, key := range slices.Sorted(maps.Keys(unified)) {
			if value := field(n, key); value != nil {
				if err := addToNode(value, have[key], unified[key]); err != nil {
					return err
				}
				continue
			}
			if h, ok := have[key]; ok { // from a merge key
				if _, added := add(h, unified[key]); added {
					return fmt.Errorf("the policy adds to a value that the mapping at line %d has from a merge key: write the value out", n.Line)
				}
				continue
			}
			n.Content = append(n.Content, stringNode(key), newNode(unified[key]))
		}
	case []any:
		have, _ := have.([]any)
		for i, value := range unified {
			if i >= len(n.Content) {
				n.Content = append(n.Content, newNode(value))
				continue
			}
			var h any
			if i < len(have) {
				h = have[i]
			}
			if err := addToNode(n.Content[i], h, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// field returns the value of the key in the mapping n itself, or nil.
func field(n *goyaml.Node, key string) *goyaml.Node {
	if n.Kind != goyaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		if k := deref(n.Content[i]); k.ShortTag() != "!!merge" && k.Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// newNode returns the node of a value that the policy adds.
func newNode(v any) *goyaml.Node {
	switch v := v.(type) {
	case map[string]any:
		n := &goyaml.Node{Kind: goyaml.MappingNode, Tag: "!!map"}
		for _, key := range slices.Sorted(maps.Keys(v)) {
			n.Content = append(n.Content, stringNode(key), newNode(v[key]))
		}
		return n
	case []any:
		n := &goyaml.Node{Kind: goyaml.SequenceNode, Tag: "!!seq"}
		for _, item := range v {
			n.Content = append(n.Content, newNode(item))
		}
		return n
	case string:
		return stringNode(v)
	case nil:
		return &goyaml.Node{Kind: goyaml.ScalarNode, Tag: "!!null", Value: "null"}
	case json.Number:
		return &goyaml.Node{Kind: goyaml.ScalarNode, Value: yamlNumber(string(v))}
	default:
		return &goyaml.Node{Kind: goyaml.ScalarNode, Tag: "!!bool", Value: fmt.Sprint(v)}
	}
}

var (
	// plainRE matches a string that no reader takes for another type, but for
	// the words of wordRE.
	plainRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_./-]*( [A-Za-z0-9_./-]+)*$`)
	wordRE  = regexp.MustCompile(`^(?i:y|n|yes|no|on|off|true|false|null)$`)
	// exponentRE matches a number with an exponent.
	exponentRE = regexp.MustCompile(`^(-?[0-9]+)(\.[0-9]+)?[eE]([-+]?)([0-9]+)$`)
)

func stringNode(s string) *goyaml.Node {
	n := &goyaml.Node{Kind: goyaml.ScalarNode, Tag: "!!str", Value: s}
	if !plainRE.MatchString(s) || wordRE.MatchString(s) {
		n.Style = goyaml.DoubleQuotedStyle
	}
	return n
}

// yamlNumber returns the JSON number s for YAML 1.1 too, which needs a fraction
// and a sign with an exponent.
func yamlNumber(s string) string {
	m := exponentRE.FindStringSubmatch(s)
	if m == nil {
		return s
	}
	fraction, sign := m[2], m[3]
	if fraction == "" {
		fraction = ".0"
	}
	if sign == "" {
		sign = "+"
	}
	return m[1] + fraction + "e" + sign + m[4]
}

// marshalNode returns the file with the root node root, which has the value
// want.  It fails when the file would read in another way.
func (f File) marshalNode(root *goyaml.Node, want any) ([]byte, error) {
	if directiveRE.Match(f.Data) {
		return nil, errors.New("the policy changes the file, and holos cannot keep its directive, such as %YAML")
	}
	literalStyle(root)
	var buf bytes.Buffer
	e := goyaml.NewEncoder(&buf)
	e.SetIndent(2)
	if err := e.Encode(root); err != nil {
		return nil, errNodeNotKept
	}
	if err := e.Close(); err != nil {
		return nil, errNodeNotKept
	}
	f.Data = buf.Bytes()
	written, err := f.dataNode()
	if err != nil || written == nil {
		return nil, errNodeNotKept
	}
	if n := changedNode(root, written); n != nil {
		return nil, fmt.Errorf("%w (line %d)", errNodeNotKept, n.Line)
	}
	value, err := nodeValue(written)
	if err != nil {
		return nil, errNodeNotKept
	}
	if !same(value, want) {
		return nil, errors.New("the policy changes a value that has an anchor, and holos cannot change it without the aliases of it: write the values out")
	}
	return f.Data, nil
}

// literalStyle changes each folded scalar below n to a literal one, since the
// library loses line breaks of a folded one.
func literalStyle(n *goyaml.Node) {
	if n.Style&goyaml.FoldedStyle != 0 {
		n.Style = n.Style&^goyaml.FoldedStyle | goyaml.LiteralStyle
	}
	for _, child := range n.Content {
		literalStyle(child)
	}
}

var directiveRE = regexp.MustCompile(`(?m)^%(YAML|TAG)\b`)

var errNodeNotKept = errors.New("holos cannot write the YAML of the file so that each value stays as it is, and the policy changes the file: write simpler YAML, or JSON")

const quotedStyle = goyaml.SingleQuotedStyle | goyaml.DoubleQuotedStyle | goyaml.LiteralStyle | goyaml.FoldedStyle

// changedNode returns the first node below a that a reader can take for another
// one than its counterpart below b, or nil.
func changedNode(a, b *goyaml.Node) *goyaml.Node {
	if a.Kind != b.Kind || a.Value != b.Value || a.Anchor != b.Anchor ||
		a.ShortTag() != b.ShortTag() ||
		a.Style&goyaml.TaggedStyle != b.Style&goyaml.TaggedStyle ||
		(a.Style&quotedStyle == 0) != (b.Style&quotedStyle == 0) ||
		len(a.Content) != len(b.Content) {
		return a
	}
	for i := range a.Content {
		if n := changedNode(a.Content[i], b.Content[i]); n != nil {
			return n
		}
	}
	return nil
}
