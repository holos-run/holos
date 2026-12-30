package policy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/holos-run/holos/internal/errors"
	goyaml "go.yaml.in/yaml/v3"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

// File is a final file of a component.
type File struct {
	// Task is the name of the Artifact task that has the file.
	Task string
	// Path is relative to the write-to directory, with slashes.
	Path string
	// Type is the first key of the rules for the file, "" for a file of
	// Kubernetes objects.
	Type string
	// Format is "json" or "yaml", or "" to take it from the path.
	Format string
	Data   []byte
}

// The formats that holos reads and writes.
const (
	formatJSON = "json"
	formatYAML = "yaml"
)

// document is one document of a file.
type document struct {
	data map[string]any
	// list is set when the objects are the items of data.
	list    bool
	objects []object
}

// object is a Kubernetes object of a document.
type object struct {
	kind, name string // the two keys of resources.md V1
	// where names the place of the object in its file.
	where string
	data  map[string]any
}

func (o object) String() string { return o.kind + " " + o.name }

// secretKind is the kind of an object that no error may show a value of.
const secretKind = "v1/Secret"

// subject returns the object as the policy selects it.
func (o object) subject() subject {
	return subject{keys: []string{objectType, o.kind, o.name}, secret: o.kind == secretKind}
}

// isObject reports whether the file holds Kubernetes objects.
func (f File) isObject() bool { return f.Type == "" || f.Type == objectType }

// format returns how holos reads and writes the file.  It returns "" for a data
// file that it does not read.  A file of Kubernetes objects is YAML unless it
// says that it is JSON.
func (f File) format() string {
	if f.Format != "" {
		return f.Format
	}
	switch ext := path.Ext(f.Path); {
	case ext == ".json":
		return formatJSON
	case ext == ".yaml" || ext == ".yml" || f.isObject():
		return formatYAML
	}
	return ""
}

// parse returns the documents of the file with their Kubernetes objects.  Its
// errors never have a value of the file, which may be a Secret.
func (f File) parse() ([]document, error) {
	values, err := f.values()
	if err != nil {
		return nil, err
	}
	var docs []document
	seen := make(map[string]string)
	for i, v := range values {
		if v == nil {
			continue // an empty document
		}
		doc, err := newDocument(v, fmt.Sprintf("document %d", i+1))
		if err != nil {
			if errors.Is(err, errNotObject) {
				return nil, fmt.Errorf("%w: set artifact: type: on the task %s when the file is something else, or ask the author of the package", err, f.Task)
			}
			return nil, err
		}
		for _, o := range doc.objects {
			if first, ok := seen[o.String()]; ok {
				return nil, fmt.Errorf("%s: %s duplicates %s", o, o.where, first)
			}
			seen[o.String()] = o.where
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

// values returns the content of each document, nil for an empty one.
func (f File) values() ([]any, error) {
	if f.format() == formatJSON {
		return decodeJSON(f.Data)
	}
	var values []any
	r := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(f.Data)))
	for {
		chunk, err := r.Read()
		if err == io.EOF {
			return values, nil
		}
		if err != nil {
			return nil, errors.New("not valid YAML: a separator of documents has text after it")
		}
		if err := oneDocument(chunk); err != nil {
			return nil, fmt.Errorf("document %d: %w", len(values)+1, err)
		}
		data, err := yaml.YAMLToJSON(chunk)
		if err != nil {
			return nil, fmt.Errorf("document %d: not valid YAML%s", len(values)+1, yamlLine(err))
		}
		v, err := decodeJSON(data)
		if err != nil || len(v) != 1 {
			return nil, fmt.Errorf("document %d: not a YAML document that JSON can hold", len(values)+1)
		}
		values = append(values, v[0])
	}
}

// oneDocument fails when chunk holds a second document, which YAMLToJSON would
// leave out without a word.
func oneDocument(chunk []byte) error {
	d := goyaml.NewDecoder(bytes.NewReader(chunk))
	for n := 0; ; n++ {
		var node goyaml.Node
		if err := d.Decode(&node); err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("not valid YAML%s", yamlLine(err))
		}
		if n > 0 {
			return errors.New("a second document starts without a separator of its own line")
		}
	}
}

var yamlLineRE = regexp.MustCompile(`line \d+`)

// yamlLine returns the line that err names.  The rest of the message may hold
// a value of the file.
func yamlLine(err error) string {
	if line := yamlLineRE.FindString(err.Error()); line != "" {
		return " at its " + line
	}
	return ""
}

// decodeJSON returns the values of a JSON stream.  Numbers keep their text.
func decodeJSON(data []byte) ([]any, error) {
	var values []any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	for {
		var v any
		if err := d.Decode(&v); err == io.EOF {
			return values, nil
		} else if err != nil {
			end := len(data) // of a file that ends too early
			var syntax *json.SyntaxError
			if errors.As(err, &syntax) {
				end = min(int(syntax.Offset), end)
			}
			return nil, fmt.Errorf("not valid JSON at line %d", 1+bytes.Count(data[:end], []byte("\n")))
		}
		values = append(values, v)
	}
}

var errNotObject = errors.New("not a Kubernetes object")

// newDocument returns the document v, which is a Kubernetes object or a list of
// them.  A list is split, so that it hides no object from a rule.
func newDocument(v any, where string) (document, error) {
	data, ok := v.(map[string]any)
	if !ok {
		return document{}, fmt.Errorf("%s is %w", where, errNotObject)
	}
	items, hasItems := data["items"]
	if !hasItems {
		o, err := newObject(data, where)
		return document{data: data, objects: []object{o}}, err
	}
	apiVersion, kind, err := typeMeta(data, where)
	if err != nil {
		return document{}, err
	}
	if !strings.HasSuffix(kind, "List") {
		return document{}, fmt.Errorf("%s: %s/%s has items, and its kind does not end in List", where, apiVersion, kind)
	}
	if metadata, _ := data["metadata"].(map[string]any); metadata["name"] != nil {
		return document{}, fmt.Errorf("%s: %s/%s has items and a metadata.name, so it could be a list or an object", where, apiVersion, kind)
	}
	list, ok := items.([]any)
	if !ok && items != nil {
		return document{}, fmt.Errorf("%s: the items of %s/%s are not a list", where, apiVersion, kind)
	}
	doc := document{data: data, list: true}
	for i, item := range list {
		where := fmt.Sprintf("%s item %d", where, i+1)
		data, ok := item.(map[string]any)
		if !ok {
			return document{}, fmt.Errorf("%s is %w", where, errNotObject)
		}
		if _, ok := data["items"]; ok {
			return document{}, fmt.Errorf("%s is a list in a list", where)
		}
		if _, _, err := typeMeta(data, where); err != nil && data["apiVersion"] == nil && data["kind"] == nil && kind != "List" {
			// kubectl gives such an item of a v1/SecretList the kind of the
			// list.
			data["apiVersion"], data["kind"] = apiVersion, strings.TrimSuffix(kind, "List")
		}
		o, err := newObject(data, where)
		if err != nil {
			return document{}, err
		}
		doc.objects = append(doc.objects, o)
	}
	return doc, nil
}

// typeMeta returns the apiVersion and the kind of data.
func typeMeta(data map[string]any, where string) (apiVersion, kind string, err error) {
	apiVersion, _ = data["apiVersion"].(string)
	kind, _ = data["kind"].(string)
	if apiVersion == "" || kind == "" {
		return "", "", fmt.Errorf("%s is %w", where, errNotObject)
	}
	if strings.Count(apiVersion, "/") > 1 || strings.Contains(kind, "/") {
		return "", "", fmt.Errorf("%s: apiVersion %q and kind %q have a slash too many, so a policy could take the object for another one", where, apiVersion, kind)
	}
	return apiVersion, kind, nil
}

// newObject returns the object that data holds.
func newObject(data map[string]any, where string) (object, error) {
	apiVersion, kind, err := typeMeta(data, where)
	if err != nil {
		return object{}, err
	}
	o := object{kind: apiVersion + "/" + kind, where: where, data: data}
	metadata, _ := data["metadata"].(map[string]any)
	o.name, _ = metadata["name"].(string)
	if o.name == "" {
		return object{}, fmt.Errorf("%s: %s has no metadata.name, so no policy can select it", where, o.kind)
	}
	namespace, ok := metadata["namespace"].(string)
	if !ok && metadata["namespace"] != nil {
		return object{}, fmt.Errorf("%s: %s %s: metadata.namespace is not a string", where, o.kind, o.name)
	}
	if strings.Contains(o.name, "/") || strings.Contains(namespace, "/") {
		return object{}, fmt.Errorf("%s: %s: namespace %q and name %q have a slash, so a policy could take the object for another one", where, o.kind, namespace, o.name)
	}
	if namespace != "" {
		o.name = namespace + "/" + o.name
	}
	return o, nil
}

// marshal returns the values as the documents of a file of the same format.
// marshalNode does it for a YAML data file.  It writes YAML
// with the library of kubectl, which then reads the same values.
func (f File) marshal(docs []any) ([]byte, error) {
	var buf bytes.Buffer
	for i, doc := range docs {
		if f.format() == formatJSON {
			e := json.NewEncoder(&buf)
			e.SetEscapeHTML(false)
			e.SetIndent("", "  ")
			if err := e.Encode(doc); err != nil {
				return nil, err
			}
			continue
		}
		data, err := yaml.Marshal(doc)
		if err != nil {
			return nil, errNotYAML
		}
		if i > 0 {
			buf.WriteString("---\n")
		}
		buf.Write(data)
	}
	f.Data = buf.Bytes()
	values, err := f.values()
	if err != nil || len(values) != len(docs) {
		return nil, errNotYAML
	}
	for i, v := range values {
		if !same(v, docs[i]) {
			return nil, errNotYAML
		}
	}
	return f.Data, nil
}

// errNotYAML says that the library cannot write a value so that it reads the
// same, such as a string with the control character DEL.
var errNotYAML = errors.New("a string has a character that holos cannot write to YAML, and the policy changes the file")

// same reports whether the values of two decoders are equal.  A number is the
// same when its float is, since YAML has several texts for one.
func same(a, b any) bool {
	switch a := a.(type) {
	case map[string]any:
		b, ok := b.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for k, v := range a {
			if w, ok := b[k]; !ok || !same(v, w) {
				return false
			}
		}
		return true
	case []any:
		b, ok := b.([]any)
		return ok && slices.EqualFunc(a, b, same)
	case json.Number:
		b, ok := b.(json.Number)
		if !ok {
			return false
		}
		x, errX := a.Float64()
		y, errY := b.Float64()
		return a == b || errX == nil && errY == nil && x == y
	default:
		return a == b
	}
}
