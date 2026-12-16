package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/holos-run/holos/internal/errors"
	"golang.org/x/oauth2"
)

// DefaultClientID is the public Keycloak client of holos api login.
const DefaultClientID = "holos-api-login"

const (
	// lockTimeout is how long a command waits for another holos process to
	// finish with the tokens file.
	lockTimeout = 30 * time.Second
	// lockPoll is how often it tries the lock again.
	lockPoll = 50 * time.Millisecond
)

// ServerToken is the token of one server and what is needed to refresh it.
type ServerToken struct {
	Issuer   string        `json:"issuer"`
	ClientID string        `json:"clientID"`
	TokenURL string        `json:"tokenURL"`
	Token    *oauth2.Token `json:"token"`
}

// tokenStore reads and writes the tokens file, keyed by server URL.  Every
// change holds an flock on the file's lock file, so two holos processes do not
// both spend the same refresh token.
type tokenStore struct {
	path string
}

func newTokenStore(dir string) *tokenStore {
	return &tokenStore{path: filepath.Join(dir, tokensFile)}
}

func (s *tokenStore) load() (map[string]*ServerToken, error) {
	tokens := map[string]*ServerToken{}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return tokens, nil
		}
		return nil, errors.Wrap(err)
	}
	if err := json.Unmarshal(data, &tokens); err != nil {
		return nil, errors.Format("could not read %s: %w", tokensFile, err)
	}
	return tokens, nil
}

func (s *tokenStore) save(tokens map[string]*ServerToken) error {
	data, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return errors.Wrap(err)
	}
	return writePrivate(s.path, data)
}

// lock takes the lock of the tokens file and returns its release.
func (s *tokenStore) lock(ctx context.Context) (func(), error) {
	if err := privateDir(filepath.Dir(s.path)); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(s.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, errors.Wrap(err)
	}
	ctx, cancel := context.WithTimeout(ctx, lockTimeout)
	defer cancel()
	for {
		ok, err := tryLock(f)
		if err != nil {
			// A filesystem without flock refuses it; go on without the lock.
			return func() { _ = f.Close() }, nil
		}
		if ok {
			// Closing the file releases the flock.
			return func() { _ = f.Close() }, nil
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, errors.Format("timed out waiting for the lock on %s", s.path)
		case <-time.After(lockPoll):
		}
	}
}

// update calls fn with the tokens under the lock, and saves them when fn
// returns true.
func (s *tokenStore) update(ctx context.Context, fn func(map[string]*ServerToken) (bool, error)) error {
	release, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	tokens, err := s.load()
	if err != nil {
		return err
	}
	changed, err := fn(tokens)
	if err != nil || !changed {
		return err
	}
	return s.save(tokens)
}

// Get returns the token of server, or nil when there is none.  The file is
// replaced atomically, so a read needs no lock.
func (s *tokenStore) Get(server string) (*ServerToken, error) {
	tokens, err := s.load()
	if err != nil {
		return nil, err
	}
	return tokens[server], nil
}

// Put stores the token of server.
func (s *tokenStore) Put(ctx context.Context, server string, st *ServerToken) error {
	return s.update(ctx, func(tokens map[string]*ServerToken) (bool, error) {
		tokens[server] = st
		return true, nil
	})
}

// oauthConfig returns the oauth2 config of a public client.
func oauthConfig(clientID, deviceURL, tokenURL string, scopes []string) *oauth2.Config {
	return &oauth2.Config{
		ClientID: clientID,
		Endpoint: oauth2.Endpoint{
			DeviceAuthURL: deviceURL,
			TokenURL:      tokenURL,
			AuthStyle:     oauth2.AuthStyleInParams,
		},
		Scopes: scopes,
	}
}

// savingTokenSource returns the stored token while it is valid.  When it
// expires it takes the lock, reads the file again, since another process may
// have refreshed it, and only then refreshes and stores the new token.
type savingTokenSource struct {
	ctx    context.Context
	server string
	store  *tokenStore
	mu     sync.Mutex
	cur    *oauth2.Token
}

func (s *savingTokenSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur.Valid() {
		return s.cur, nil
	}
	err := s.store.update(s.ctx, func(tokens map[string]*ServerToken) (bool, error) {
		st := tokens[s.server]
		if st == nil || st.Token == nil {
			return false, errors.Format("not logged in to %s: run holos api login", s.server)
		}
		if st.Token.Valid() {
			s.cur = st.Token
			return false, nil
		}
		conf := oauthConfig(st.ClientID, "", st.TokenURL, nil)
		tok, err := conf.TokenSource(s.ctx, st.Token).Token()
		if err != nil {
			return false, errors.Format("could not refresh the token of %s, run holos api login: %w", s.server, err)
		}
		st.Token = tok
		s.cur = tok
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return s.cur, nil
}

// tokenSource returns a refreshing token source for server.
func tokenSource(ctx context.Context, store *tokenStore, server string) (oauth2.TokenSource, error) {
	st, err := store.Get(server)
	if err != nil {
		return nil, err
	}
	if st == nil || st.Token == nil {
		return nil, errors.Format("not logged in to %s: run holos api login", server)
	}
	return &savingTokenSource{ctx: ctx, server: server, store: store, cur: st.Token}, nil
}

// discoverIssuer reads the protected resource metadata of the server's MCP
// endpoint (RFC 9728), checks that it describes the server, and returns its
// first authorization server.
func discoverIssuer(ctx context.Context, hc *http.Client, server string) (string, error) {
	var meta struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	if err := getJSON(ctx, hc, server+"/.well-known/oauth-protected-resource/mcp", &meta); err != nil {
		return "", errors.Format("could not discover the issuer of %s, pass --issuer: %w", server, err)
	}
	if want := server + "/mcp"; meta.Resource != want {
		return "", errors.Format("the protected resource metadata of %s names resource %q, want %q", server, meta.Resource, want)
	}
	if len(meta.AuthorizationServers) == 0 {
		return "", errors.Format("%s names no authorization server, pass --issuer", server)
	}
	return meta.AuthorizationServers[0], nil
}

// providerMetadata is the part of the OpenID provider metadata login uses.
type providerMetadata struct {
	Issuer                      string `json:"issuer"`
	DeviceAuthorizationEndpoint string `json:"device_authorization_endpoint"`
	TokenEndpoint               string `json:"token_endpoint"`
}

// discoverProvider reads the provider metadata of issuer and checks that it
// names the same issuer and https endpoints.
func discoverProvider(ctx context.Context, hc *http.Client, issuer string) (*providerMetadata, error) {
	var meta providerMetadata
	u := strings.TrimSuffix(issuer, "/") + "/.well-known/openid-configuration"
	if err := getJSON(ctx, hc, u, &meta); err != nil {
		return nil, errors.Format("could not read the provider metadata of %s: %w", issuer, err)
	}
	if meta.Issuer != issuer {
		return nil, errors.Format("the provider metadata of %s names issuer %q", issuer, meta.Issuer)
	}
	if meta.DeviceAuthorizationEndpoint == "" || meta.TokenEndpoint == "" {
		return nil, errors.Format("%s has no device authorization endpoint", issuer)
	}
	if err := checkSecure("device authorization endpoint", meta.DeviceAuthorizationEndpoint, false); err != nil {
		return nil, err
	}
	if err := checkSecure("token endpoint", meta.TokenEndpoint, false); err != nil {
		return nil, err
	}
	return &meta, nil
}

func getJSON(ctx context.Context, hc *http.Client, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return errors.Wrap(err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return errors.Wrap(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return errors.Format("GET %s: %s", u, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return errors.Wrap(err)
	}
	return errors.Wrap(json.Unmarshal(body, v))
}

// loginOptions are the inputs of the device flow.
type loginOptions struct {
	Server   string
	Issuer   string
	ClientID string
	Scopes   []string
}

// deviceLogin runs the OAuth 2.0 device flow (RFC 8628) with PKCE S256 and
// returns the token to store.
func deviceLogin(ctx context.Context, hc *http.Client, w io.Writer, o loginOptions) (*ServerToken, error) {
	issuer := o.Issuer
	if issuer == "" {
		var err error
		if issuer, err = discoverIssuer(ctx, hc, o.Server); err != nil {
			return nil, err
		}
	}
	if err := checkSecure("issuer", issuer, false); err != nil {
		return nil, err
	}
	meta, err := discoverProvider(ctx, hc, issuer)
	if err != nil {
		return nil, err
	}
	conf := oauthConfig(o.ClientID, meta.DeviceAuthorizationEndpoint, meta.TokenEndpoint, o.Scopes)
	ctx = context.WithValue(ctx, oauth2.HTTPClient, hc)

	verifier := oauth2.GenerateVerifier()
	da, err := conf.DeviceAuth(ctx, oauth2.S256ChallengeOption(verifier))
	if err != nil {
		return nil, errors.Format("could not start the device flow: %w", err)
	}
	_, _ = fmt.Fprintf(w, "Signing in at %s\n", issuer)
	if da.VerificationURIComplete != "" {
		_, _ = fmt.Fprintf(w, "Open %s to sign in.\n", da.VerificationURIComplete)
		_, _ = fmt.Fprintf(w, "Confirm the code %s.\n", da.UserCode)
	} else {
		_, _ = fmt.Fprintf(w, "Open %s and enter the code %s.\n", da.VerificationURI, da.UserCode)
	}
	tok, err := conf.DeviceAccessToken(ctx, da, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, errors.Format("could not sign in: %w", err)
	}
	return &ServerToken{
		Issuer:   issuer,
		ClientID: o.ClientID,
		TokenURL: meta.TokenEndpoint,
		Token:    tok,
	}, nil
}
