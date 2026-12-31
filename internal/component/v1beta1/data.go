package v1beta1

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"go.yaml.in/yaml/v3"
)

// marshalData returns the value of a Data task as a file of its format.  JSON
// has the form that package policy writes, so a policy that adds a field to the
// file leaves the other lines as they are.
func marshalData(d core.Data) ([]byte, error) {
	value, err := dataValue(d.Value, d.Format, "value")
	if err != nil {
		return nil, err
	}
	switch d.Format {
	case "json":
		var buf bytes.Buffer
		encoder := json.NewEncoder(&buf)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(value); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	case "yaml":
		data, err := yaml.Marshal(quoteBlocks(value, 0))
		if err != nil {
			return nil, err
		}
		// The yaml package writes a few field names so that no reader takes the
		// file, such as one that starts with a tab and has a line break.
		var node yaml.Node
		if err := yaml.Unmarshal(data, &node); err != nil {
			return nil, errors.Format("the value has a field name that holos cannot write to YAML")
		}
		return data, nil
	default:
		return nil, errors.Format("unsupported format %q", d.Format)
	}
}

// dataValue returns a copy of v, a value that cue decoded, that the encoder of
// format writes with the type it has in CUE:
//
//   - Bytes become a base64 string, as cue export writes them.  The yaml package
//     writes a list of numbers.
//   - A float has a fraction, such as 1.0, and no exponent.  Both packages write
//     1, and YAML 1.1 reads 1e-07 as a string.
//   - An integer over 64 bits is a number.  The yaml package writes a string.
//
// It fails for a float outside the range of a float64, which both encoders write
// as a string.  at is the path of v for that error.
func dataValue(v any, format, at string) (any, error) {
	switch v := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(v))
		for key, field := range v {
			value, err := dataValue(field, format, at+"."+key)
			if err != nil {
				return nil, err
			}
			m[key] = value
		}
		return m, nil
	case []any:
		list := make([]any, len(v))
		for i, item := range v {
			value, err := dataValue(item, format, fmt.Sprintf("%s[%d]", at, i))
			if err != nil {
				return nil, err
			}
			list[i] = value
		}
		return list, nil
	case []byte:
		return base64.StdEncoding.EncodeToString(v), nil
	case float64:
		text := strconv.FormatFloat(v, 'f', -1, 64)
		if !strings.Contains(text, ".") {
			text += ".0"
		}
		return number(text, format), nil
	case *big.Int:
		return number(v.String(), format), nil
	case *big.Float:
		return nil, errors.Format("%s: the number is outside the range of a 64 bit float", at)
	}
	return v, nil
}

// number returns the value that the encoder of format writes as text, a number.
func number(text, format string) any {
	if format == "json" {
		return json.Number(text)
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Value: text}
}
