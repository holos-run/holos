package v1beta1

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/token"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
)

// CheckTypeMeta compares the apiVersion and kind the v1beta1 component at
// leaf exports in hv, its holos field, with tm, the type meta its
// typemeta.yaml declares, before the TaskSet loader decodes hv.  holos picks
// the loader from typemeta.yaml alone, so without this check a value of one
// version decodes silently into the Go type of another.  Both fields must be
// exported and equal tm.  A mismatch fails, naming the component, its
// typemeta.yaml, the declared and exported value of each field that differs
// and the cue position of the exported field.  root is the platform root, leaf
// the component path relative to it.
//
// Only the v1beta1 loaders run CheckTypeMeta.  The v1alpha5 and v1alpha6
// loaders, of holos render component and of the engine's opaque nodes alike,
// run [RejectTaskSet]: a legacy component that renders today keeps rendering
// when its platform moves to v1beta1 (rendering-migration.md), whatever
// apiVersion it exports.
func CheckTypeMeta(hv cue.Value, tm holos.TypeMeta, root, leaf string) error {
	fields := exportedTypeMeta(hv, tm)
	for _, f := range fields {
		if f.mismatched() {
			return typeMetaError(hv, fields, root, leaf)
		}
	}
	return nil
}

// RejectTaskSet fails when hv, the holos field of the component at leaf,
// exports apiVersion v1beta1 and kind TaskSet while tm, its typemeta.yaml,
// declares another version.  It guards the v1alpha5 and v1alpha6 loaders
// against a v1beta1 TaskSet, which they would decode into a BuildPlan with no
// artifacts and render nothing.  It checks nothing else, so a component that
// does not export a v1beta1 TaskSet loads as it did before, including a plain
// struct exporting apiVersion v1beta1 with kind BuildPlan.
func RejectTaskSet(hv cue.Value, tm holos.TypeMeta, root, leaf string) error {
	if tm.APIVersion == "v1beta1" {
		return nil
	}
	fields := exportedTypeMeta(hv, tm)
	if fields[0].exported == "v1beta1" && fields[1].exported == "TaskSet" {
		return typeMetaError(hv, fields, root, leaf)
	}
	return nil
}

// typeMetaField is one of apiVersion and kind: the value typemeta.yaml
// declares and the value the component exports.
type typeMetaField struct {
	name     string
	declared string
	exported string
	pos      token.Pos
	missing  bool
}

// mismatched reports whether f differs from the declared value.  A field
// that is not a concrete string is left for the loader's validation.
func (f typeMetaField) mismatched() bool {
	return f.missing || (f.exported != "" && f.exported != f.declared)
}

// exportedTypeMeta reads the exported apiVersion and kind of hv.
func exportedTypeMeta(hv cue.Value, tm holos.TypeMeta) []typeMetaField {
	fields := []typeMetaField{
		{name: "apiVersion", declared: tm.APIVersion},
		{name: "kind", declared: tm.Kind},
	}
	for i := range fields {
		f := &fields[i]
		fv := hv.LookupPath(cue.MakePath(cue.Str(f.name)))
		if !fv.Exists() {
			f.missing = true
			continue
		}
		if s, err := fv.String(); err == nil {
			f.exported = s
			f.pos = fv.Pos()
		}
	}
	return fields
}

// typeMetaError names the component, its typemeta.yaml and each field of
// fields that does not match.
func typeMetaError(hv cue.Value, fields []typeMetaField, root, leaf string) error {
	tmFile := filepath.Join(leaf, holos.TypeMetaFile)
	declares := "declares"
	if _, err := os.Stat(filepath.Join(root, tmFile)); errors.Is(err, os.ErrNotExist) {
		declares = "is missing, so holos loads"
	}
	declared := make([]string, 0, len(fields))
	exported := make([]string, 0, len(fields))
	for _, f := range fields {
		if !f.mismatched() {
			continue
		}
		path := f.name
		if p := hv.Path().String(); p != "" {
			path = p + "." + f.name
		}
		declared = append(declared, fmt.Sprintf("%s %s", f.name, f.declared))
		if f.missing {
			exported = append(exported, fmt.Sprintf("no %s", path))
		} else {
			exported = append(exported, fmt.Sprintf("%s %s%s", path, f.exported, position(f.pos, root)))
		}
	}
	return errors.Format("component %s: %s %s %s, but the component exports %s",
		leaf, tmFile, declares, strings.Join(declared, " and "), strings.Join(exported, " and "))
}

// position returns " (file:line:column)" for pos with the file relative to
// root, or "" when pos is not known.
func position(pos token.Pos, root string) string {
	if !pos.IsValid() || pos.Filename() == "" {
		return ""
	}
	file := pos.Filename()
	if rel, err := filepath.Rel(root, file); err == nil && !strings.HasPrefix(rel, "..") {
		file = rel
	}
	return fmt.Sprintf(" (%s:%d:%d)", file, pos.Line(), pos.Column())
}

// checkFields fails on a regular field of v that the Go type t, decoded with
// encoding/json field names, has no field for.  Names match exactly: cue's
// Decode, like encoding/json, matches a name such as "Spec" to the field spec
// case-insensitively, so checkFields is stricter than Decode by design and
// hints at the field such a name folds to.  Decode drops an unknown field
// silently, so a value that is not unified with the closed #TaskSet
// schema could carry, say, a v1alpha6 spec.artifacts that holos never reads.
// Maps recurse into their values; map[string]any and other interface values
// accept any field.  A type mismatch is left for Decode to report.  The
// caller wraps the error, which carries no location of its own.
func checkFields(v cue.Value, t reflect.Type, root string) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		if v.IncompleteKind() != cue.StructKind {
			return nil
		}
		known := jsonFields(t)
		iter, err := v.Fields()
		if err != nil {
			return nil
		}
		for iter.Next() {
			name := iter.Selector().Unquoted()
			ft, ok := known[name]
			if !ok {
				return fmt.Errorf("%s: unknown field %q in %s%s%s", iter.Value().Path(), name, t.Name(), didYouMean(name, known), position(iter.Value().Pos(), root))
			}
			if err := checkFields(iter.Value(), ft, root); err != nil {
				return err
			}
		}
	case reflect.Map:
		if t.Elem().Kind() == reflect.Interface || v.IncompleteKind() != cue.StructKind {
			return nil
		}
		iter, err := v.Fields()
		if err != nil {
			return nil
		}
		for iter.Next() {
			if err := checkFields(iter.Value(), t.Elem(), root); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Interface || v.IncompleteKind() != cue.ListKind {
			return nil
		}
		iter, err := v.List()
		if err != nil {
			return nil
		}
		for iter.Next() {
			if err := checkFields(iter.Value(), t.Elem(), root); err != nil {
				return err
			}
		}
	}
	return nil
}

// didYouMean returns a hint naming the field of known that name matches
// case-insensitively, or "".
func didYouMean(name string, known map[string]reflect.Type) string {
	for k := range known {
		if strings.EqualFold(k, name) {
			return fmt.Sprintf(" (did you mean %q?)", k)
		}
	}
	return ""
}

// jsonFields maps the encoding/json name of each field of the struct type t
// to its type, as encoding/json names them: json:"-" skips a field, json:"-,"
// names it "-", an untagged field keeps its Go name, and the fields of an
// untagged embedded struct are inlined unless t has a field of the same name.
// It does not apply encoding/json's tie-break between promoted fields of equal
// depth; core.TaskSet embeds no structs.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type, t.NumField())
	var embedded []reflect.Type
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		ft := f.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if f.Anonymous && name == "" && ft.Kind() == reflect.Struct {
			embedded = append(embedded, ft)
			continue
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		fields[name] = f.Type
	}
	for _, et := range embedded {
		for name, ft := range jsonFields(et) {
			if _, ok := fields[name]; !ok {
				fields[name] = ft
			}
		}
	}
	return fields
}
