package identity

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const (
	chartYAML = "apiVersion: v2\nname: valkey\nversion: 1.4.0\n"
	configMap = `apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .Release.Name }}
data:
  maxmemory: {{ .Values.maxmemory | quote }}
`
	// From the worked example of doc/design/v1beta1/identity.md.
	chartDigest = "d97273caedbbd25eb5d831f9e9e2473ca612ba62498977ac643ee51e1920b5b2"
	jcsDocument = `{"inputs":[{"digest":"d97273caedbbd25eb5d831f9e9e2473ca612ba62498977ac643ee51e1920b5b2","name":"chart"}],"kind":"Helm","options":{"chart":{"name":"valkey","release":"valkey"},"namespace":"valkey","values":{"maxmemory":"256mb"}}}`
	wantID      = "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78"
)

func writeChart(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "Chart.yaml"), chartYAML)
	write(t, filepath.Join(dir, "templates", "configmap.yaml"), configMap)
	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
}

func options(t *testing.T, text string) any {
	t.Helper()
	var v any
	if err := Decode([]byte(text), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// TestWorkedExample reproduces the identity of identity.md's worked example
// from its inputs: the chart files and the helm options.
func TestWorkedExample(t *testing.T) {
	dir := writeChart(t)
	// The pulled archive and the lock directory sit next to the chart root,
	// not in it (I3).
	write(t, filepath.Join(filepath.Dir(dir), "valkey-1.4.0.tgz"), "archive")

	digest, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if digest != chartDigest {
		t.Fatalf("chart digest: want %s got %s", chartDigest, digest)
	}

	opts := options(t, `{"chart": {"name": "valkey", "release": "valkey"}, "namespace": "valkey", "values": {"maxmemory": "256mb"}}`)
	inputs := []Input{{Name: "chart", Digest: digest}}
	doc, err := Canonical("Helm", opts, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if string(doc) != jcsDocument {
		t.Fatalf("jcs document:\nwant %s\ngot  %s", jcsDocument, doc)
	}
	id, err := Of("Helm", opts, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if id != wantID {
		t.Fatalf("identity: want %s got %s", wantID, id)
	}

	// One different value gives a different identity.
	other, err := Of("Helm", options(t, `{"chart": {"name": "valkey", "release": "valkey"}, "namespace": "valkey", "values": {"maxmemory": "512mb"}}`), inputs)
	if err != nil {
		t.Fatal(err)
	}
	if other == id {
		t.Fatal("a different value must give a different identity")
	}
}

func TestTreeDigest(t *testing.T) {
	// The lines of the worked example, sorted by path.
	files := map[string]string{
		"templates/configmap.yaml": "73a435c708883fdbd4d4a393248de88010c6986fc20932f18c1e31a9ccfd8e33",
		"Chart.yaml":               "941ec21b668c6f3106354e0132972214d3fe50618b397b77322644d9cdd5df0d",
	}
	got, err := Tree(files)
	if err != nil {
		t.Fatal(err)
	}
	if got != chartDigest {
		t.Fatalf("want %s got %s", chartDigest, got)
	}
	want := Digest([]byte("941ec21b668c6f3106354e0132972214d3fe50618b397b77322644d9cdd5df0d  Chart.yaml\n73a435c708883fdbd4d4a393248de88010c6986fc20932f18c1e31a9ccfd8e33  templates/configmap.yaml\n"))
	if got != want {
		t.Fatalf("tree lines: want %s got %s", want, got)
	}

	if _, err := Tree(map[string]string{"a\nb": "00"}); !isAlone(err) {
		t.Fatalf("a newline in a file name must run alone, got %v", err)
	}
}

func TestDirSubchartChanges(t *testing.T) {
	a := writeChart(t)
	b := writeChart(t)
	write(t, filepath.Join(a, "charts", "sub-1.0.0.tgz"), "one")
	write(t, filepath.Join(b, "charts", "sub-1.0.0.tgz"), "two")
	da, err := Dir(a)
	if err != nil {
		t.Fatal(err)
	}
	db, err := Dir(b)
	if err != nil {
		t.Fatal(err)
	}
	if da == db {
		t.Fatal("charts that differ only in a subchart must differ")
	}
}

func TestDirSymlinkRunsAlone(t *testing.T) {
	dir := writeChart(t)
	if err := os.Symlink("Chart.yaml", filepath.Join(dir, "link.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := Dir(dir); !isAlone(err) {
		t.Fatalf("a symlink in a chart must run alone, got %v", err)
	}
}

func TestNumbers(t *testing.T) {
	for _, tc := range []struct {
		text  string
		alone bool
	}{
		{text: "1", alone: false},
		{text: "-7", alone: false},
		{text: "0.5", alone: false},
		{text: "1e+21", alone: false},
		{text: "9007199254740992", alone: false},
		{text: "9007199254740993", alone: true},
		{text: "1.0", alone: true},
		{text: "1E3", alone: true},
		{text: "-0", alone: true},
		{text: "100000000000000000000000", alone: true},
	} {
		t.Run(tc.text, func(t *testing.T) {
			opts := options(t, `{"values": {"list": [`+tc.text+`]}}`)
			_, err := Of("Helm", opts, nil)
			if tc.alone {
				if !isAlone(err) {
					t.Fatalf("want an alone error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}

	// Two numbers that one double holds must not give one identity.
	if _, err := Of("Helm", options(t, `{"n": 9007199254740993}`), nil); !isAlone(err) {
		t.Fatal("9007199254740993 must run alone")
	}

	// A float64 means the options were not decoded with UseNumber.
	if _, err := Of("Helm", map[string]any{"n": 1.0}, nil); err == nil || isAlone(err) {
		t.Fatalf("want a decode error, got %v", err)
	}
}

func TestInputsKeepOrderAndNames(t *testing.T) {
	a, err := Of("Kustomize", nil, []Input{{Name: "a.yaml", Digest: "01"}, {Name: "b.yaml", Digest: "02"}})
	if err != nil {
		t.Fatal(err)
	}
	swapped, err := Of("Kustomize", nil, []Input{{Name: "b.yaml", Digest: "01"}, {Name: "a.yaml", Digest: "02"}})
	if err != nil {
		t.Fatal(err)
	}
	if a == swapped {
		t.Fatal("the same bytes under swapped names must differ")
	}
	reordered, err := Of("Join", nil, []Input{{Name: "b.yaml", Digest: "02"}, {Name: "a.yaml", Digest: "01"}})
	if err != nil {
		t.Fatal(err)
	}
	inOrder, err := Of("Join", nil, []Input{{Name: "a.yaml", Digest: "01"}, {Name: "b.yaml", Digest: "02"}})
	if err != nil {
		t.Fatal(err)
	}
	if reordered == inOrder {
		t.Fatal("inputs keep their declared order")
	}
}

func isAlone(err error) bool {
	var alone *AloneError
	return errors.As(err, &alone)
}
