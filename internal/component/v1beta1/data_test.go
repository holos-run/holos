package v1beta1

import (
	"testing"

	"cuelang.org/go/cue/cuecontext"
	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMarshalData(t *testing.T) {
	for _, tc := range []struct {
		name string
		cue  string
		json string
		yaml string
	}{
		{
			name: "SortedFields",
			cue:  `{b: 1, a: {d: true, c: null}}`,
			json: "{\n  \"a\": {\n    \"c\": null,\n    \"d\": true\n  },\n  \"b\": 1\n}\n",
			yaml: "a:\n    c: null\n    d: true\nb: 1\n",
		},
		{
			name: "List",
			cue:  `["a", {b: []}, {}]`,
			json: "[\n  \"a\",\n  {\n    \"b\": []\n  },\n  {}\n]\n",
			yaml: "- a\n- b: []\n- {}\n",
		},
		{
			name: "Scalar",
			cue:  `"a"`,
			json: "\"a\"\n",
			yaml: "a\n",
		},
		{
			name: "Default",
			cue:  `*3 | int`,
			json: "3\n",
			yaml: "3\n",
		},
		{
			name: "NoHTMLEscape",
			cue:  `"<a> & b"`,
			json: "\"<a> & b\"\n",
			yaml: "<a> & b\n",
		},
		{
			name: "StringThatLooksLikeAnotherType",
			cue:  `["on", "1.20", "null", "\n a"]`,
			json: "[\n  \"on\",\n  \"1.20\",\n  \"null\",\n  \"\\n a\"\n]\n",
			yaml: "- \"on\"\n- \"1.20\"\n- \"null\"\n- \"\\n a\"\n",
		},
		{
			name: "Integer",
			cue:  `[9007199254740993, -18446744073709551616]`,
			json: "[\n  9007199254740993,\n  -18446744073709551616\n]\n",
			yaml: "- 9007199254740993\n- -18446744073709551616\n",
		},
		{
			name: "Float",
			cue:  `[0.1, 1.0, 1e6, 1e-7]`,
			json: "[\n  0.1,\n  1.0,\n  1000000.0,\n  0.0000001\n]\n",
			yaml: "- 0.1\n- 1.0\n- 1000000.0\n- 0.0000001\n",
		},
		{
			name: "Bytes",
			cue:  `{a: 'xy'}`,
			json: "{\n  \"a\": \"eHk=\"\n}\n",
			yaml: "a: eHk=\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := cuecontext.New().CompileString(tc.cue)
			require.NoError(t, v.Err())
			for format, want := range map[string]string{"json": tc.json, "yaml": tc.yaml} {
				d := core.Data{Format: format}
				require.NoError(t, v.Decode(&d.Value))
				got, err := marshalData(d)
				require.NoError(t, err)
				assert.Equal(t, want, string(got), format)
			}
		})
	}

	t.Run("FieldNameNotYAML", func(t *testing.T) {
		d := core.Data{Format: "yaml", Value: map[string]any{"a": map[string]any{"\tb\nc": "d"}}}
		_, err := marshalData(d)
		assert.ErrorContains(t, err, "the value has a field name that holos cannot write to YAML")
	})

	t.Run("FloatOutOfRange", func(t *testing.T) {
		for _, format := range []string{"json", "yaml"} {
			d := core.Data{Format: format}
			require.NoError(t, cuecontext.New().CompileString(`{a: [1, 1e400]}`).Decode(&d.Value))
			_, err := marshalData(d)
			assert.ErrorContains(t, err, "value.a[1]: the number is outside the range of a 64 bit float")
		}
	})
}
