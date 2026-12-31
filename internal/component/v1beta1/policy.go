package v1beta1

import (
	"maps"
	"path"
	"reflect"
	"slices"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/build"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/policy"
)

// specAndPolicy returns the fields spec and spec.policy of the TaskSet v.  Each
// struct above the policy can be a disjunction with a default, which the decode
// of a TaskSet takes.
func specAndPolicy(v cue.Value) (spec, policy cue.Value) {
	v, _ = v.Default()
	spec, _ = v.LookupPath(cue.ParsePath("spec")).Default()
	return spec, spec.LookupPath(cue.ParsePath("policy"))
}

// Files returns the CUE files of the component with the root value v, and of
// the packages that it imports.
func Files(v cue.Value) []*ast.File { return cueFiles(v.BuildInstance()) }

// loadWithPolicy loads the TaskSet from v, which has the field spec.policy.  A
// rule such as replicas: >=3 is not concrete, so the check for concrete values
// and the decode take each other field by itself.
func (b *TaskSet) loadWithPolicy(v cue.Value) error {
	v, _ = v.Default()
	spec, rules := specAndPolicy(v)
	src := policy.Source{Policy: rules, Files: b.Files}
	p, err := policy.Load(src, b.Opts.Root(), b.policySource(src))
	if err != nil {
		return errors.Format("component %s: %w", b.Opts.Leaf(), err)
	}
	b.policy = p

	if err := validateBut(v, "spec"); err != nil {
		return err
	}
	if err := validateBut(spec, "policy"); err != nil {
		return err
	}
	if err := checkFields(v, reflect.TypeOf(b.TaskSet), b.Opts.Root()); err != nil {
		return errors.Format("component %s: %w", b.Opts.Leaf(), err)
	}
	if err := decodeFields(v, map[string]any{
		"apiVersion":   &b.APIVersion,
		"kind":         &b.Kind,
		"metadata":     &b.Metadata,
		"buildContext": &b.BuildContext,
	}); err != nil {
		return err
	}
	return decodeFields(spec, map[string]any{
		"tasks":    &b.Spec.Tasks,
		"disabled": &b.Spec.Disabled,
	})
}

// decodeFields decodes each field of v that exists.
func decodeFields(v cue.Value, fields map[string]any) error {
	for name, field := range fields {
		f := v.LookupPath(cue.ParsePath(name))
		if !f.Exists() {
			continue
		}
		if err := f.Decode(field); err != nil {
			if f.Err() != nil {
				return f.Err()
			}
			return errors.Wrap(err)
		}
	}
	return nil
}

// validateBut validates the struct v without its field name, as
// v.Validate(cue.Concrete(true)) does with it.
func validateBut(v cue.Value, name string) error {
	if err := v.Err(); err != nil {
		return err
	}
	iter, err := v.Fields(cue.Hidden(true), cue.Definitions(true))
	if err != nil {
		return err
	}
	for iter.Next() {
		sel := iter.Selector()
		if sel == cue.Str(name) {
			continue
		}
		// A definition or a hidden field does not have to be concrete.
		if err := iter.Value().Validate(cue.Concrete(sel.LabelType() == cue.StringLabel)); err != nil {
			return err
		}
	}
	return nil
}

// policySource returns the function that gives the policy of the component as
// the site has it.  Without Reload that is src, which it was loaded from.
func (b *TaskSet) policySource(src policy.Source) func() (policy.Source, error) {
	if b.Reload == nil {
		return func() (policy.Source, error) { return src, nil }
	}
	return func() (policy.Source, error) {
		root, err := b.Reload()
		if err != nil {
			return policy.Source{}, err
		}
		v, err := HolosValue(root, b.Opts.Leaf())
		if err != nil {
			return policy.Source{}, err
		}
		_, rules := specAndPolicy(v)
		return policy.Source{Policy: rules, Files: Files(root)}, nil
	}
}

// cueFiles returns the files of the instance and of all that it imports.
func cueFiles(inst *build.Instance) []*ast.File {
	var files []*ast.File
	seen := make(map[*build.Instance]bool)
	var visit func(*build.Instance)
	visit = func(inst *build.Instance) {
		if inst == nil || seen[inst] {
			return
		}
		seen[inst] = true
		files = append(files, inst.Files...)
		for _, imported := range inst.Imports {
			visit(imported)
		}
	}
	visit(inst)
	return files
}

// ApplyPolicy unifies the held artifacts with the policy of the component, or
// returns the reasons why the policy refuses them.  Call it after every task of
// the TaskSet succeeded, and before the artifacts are compared or written.
func (b *TaskSet) ApplyPolicy() ([]policy.Problem, error) {
	if b.policy == nil {
		return nil, nil
	}
	held := b.Held()
	changed, problems, err := b.policy.Apply(policyFiles(held))
	if err != nil {
		return nil, errors.Wrap(err)
	}
	for i := range problems {
		problems[i].Component = b.Metadata.Name
	}
	// The artifact store shares the bytes, so replace them.
	for _, a := range held {
		for rel := range a.Files {
			if data, ok := changed[path.Join(a.Path, rel)]; ok {
				a.Files[rel] = data
			}
		}
	}
	return problems, nil
}

// policyFiles returns each file of the held artifacts as the policy takes it.
func policyFiles(held []*HeldArtifact) []policy.File {
	var files []policy.File
	for _, a := range held {
		for _, rel := range slices.Sorted(maps.Keys(a.Files)) {
			files = append(files, policy.File{Task: a.Task, Path: path.Join(a.Path, rel), Type: a.Type, Format: a.Format, Data: a.Files[rel]})
		}
	}
	return files
}

// Resources returns what [TaskSet.ApplyPolicy] unifies with a policy, also when the
// component has none.  See [policy.NewResources] for the problems.
func (b *TaskSet) Resources() (r policy.Resources, problems, unread []policy.Problem) {
	return policy.NewResources(policyFiles(b.Held()))
}

// Policy returns the policy of the component, or nil when it has no rule.
func (b *TaskSet) Policy() *policy.Policy { return b.policy }

// RejectPolicy fails when hv, the holos field of the v1alpha5 or v1alpha6
// component at leaf, has the field spec.policy, which its loader ignores.
func RejectPolicy(hv cue.Value, tm holos.TypeMeta, root, leaf string) error {
	_, p := specAndPolicy(hv)
	if tm.APIVersion == "v1beta1" || !p.Exists() {
		return nil
	}
	return errors.Format("component %s: a %s %s has no policy, and the component sets spec.policy%s: only a v1beta1 TaskSet has one", leaf, tm.APIVersion, tm.Kind, position(p.Pos(), root))
}
