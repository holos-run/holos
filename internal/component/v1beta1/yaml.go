package v1beta1

import (
	"bytes"
	"strings"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"go.yaml.in/yaml/v3"
)

// marshalResources returns the resources of list as a YAML stream.
func marshalResources(list []core.Resource) ([]byte, error) {
	if len(list) == 0 {
		return nil, nil // Close fails when nothing was encoded.
	}
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	for _, item := range list {
		if err := encoder.Encode(quoteBlocks(map[string]any(item), 0)); err != nil {
			return nil, err
		}
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// marshalYAML returns v as one YAML document.
func marshalYAML(v map[string]any) ([]byte, error) {
	return yaml.Marshal(quoteBlocks(v, 0))
}

// quoteBlocks returns a copy of v that has in double quotes each string that
// the yaml package would write as a block that no reader takes.  It writes a
// string of several lines as a literal block, |, which is wrong for a string
// that starts with:
//
//   - a tab, which a reader refuses where it expects the indentation.
//   - a space or a line break, for an item of a list or a field of such an item.
//     The block then gives its indentation as 4 (|4), and has 2.
//
// Every other string keeps its form.  A map key does too, also one that no
// reader takes.  near is above zero for an item of a list (2) and for a field
// of such an item (1).
func quoteBlocks(v any, near int) any {
	switch v := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(v))
		for key, value := range v {
			m[key] = quoteBlocks(value, near-1)
		}
		return m
	case []any:
		list := make([]any, len(v))
		for i, item := range v {
			list[i] = quoteBlocks(item, 2)
		}
		return list
	case string:
		if !strings.Contains(v, "\n") {
			return v
		}
		if v[0] == '\t' || near > 0 && startsBlank(v) {
			return &yaml.Node{Kind: yaml.ScalarNode, Style: yaml.DoubleQuotedStyle, Value: v}
		}
	}
	return v
}

// startsBlank reports whether s starts with a space or with a character that
// the yaml package takes as a line break.
func startsBlank(s string) bool {
	for _, prefix := range []string{" ", "\n", "\u0085", "\u2028", "\u2029"} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}
