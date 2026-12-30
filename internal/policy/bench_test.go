package policy

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// BenchmarkRules measures 1000 rules for 200 objects, loaded and applied.
// Unifying each object with the whole policy took more than 10 seconds.
func BenchmarkRules(b *testing.B) {
	const rules, objects = 1000, 200
	for name, kinds := range map[string]int{"OneKind": 1, "TwentyKinds": 20} {
		b.Run(name, func(b *testing.B) {
			var src, file strings.Builder
			for i := range rules {
				fmt.Fprintf(&src, "policy: object: [\"apps/v1/Kind%d\"]: [\"ns/app-%d\"]: spec: replicas: >=1 | error(\"too few\")\n", i%kinds, i)
			}
			for i := range objects {
				fmt.Fprintf(&file, "---\napiVersion: apps/v1\nkind: Kind%d\nmetadata: {name: app-%d, namespace: ns}\nspec: {replicas: 3}\n", i%kinds, i)
			}
			source, root := loadSource(b, src.String())
			files := []File{{Path: "file.yaml", Data: []byte(file.String())}}
			for b.Loop() {
				p, err := Load(source, root, func() (Source, error) { return source, nil })
				require.NoError(b, err)
				_, problems, err := p.Apply(files)
				require.NoError(b, err)
				require.Empty(b, problems)
			}
		})
	}
}
