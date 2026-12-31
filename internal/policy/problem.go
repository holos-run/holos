package policy

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	cueerrors "cuelang.org/go/cue/errors"
	"cuelang.org/go/cue/literal"
	"cuelang.org/go/cue/token"
	"github.com/holos-run/holos/internal/errors"
)

// Problem is one reason why a policy stops a render.
type Problem struct {
	// Component is the component that has the file.  Apply leaves it empty.
	Component string
	File      string
	// Object is the kind and the name of the object, or empty.
	Object string
	// Field is the path of the field in the object, or empty.
	Field string
	Text  string
	// Positions are the lines of the policy.
	Positions []string
}

func (p Problem) String() string {
	var parts []string
	for _, part := range []string{p.File, p.Object, p.Field, p.Text} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	s := "component " + p.Component + ": " + strings.Join(parts, ": ")
	if len(p.Positions) > 0 {
		s += ":\n    " + strings.Join(p.Positions, "\n    ")
	}
	return s
}

// Error returns an error with all problems, or nil when there are none.
func Error(problems []Problem) error {
	return problemsError("the policy stops the render, so no artifact was written:", problems)
}

// ResourcesError returns an error with all problems of [NewResources], or nil when
// there are none.
func ResourcesError(problems []Problem) error {
	return problemsError("a policy cannot select these, so nothing was printed:", problems)
}

func problemsError(title string, problems []Problem) error {
	if len(problems) == 0 {
		return nil
	}
	lines := make([]string, len(problems))
	for i, p := range problems {
		lines[i] = p.String()
	}
	return errors.New(title + "\n" + strings.Join(lines, "\n"))
}

// problems returns the errors of err, which CUE found in s unified with rule.
// For a Secret they have no message of CUE, which can hold a value of the
// Secret.
func (e *evaluator) problems(s subject, rule cue.Value, err error) []Problem {
	e.refused = true
	var problems []Problem
	for _, err := range cueerrors.Errors(err) {
		format, args := err.Msg()
		if strings.Contains(format, "errors in empty disjunction") {
			continue // the errors of each part follow
		}
		path := fieldPath(err.Path(), s)
		p := Problem{
			Field:     strings.Join(path, "."),
			Text:      fmt.Sprintf(format, args...),
			Positions: positions(e.root, append(err.InputPositions(), err.Position())...),
		}
		switch {
		case strings.HasPrefix(format, "field is required"):
			p.Text = "is missing, and the policy needs it"
		case strings.HasPrefix(format, "incomplete value") && len(args) == 1:
			if defaults := e.defaults(rule, path); len(defaults) > 1 {
				p.Text, p.Positions = "the policy has more than one default for it", defaults
				break
			}
			p.Text = "is missing"
			if !s.secret {
				p.Text = fmt.Sprintf("is missing, and the policy needs %v", args[0])
			}
		case s.secret && !e.isUserError(err):
			p.Text = "conflicts with the policy"
		}
		if len(p.Positions) == 0 {
			// CUE does not say which definition closes a struct.
			p.Positions = positions(e.root, rule.Pos())
		}
		if !slices.ContainsFunc(problems, func(q Problem) bool { return q.String() == p.String() }) {
			problems = append(problems, p)
		}
	}
	if len(problems) == 0 {
		problems = append(problems, Problem{Text: "conflicts with the policy"})
	}
	return problems
}

// fieldPath returns the part of path below the object or the entry of the file.
func fieldPath(path []string, s subject) []string {
	keys := make([]string, 2) // the last two are enough
	for i, key := range s.keys[len(s.keys)-2:] {
		keys[i] = cue.MakePath(cue.Str(key)).String()
	}
	for i := 2; i <= len(path); i++ {
		if slices.Equal(path[i-2:i], keys) {
			return path[i:]
		}
	}
	// A definition has the last key, such as in #Rules.a.data.
	if i := slices.Index(path, keys[1]); i >= 0 {
		return path[i+1:]
	}
	return path
}

// defaults returns the lines of the defaults that rule has for the field at
// path.
func (e *evaluator) defaults(rule cue.Value, path []string) []string {
	var sels []cue.Selector
	for _, s := range path {
		if i, err := strconv.Atoi(s); err == nil {
			sels = append(sels, cue.Index(i))
			continue
		}
		sels = append(sels, cue.ParsePath(s).Selectors()...)
	}
	var found []token.Pos
	var visit func(v cue.Value)
	visit = func(v cue.Value) {
		if op, args := v.Expr(); op == cue.AndOp {
			for _, arg := range args {
				visit(arg)
			}
			return
		}
		if _, ok := v.Default(); ok {
			found = append(found, v.Pos())
		}
	}
	visit(rule.LookupPath(cue.MakePath(sels...)))
	return positions(e.root, found...)
}

// isUserError reports whether err has the text of an error() in the policy, and
// not a message of CUE.  Both have the position of the call, and only the text
// has the format that CUE makes of the argument.
func (e *evaluator) isUserError(err cueerrors.Error) bool {
	pos := err.Position()
	call := e.errorCall(pos)
	if call == nil {
		return false
	}
	want := "%s"
	if text, ok := call.Args[0].(*ast.Interpolation); ok {
		want = interpolationFormat(text)
	}
	format, _ := err.Msg()
	return want != "" && format == want
}

// interpolationFormat returns the format that CUE makes of the text of an
// error() with \(expressions), each of them %v.
func interpolationFormat(text *ast.Interpolation) string {
	first, _ := text.Elts[0].(*ast.BasicLit)
	last, _ := text.Elts[len(text.Elts)-1].(*ast.BasicLit)
	if first == nil || last == nil {
		return ""
	}
	quotes, start, _, err := literal.ParseQuotes(first.Value, last.Value)
	if err != nil {
		return ""
	}
	var format strings.Builder
	for i, elt := range text.Elts {
		if i%2 == 1 {
			format.WriteString("%v")
			continue
		}
		part, ok := elt.(*ast.BasicLit)
		if !ok {
			return ""
		}
		s, err := quotes.Unquote(part.Value[start:])
		if err != nil {
			return ""
		}
		format.WriteString(s)
		start = 1 // the parenthesis
	}
	return format.String()
}

// errorCall returns the call of error() at pos, or nil.
func (e *evaluator) errorCall(pos token.Pos) *ast.CallExpr {
	var call *ast.CallExpr
	for _, f := range e.files {
		if !pos.IsValid() || f.Filename != pos.Filename() {
			continue
		}
		ast.Walk(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && len(c.Args) == 1 && c.Pos().Compare(pos) == 0 {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "error" {
					call = c
				}
			}
			return call == nil
		}, nil)
	}
	return call
}

// positions returns each position in the policy once, sorted, without those in
// the object.
func positions(root string, list ...token.Pos) []string {
	var valid []token.Pos
	for _, pos := range list {
		if pos.IsValid() && pos.Filename() != "" && pos.Filename() != objectFile {
			valid = append(valid, pos)
		}
	}
	slices.SortFunc(valid, token.Pos.Compare)
	var lines []string
	for _, pos := range valid {
		if s := location(pos, root); !slices.Contains(lines, s) {
			lines = append(lines, s)
		}
	}
	return lines
}

// location returns pos as file:line:column.  A file of the site is relative to
// root.  A file of a module that holos checked is in a directory that is gone
// by now, and is named by its module.
func location(pos token.Pos, root string) string {
	file := pos.Filename()
	if rel, err := filepath.Rel(root, file); err == nil && filepath.IsLocal(rel) {
		file = "./" + filepath.ToSlash(rel)
	} else if _, module, ok := strings.Cut(file, string(filepath.Separator)+"holos.modules"); ok {
		_, file, _ = strings.Cut(filepath.ToSlash(module), "/")
	}
	return fmt.Sprintf("%s:%d:%d", file, pos.Line(), pos.Column())
}

// position returns pos in parentheses after a space, or "" when it is not
// known.
func position(pos token.Pos, root string) string {
	if !pos.IsValid() || pos.Filename() == "" {
		return ""
	}
	return " (" + location(pos, root) + ")"
}
