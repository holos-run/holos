package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// fakeIssuer is an OIDC provider with the device flow, and the protected
// resource metadata of an API server that names it.
type fakeIssuer struct {
	t      *testing.T
	server *httptest.Server
	// resource and issuerPath are what the metadata names, after the URL.
	resource   string
	issuerPath string
	mu         sync.Mutex
	challenge  string
	polls      int
	refreshes  int
}

func newFakeIssuer(t *testing.T) *fakeIssuer {
	f := &fakeIssuer{t: t, resource: "/mcp", issuerPath: "/realms/holos"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"resource":              f.server.URL + f.resource,
			"authorization_servers": []string{f.server.URL + "/realms/holos"},
		})
	})
	mux.HandleFunc("GET /realms/holos/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                        f.server.URL + f.issuerPath,
			"device_authorization_endpoint": f.server.URL + "/device",
			"token_endpoint":                f.server.URL + "/token",
		})
	})
	mux.HandleFunc("POST /device", func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.PostForm.Get("client_id") != DefaultClientID || r.PostForm.Get("code_challenge_method") != "S256" || r.PostForm.Get("code_challenge") == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request", "error_description": "PKCE required"})
			return
		}
		f.challenge = r.PostForm.Get("code_challenge")
		writeJSON(w, http.StatusOK, map[string]any{
			"device_code":               "device-1",
			"user_code":                 "ABCD-EFGH",
			"verification_uri":          f.server.URL + "/activate",
			"verification_uri_complete": f.server.URL + "/activate?user_code=ABCD-EFGH",
			"expires_in":                60,
			"interval":                  1,
		})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.PostForm.Get("grant_type") {
		case "urn:ietf:params:oauth:grant-type:device_code":
			f.polls++
			if f.polls == 1 {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "authorization_pending"})
				return
			}
			if oauth2.S256ChallengeFromVerifier(r.PostForm.Get("code_verifier")) != f.challenge {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "PKCE verification failed"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token": "access-1", "refresh_token": "refresh-1", "token_type": "Bearer", "expires_in": 300,
			})
		case "refresh_token":
			if r.PostForm.Get("refresh_token") != "refresh-1" || r.PostForm.Get("client_id") != DefaultClientID {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
				return
			}
			f.refreshes++
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token": "access-2", "refresh_token": "refresh-2", "token_type": "Bearer", "expires_in": 300,
			})
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
		}
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func TestLogin(t *testing.T) {
	if testing.Short() {
		t.Skip("the device flow polls once a second")
	}
	f := newFakeIssuer(t)
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	cmd := New(&Options{ConfigDir: dir, Stdout: &out, Stderr: &errOut})
	cmd.SetArgs([]string{"login", "--server", f.server.URL})
	cmd.SetContext(context.Background())
	require.NoError(t, cmd.Execute())

	assert.Contains(t, errOut.String(), "Signing in at "+f.server.URL+"/realms/holos\n")
	assert.Contains(t, errOut.String(), "/activate?user_code=ABCD-EFGH")
	assert.Contains(t, errOut.String(), "ABCD-EFGH")
	assert.Equal(t, "Logged in to "+f.server.URL+"\n", out.String())

	info, err := os.Stat(filepath.Join(dir, tokensFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	st, err := newTokenStore(dir).Get(f.server.URL)
	require.NoError(t, err)
	require.NotNil(t, st)
	assert.Equal(t, f.server.URL+"/realms/holos", st.Issuer)
	assert.Equal(t, f.server.URL+"/token", st.TokenURL)
	assert.Equal(t, "access-1", st.Token.AccessToken)
	assert.Equal(t, "refresh-1", st.Token.RefreshToken)

	// The tokens stay out of the contexts file, which login fills in.
	data, err := os.ReadFile(filepath.Join(dir, configFile))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "access-1")
	cfg, err := loadConfig(dir)
	require.NoError(t, err)
	host := strings.TrimPrefix(f.server.URL, "http://")
	assert.Equal(t, host, cfg.CurrentContext)
	assert.Equal(t, f.server.URL, cfg.Context(host).Server)
	assert.Equal(t, f.server.URL+"/realms/holos", cfg.Context(host).Issuer)

	var warn bytes.Buffer
	require.NoError(t, ensureContext(dir, f.server.URL, "https://other.example.com/realms/x", &warn))
	assert.Contains(t, warn.String(), "warning: context")
}

func TestLoginChecksMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, resource, issuerPath, want string
	}{
		{"resource", "/other", "/realms/holos", "names resource"},
		{"issuer", "/mcp", "/realms/evil", "names issuer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeIssuer(t)
			f.resource, f.issuerPath = tc.resource, tc.issuerPath
			_, err := deviceLogin(context.Background(), http.DefaultClient, io.Discard, loginOptions{
				Server: f.server.URL, ClientID: DefaultClientID,
			})
			require.ErrorContains(t, err, tc.want)
		})
	}
	_, err := deviceLogin(context.Background(), http.DefaultClient, io.Discard, loginOptions{
		Server: "https://api.example.com", Issuer: "http://keycloak.example.com/realms/holos", ClientID: DefaultClientID,
	})
	require.ErrorContains(t, err, "plain http")
}

// TestRefreshShared checks that two processes, each with its own token source,
// spend the refresh token once: the second reads the token the first stored.
func TestRefreshShared(t *testing.T) {
	f := newFakeIssuer(t)
	dir := t.TempDir()
	require.NoError(t, newTokenStore(dir).Put(context.Background(), "https://api.example.com", &ServerToken{
		ClientID: DefaultClientID,
		TokenURL: f.server.URL + "/token",
		Token:    &oauth2.Token{AccessToken: "access-1", RefreshToken: "refresh-1", Expiry: time.Now().Add(-time.Minute)},
	}))
	var wg sync.WaitGroup
	for range 4 {
		src, err := tokenSource(context.Background(), newTokenStore(dir), "https://api.example.com")
		require.NoError(t, err)
		wg.Go(func() {
			tok, err := src.Token()
			assert.NoError(t, err)
			assert.Equal(t, "access-2", tok.AccessToken)
		})
	}
	wg.Wait()
	assert.Equal(t, 1, f.refreshes)
}

func TestRefresh(t *testing.T) {
	f := newFakeIssuer(t)
	dir := t.TempDir()
	store := newTokenStore(dir)
	require.NoError(t, store.Put(context.Background(), "https://api.example.com", &ServerToken{
		ClientID: DefaultClientID,
		TokenURL: f.server.URL + "/token",
		Token:    &oauth2.Token{AccessToken: "access-1", RefreshToken: "refresh-1", Expiry: time.Now().Add(-time.Minute)},
	}))
	src, err := tokenSource(context.Background(), store, "https://api.example.com")
	require.NoError(t, err)
	tok, err := src.Token()
	require.NoError(t, err)
	assert.Equal(t, "access-2", tok.AccessToken)
	assert.Equal(t, 1, f.refreshes)

	st, err := store.Get("https://api.example.com")
	require.NoError(t, err)
	assert.Equal(t, "access-2", st.Token.AccessToken)
	assert.Equal(t, "refresh-2", st.Token.RefreshToken)

	// A fresh token is not refreshed again.
	_, err = src.Token()
	require.NoError(t, err)
	assert.Equal(t, 1, f.refreshes)
}

func TestLoginNeedsPKCE(t *testing.T) {
	f := newFakeIssuer(t)
	cfg := oauthConfig(DefaultClientID, f.server.URL+"/device", f.server.URL+"/token", nil)
	_, err := cfg.DeviceAuth(context.Background())
	require.Error(t, err, "the fake issuer refuses a device flow without PKCE")
}

func TestContexts(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmd := New(&Options{ConfigDir: dir, Stdout: &out, Stderr: &out})
		cmd.SetArgs(args)
		cmd.SetContext(context.Background())
		require.NoError(t, cmd.Execute())
		return out.String()
	}
	run("--server", "api.example.com", "-p", "demo", "config", "set-context", "one")
	run("--server", "https://api.example.org/", "config", "set-context", "two")
	run("config", "use-context", "two")
	run("-p", "other", "config", "set-context")
	out := run("config", "get-contexts")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 3)
	assert.Regexp(t, `^\s+one\s+https://api.example.com\s+demo$`, lines[1])
	assert.Regexp(t, `^\*\s+two\s+https://api.example.org\s+other$`, lines[2])

	info, err := os.Stat(filepath.Join(dir, configFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	o := &Options{ConfigDir: dir, Context: "one"}
	server, project, err := o.target()
	require.NoError(t, err)
	assert.Equal(t, "https://api.example.com", server)
	assert.Equal(t, "demo", project)
}
