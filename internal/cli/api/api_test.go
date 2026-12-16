package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"connectrpc.com/connect"
	apiv1 "github.com/holos-run/api/gen/holos/api/v1"
	"github.com/holos-run/api/gen/holos/api/v1/apiv1connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
)

// fakeStacks is an in-memory StackService.  Each Get of a stack takes the next
// state from states, if any are left.
type fakeStacks struct {
	apiv1connect.UnimplementedStackServiceHandler
	mu      sync.Mutex
	stacks  map[string]*apiv1.Stack
	states  map[string][]apiv1.Stack_State
	created []*apiv1.CreateStackRequest
	updated []*apiv1.UpdateStackRequest
	auth    []string
}

func (f *fakeStacks) GetStack(_ context.Context, req *connect.Request[apiv1.GetStackRequest]) (*connect.Response[apiv1.Stack], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = append(f.auth, req.Header().Get("Authorization"))
	name := req.Msg.GetName()
	if strings.HasSuffix(name, "/forbidden") {
		ce := connect.NewError(connect.CodePermissionDenied, errFake("stack access denied"))
		detail, err := connect.NewErrorDetail(&errdetails.ErrorInfo{
			Reason:   "SUBJECT_ACCESS_DENIED",
			Domain:   "api.holos.run",
			Metadata: map[string]string{"role": "editor", "verb": "get"},
		})
		if err != nil {
			return nil, err
		}
		ce.AddDetail(detail)
		return nil, ce
	}
	s, ok := f.stacks[name]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errFake(name+" not found"))
	}
	if states := f.states[name]; len(states) > 0 {
		s.State, f.states[name] = states[0], states[1:]
	}
	return connect.NewResponse(proto.Clone(s).(*apiv1.Stack)), nil
}

func (f *fakeStacks) ListStacks(_ context.Context, req *connect.Request[apiv1.ListStacksRequest]) (*connect.Response[apiv1.ListStacksResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	resp := &apiv1.ListStacksResponse{}
	for _, name := range []string{"projects/demo/stacks/a", "projects/demo/stacks/b"} {
		if s, ok := f.stacks[name]; ok && strings.HasPrefix(name, req.Msg.GetParent()+"/") {
			resp.Stacks = append(resp.Stacks, s)
		}
	}
	return connect.NewResponse(resp), nil
}

func (f *fakeStacks) CreateStack(_ context.Context, req *connect.Request[apiv1.CreateStackRequest]) (*connect.Response[longrunningpb.Operation], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, req.Msg)
	name := req.Msg.GetParent() + "/stacks/" + req.Msg.GetStackId()
	s := proto.Clone(req.Msg.GetStack()).(*apiv1.Stack)
	s.Name = name
	s.State = apiv1.Stack_STATE_CREATING
	s.Uri = "https://" + req.Msg.GetStackId() + ".example.com"
	f.stacks[name] = s
	return connect.NewResponse(&longrunningpb.Operation{Name: "operations/" + req.Msg.GetStackId()}), nil
}

func (f *fakeStacks) UpdateStack(_ context.Context, req *connect.Request[apiv1.UpdateStackRequest]) (*connect.Response[longrunningpb.Operation], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updated = append(f.updated, req.Msg)
	return connect.NewResponse(&longrunningpb.Operation{Name: "operations/update"}), nil
}

type errFake string

func (e errFake) Error() string { return string(e) }

// harness is a fake API server and a config dir logged in to it.
type harness struct {
	t      *testing.T
	stacks *fakeStacks
	server *httptest.Server
	dir    string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		t:      t,
		stacks: &fakeStacks{stacks: map[string]*apiv1.Stack{}, states: map[string][]apiv1.Stack_State{}},
		dir:    t.TempDir(),
	}
	mux := http.NewServeMux()
	mux.Handle(apiv1connect.NewStackServiceHandler(h.stacks))
	h.server = httptest.NewServer(mux)
	t.Cleanup(h.server.Close)

	cfg := &Config{
		CurrentContext: "test",
		Contexts:       []*Context{{Name: "test", Server: h.server.URL, Project: "demo"}},
	}
	require.NoError(t, saveConfig(h.dir, cfg))
	require.NoError(t, newTokenStore(h.dir).Put(context.Background(), h.server.URL, &ServerToken{
		ClientID: DefaultClientID,
		TokenURL: h.server.URL + "/token",
		Token:    &oauth2.Token{AccessToken: "access", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)},
	}))
	return h
}

// run runs holos api with args and returns stdout.
func (h *harness) run(args ...string) (string, error) {
	h.t.Helper()
	var out bytes.Buffer
	cmd := New(&Options{
		ConfigDir:    h.dir,
		Stdin:        strings.NewReader(""),
		Stdout:       &out,
		Stderr:       &out,
		PollInterval: time.Millisecond,
	})
	cmd.SetArgs(args)
	cmd.SetContext(context.Background())
	err := cmd.Execute()
	return out.String(), err
}

func (h *harness) put(s *apiv1.Stack) {
	h.stacks.mu.Lock()
	defer h.stacks.mu.Unlock()
	h.stacks.stacks[s.GetName()] = s
}

func TestGet(t *testing.T) {
	h := newHarness(t)
	h.put(&apiv1.Stack{Name: "projects/demo/stacks/a", Kind: "projects/demo/kinds/onyx-app", State: apiv1.Stack_STATE_READY, Uri: "https://a.example.com"})
	h.put(&apiv1.Stack{Name: "projects/demo/stacks/b", Kind: "projects/demo/kinds/onyx-app", State: apiv1.Stack_STATE_CREATING})

	t.Run("table", func(t *testing.T) {
		out, err := h.run("get", "stacks")
		require.NoError(t, err)
		lines := strings.Split(strings.TrimSpace(out), "\n")
		require.Len(t, lines, 3)
		assert.Regexp(t, `^NAME\s+KIND\s+STATE\s+URI\s+AGE$`, lines[0])
		assert.Regexp(t, `^a\s+onyx-app\s+READY\s+https://a.example.com`, lines[1])
		assert.Regexp(t, `^b\s+onyx-app\s+CREATING`, lines[2])
	})

	t.Run("yaml", func(t *testing.T) {
		out, err := h.run("get", "stack", "a", "-o", "yaml")
		require.NoError(t, err)
		assert.Contains(t, out, "name: projects/demo/stacks/a\n")
		assert.Contains(t, out, "state: STATE_READY\n")
		assert.Equal(t, "Bearer access", h.stacks.auth[len(h.stacks.auth)-1])
	})

	t.Run("name", func(t *testing.T) {
		out, err := h.run("get", "stacks", "-o", "name")
		require.NoError(t, err)
		assert.Equal(t, "stack/a\nstack/b\n", out)
	})

	t.Run("unknown type", func(t *testing.T) {
		_, err := h.run("get", "previews")
		require.ErrorContains(t, err, `unknown resource type "previews"`)
	})

	t.Run("error info", func(t *testing.T) {
		_, err := h.run("get", "stack", "forbidden")
		require.Error(t, err)
		assert.Equal(t, "permission_denied: stack access denied (reason SUBJECT_ACCESS_DENIED, domain api.holos.run, role=editor, verb=get)", err.Error())
	})
}

func TestCreateStack(t *testing.T) {
	h := newHarness(t)
	h.stacks.states["projects/demo/stacks/my-branch"] = []apiv1.Stack_State{
		apiv1.Stack_STATE_CREATING, apiv1.Stack_STATE_READY,
	}
	out, err := h.run("create", "stack", "my-branch",
		"--kind", "onyx-app",
		"--layer", "onyx-data", "--layer", "onyx-workers",
		"--image", "registry.example.com/onyx:abc",
		"--images", "web=registry.example.com/web:abc",
		"--label", "branch=my-branch",
		"--param", "mode=preview",
		"--wait")
	require.NoError(t, err)
	assert.Equal(t, "stack/my-branch created\nstack/my-branch ready: https://my-branch.example.com\n", out)

	require.Len(t, h.stacks.created, 1)
	req := h.stacks.created[0]
	assert.Equal(t, "projects/demo", req.GetParent())
	assert.Equal(t, "my-branch", req.GetStackId())
	want := &apiv1.Stack{
		Kind:       "projects/demo/kinds/onyx-app",
		Layers:     []string{"projects/demo/layers/onyx-data", "projects/demo/layers/onyx-workers"},
		Image:      "registry.example.com/onyx:abc",
		Images:     map[string]string{"web": "registry.example.com/web:abc"},
		Labels:     map[string]string{"branch": "my-branch"},
		Parameters: map[string]string{"mode": "preview"},
	}
	assert.True(t, proto.Equal(want, req.GetStack()), "got %v", req.GetStack())
}

func TestCreateNeedsKind(t *testing.T) {
	h := newHarness(t)
	_, err := h.run("create", "stack", "x")
	require.ErrorContains(t, err, "--kind")
}

func TestApply(t *testing.T) {
	h := newHarness(t)
	h.put(&apiv1.Stack{
		Name:  "projects/demo/stacks/a",
		Kind:  "projects/demo/kinds/onyx-app",
		Image: "old",
		State: apiv1.Stack_STATE_READY,
		Etag:  "etag-1",
	})
	file := filepath.Join(t.TempDir(), "stacks.yaml")
	require.NoError(t, os.WriteFile(file, []byte(`name: projects/demo/stacks/a
kind: projects/demo/kinds/onyx-app
image: new
state: STATE_READY
---
name: projects/demo/stacks/b
kind: projects/demo/kinds/onyx-app
image: new
uri: https://ignored.example.com
`), 0o600))

	out, err := h.run("apply", "-f", file)
	require.NoError(t, err)
	assert.Equal(t, "stack/a configured\nstack/b created\n", out)

	require.Len(t, h.stacks.updated, 1)
	upd := h.stacks.updated[0]
	assert.Equal(t, []string{"image"}, upd.GetUpdateMask().GetPaths())
	assert.Equal(t, "etag-1", upd.GetStack().GetEtag())
	assert.Equal(t, "new", upd.GetStack().GetImage())
	assert.Equal(t, apiv1.Stack_STATE_UNSPECIFIED, upd.GetStack().GetState(), "output only fields are cleared")

	require.Len(t, h.stacks.created, 1)
	assert.Equal(t, "b", h.stacks.created[0].GetStackId())
	assert.Empty(t, h.stacks.created[0].GetStack().GetUri())

	t.Run("unchanged", func(t *testing.T) {
		h.put(&apiv1.Stack{Name: "projects/demo/stacks/a", Kind: "projects/demo/kinds/onyx-app", Image: "new"})
		file := filepath.Join(t.TempDir(), "a.json")
		require.NoError(t, os.WriteFile(file, []byte(`{"name": "projects/demo/stacks/a", "image": "new"}`), 0o600))
		out, err := h.run("apply", "-f", file)
		require.NoError(t, err)
		assert.Equal(t, "stack/a unchanged\n", out)
	})

	t.Run("immutable", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "a.cue")
		require.NoError(t, os.WriteFile(file, []byte(`name: "projects/demo/stacks/a"
kind: "projects/demo/kinds/other"
`), 0o600))
		_, err := h.run("apply", "-f", file)
		require.ErrorContains(t, err, "cannot change immutable fields kind")
	})
}

func TestRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.put(&apiv1.Stack{
		Name:   "projects/demo/stacks/a",
		Kind:   "projects/demo/kinds/onyx-app",
		Layers: []string{"projects/demo/layers/data"},
		Labels: map[string]string{"k": "v"},
		State:  apiv1.Stack_STATE_READY,
		Etag:   "e",
	})
	out, err := h.run("get", "stack", "a", "-o", "yaml")
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "a.yaml")
	require.NoError(t, os.WriteFile(file, []byte(out), 0o600))
	out, err = h.run("apply", "-f", file)
	require.NoError(t, err)
	assert.Equal(t, "stack/a unchanged\n", out)
}

func TestWait(t *testing.T) {
	h := newHarness(t)
	h.put(&apiv1.Stack{Name: "projects/demo/stacks/a", Uri: "https://a.example.com"})
	h.stacks.states["projects/demo/stacks/a"] = []apiv1.Stack_State{
		apiv1.Stack_STATE_CREATING, apiv1.Stack_STATE_UPDATING, apiv1.Stack_STATE_SLEEPING,
	}
	out, err := h.run("wait", "stack/a", "--for=ready")
	require.NoError(t, err)
	assert.Equal(t, "stack/a ready: https://a.example.com\n", out)

	t.Run("failed", func(t *testing.T) {
		h.put(&apiv1.Stack{
			Name:  "projects/demo/stacks/f",
			State: apiv1.Stack_STATE_FAILED,
			Conditions: []*apiv1.Condition{{
				Type: "Ready", Status: apiv1.Condition_STATUS_FALSE,
				Reason: "ImagePullBackOff", Message: "image not allowed",
			}},
		})
		_, err := h.run("wait", "stacks/f")
		require.Error(t, err)
		assert.Equal(t, "projects/demo/stacks/f is FAILED; Ready FALSE (ImagePullBackOff): image not allowed", err.Error())
	})

	t.Run("timeout", func(t *testing.T) {
		h.put(&apiv1.Stack{Name: "projects/demo/stacks/slow", State: apiv1.Stack_STATE_CREATING})
		_, err := h.run("wait", "stack/slow", "--timeout", "20ms")
		require.ErrorContains(t, err, "timed out waiting for projects/demo/stacks/slow to be ready: state CREATING")
	})

	t.Run("not found", func(t *testing.T) {
		_, err := h.run("wait", "stack/missing")
		require.ErrorContains(t, err, "not_found")
	})
}

func TestNotLoggedIn(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, os.Remove(filepath.Join(h.dir, tokensFile)))
	_, err := h.run("get", "stacks")
	require.ErrorContains(t, err, "run holos api login")
}

func TestProjectRequired(t *testing.T) {
	h := newHarness(t)
	_, err := h.run("--context", "nope", "get", "stacks")
	require.ErrorContains(t, err, `no context named "nope"`)
	_, err = h.run("--server", h.server.URL, "config", "set-context", "bare")
	require.NoError(t, err)
	_, err = h.run("--context", "bare", "get", "stacks")
	require.ErrorContains(t, err, "stacks live in a project")
}

func TestApplyStrictEtag(t *testing.T) {
	h := newHarness(t)
	h.put(&apiv1.Stack{Name: "projects/demo/stacks/a", Kind: "projects/demo/kinds/k", Image: "old", Etag: "live"})
	file := filepath.Join(t.TempDir(), "a.yaml")
	require.NoError(t, os.WriteFile(file, []byte("name: projects/demo/stacks/a\nimage: new\netag: stale\n"), 0o600))

	_, err := h.run("apply", "-f", file)
	require.NoError(t, err)
	assert.Equal(t, "live", h.stacks.updated[0].GetStack().GetEtag())

	_, err = h.run("apply", "-f", file, "--strict-etag")
	require.NoError(t, err)
	assert.Equal(t, "stale", h.stacks.updated[1].GetStack().GetEtag())
}

func TestFileProject(t *testing.T) {
	h := newHarness(t)
	file := filepath.Join(t.TempDir(), "a.yaml")
	require.NoError(t, os.WriteFile(file, []byte("name: projects/other/stacks/a\nkind: projects/other/kinds/k\n"), 0o600))
	for _, verb := range []string{"create", "apply"} {
		_, err := h.run(verb, "-p", "demo", "-f", file)
		require.ErrorContains(t, err, "projects/other/stacks/a is not in project demo", verb)
	}
	assert.Empty(t, h.stacks.created)
}

func TestInsecureServer(t *testing.T) {
	h := newHarness(t)
	_, err := h.run("--server", "http://api.example.com", "get", "stacks")
	require.ErrorContains(t, err, "plain http")
	o := &Options{ConfigDir: h.dir, Server: "http://api.example.com", InsecureHTTP: true}
	server, _, err := o.target()
	require.NoError(t, err)
	assert.Equal(t, "http://api.example.com", server)
}
