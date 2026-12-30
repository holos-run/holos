package v1beta1

import (
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCheckComponent holds the checks of a component of the platform
// (resources.md V3).
func TestCheckComponent(t *testing.T) {
	const every = `
c: {
	name: "app"
	path: "components/app"
	labels: a:      "1"
	annotations: b: "2"
	parameters: c:  "3"
	_hidden: 1
	#Def: 1
	optional?: 1
`
	for _, tt := range []struct{ name, src, line, err string }{
		{name: "no policyMode", src: every + "}"},
		{name: "required", src: every + `	policyMode: "Required"
}`, line: " (platform.cue:11:2)"},
		{name: "optional", src: `c: policyMode: "Optional"`, line: " (platform.cue:1:4)"},
		{name: "schema and default", src: `c: policyMode: string
c: policyMode: *"Required" | "Optional"`, line: " (platform.cue:2:4)"},
		{name: "default and value", src: `c: policyMode: *"Required" | "Optional"
c: policyMode: "Optional"`, line: " (platform.cue:2:4)"},
		{name: "lower case", src: `c: policyMode: "required"`, err: `c.policyMode: unknown value "required" (platform.cue:1:4): want "Required" or "Optional"`},
		{name: "empty", src: `c: policyMode: ""`, err: `unknown value ""`},
		{name: "misspelled", src: `c: policyMod: "Required"`, err: `c.policyMod: unknown field "policyMod" in Component (platform.cue:1:4)`},
		{name: "case", src: `c: PolicyMode: "Required"`, err: `(did you mean "policyMode"?)`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := cuecontext.New().CompileString(tt.src, cue.Filename("/site/platform.cue"))
			require.NoError(t, v.Err())
			line, err := CheckComponent(v.LookupPath(cue.ParsePath("c")), "/site")
			if tt.err != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.line, line)
		})
	}
}
