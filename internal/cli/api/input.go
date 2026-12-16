package api

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"github.com/holos-run/holos/internal/errors"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	yamlv3 "gopkg.in/yaml.v3"
	"sigs.k8s.io/yaml"
)

// document is one resource read from a file.
type document struct {
	typ     *resourceType
	project string
	id      string
	msg     proto.Message
}

// readDocuments reads the resources of a YAML, JSON or CUE file in the form
// get -o yaml or get -o json prints them.  A path of - reads stdin as YAML or
// JSON.  The type of each resource comes from its name.
func readDocuments(path string, stdin io.Reader) ([]*document, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, errors.Wrap(err)
	}
	var raws []json.RawMessage
	if filepath.Ext(path) == ".cue" {
		raws, err = cueDocuments(path, data)
	} else {
		raws, err = yamlDocuments(data)
	}
	if err != nil {
		return nil, err
	}
	docs := make([]*document, 0, len(raws))
	for _, raw := range raws {
		doc, err := decodeDocument(raw)
		if err != nil {
			return nil, errors.Format("%s: %w", path, err)
		}
		docs = append(docs, doc)
	}
	if len(docs) == 0 {
		return nil, errors.Format("%s: no resources", path)
	}
	return docs, nil
}

// yamlDocuments decodes a YAML stream, or a JSON object or array, into JSON
// objects.
func yamlDocuments(data []byte) ([]json.RawMessage, error) {
	var out []json.RawMessage
	dec := yamlv3.NewDecoder(bytes.NewReader(data))
	for {
		var node yamlv3.Node
		err := dec.Decode(&node)
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, errors.Wrap(err)
		}
		doc, err := yamlv3.Marshal(&node)
		if err != nil {
			return nil, errors.Wrap(err)
		}
		j, err := yaml.YAMLToJSON(doc)
		if err != nil {
			return nil, errors.Wrap(err)
		}
		raws, err := splitJSON(j)
		if err != nil {
			return nil, err
		}
		out = append(out, raws...)
	}
}

// cueDocuments evaluates a CUE file to a concrete object or list.
func cueDocuments(path string, data []byte) ([]json.RawMessage, error) {
	v := cuecontext.New().CompileBytes(data, cue.Filename(path))
	if err := v.Validate(cue.Concrete(true)); err != nil {
		return nil, errors.Wrap(err)
	}
	j, err := v.MarshalJSON()
	if err != nil {
		return nil, errors.Wrap(err)
	}
	return splitJSON(j)
}

func splitJSON(j []byte) ([]json.RawMessage, error) {
	j = bytes.TrimSpace(j)
	if bytes.HasPrefix(j, []byte("[")) {
		var raws []json.RawMessage
		return raws, errors.Wrap(json.Unmarshal(j, &raws))
	}
	if bytes.Equal(j, []byte("null")) {
		return nil, nil
	}
	return []json.RawMessage{j}, nil
}

func decodeDocument(raw json.RawMessage) (*document, error) {
	var head struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, errors.Wrap(err)
	}
	if head.Name == "" {
		return nil, errors.New("resource has no name")
	}
	t, project, id, err := typeOfName(head.Name)
	if err != nil {
		return nil, err
	}
	m := t.newMessage()
	if err := protojson.Unmarshal(raw, m); err != nil {
		return nil, errors.Format("%s: %w", head.Name, err)
	}
	return &document{typ: t, project: project, id: id, msg: m}, nil
}

// behaviors returns the field behaviors of fd.
func behaviors(fd protoreflect.FieldDescriptor) []annotations.FieldBehavior {
	b, _ := proto.GetExtension(fd.Options(), annotations.E_FieldBehavior).([]annotations.FieldBehavior)
	return b
}

func hasBehavior(fd protoreflect.FieldDescriptor, b annotations.FieldBehavior) bool {
	return slices.Contains(behaviors(fd), b)
}

// isOutputOnly is true for fields the server sets, which a client never sends.
func isOutputOnly(fd protoreflect.FieldDescriptor) bool {
	return hasBehavior(fd, annotations.FieldBehavior_OUTPUT_ONLY)
}

// clearOutputOnly clears the fields of m that the server sets.
func clearOutputOnly(m proto.Message) {
	r := m.ProtoReflect()
	r.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if isOutputOnly(fd) {
			r.Clear(fd)
		}
		return true
	})
}

// changedFields returns the fields set in want whose value differs from live,
// leaving out the name, the etag and the fields the server sets.  immutable
// lists the changed fields that cannot be updated.
func changedFields(want, live proto.Message) (paths, immutable []string) {
	wr, lr := want.ProtoReflect(), live.ProtoReflect()
	wr.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.Name() == "name" || fd.Name() == "etag":
		case isOutputOnly(fd) || hasBehavior(fd, annotations.FieldBehavior_IDENTIFIER):
		case lr.Has(fd) && lr.Get(fd).Equal(v):
		case hasBehavior(fd, annotations.FieldBehavior_IMMUTABLE):
			immutable = append(immutable, string(fd.Name()))
		default:
			paths = append(paths, string(fd.Name()))
		}
		return true
	})
	slices.Sort(paths)
	slices.Sort(immutable)
	return paths, immutable
}
