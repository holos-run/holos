package api

import (
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"

	"github.com/holos-run/holos/internal/errors"
	"sigs.k8s.io/yaml"
)

const (
	// configFile holds the contexts, like a kubeconfig.
	configFile = "config.yaml"
	// tokensFile holds the tokens of each server, apart from the contexts.
	tokensFile = "tokens.json"
)

// Context names a server and the default project to use with it.
type Context struct {
	Name    string `json:"name"`
	Server  string `json:"server"`
	Project string `json:"project,omitempty"`
	// Issuer is the issuer the last login to Server signed in at.
	Issuer string `json:"issuer,omitempty"`
}

// Config is the contexts file, the kubeconfig of holos api.
type Config struct {
	CurrentContext string     `json:"currentContext,omitempty"`
	Contexts       []*Context `json:"contexts,omitempty"`
}

// Context returns the named context, or nil.
func (c *Config) Context(name string) *Context {
	for _, ctx := range c.Contexts {
		if ctx.Name == name {
			return ctx
		}
	}
	return nil
}

// ContextForServer returns the first context of server, or nil.
func (c *Config) ContextForServer(server string) *Context {
	for _, ctx := range c.Contexts {
		if ctx.Server == server {
			return ctx
		}
	}
	return nil
}

// defaultConfigDir returns the holos/api directory in the user config dir.
func defaultConfigDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return filepath.Join(".holos", "api")
	}
	return filepath.Join(dir, "holos", "api")
}

func loadConfig(dir string) (*Config, error) {
	cfg := &Config{}
	data, err := os.ReadFile(filepath.Join(dir, configFile))
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, errors.Wrap(err)
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, errors.Format("could not read %s: %w", configFile, err)
	}
	return cfg, nil
}

func saveConfig(dir string, cfg *Config) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return errors.Wrap(err)
	}
	return writePrivate(filepath.Join(dir, configFile), data)
}

// writePrivate writes data to path with mode 0600, creating the directory with
// mode 0700.  It replaces the file atomically.
func writePrivate(path string, data []byte) error {
	if err := privateDir(filepath.Dir(path)); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return errors.Wrap(err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return errors.Wrap(err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return errors.Wrap(err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return errors.Wrap(err)
	}
	if err := tmp.Close(); err != nil {
		return errors.Wrap(err)
	}
	return errors.Wrap(os.Rename(tmp.Name(), path))
}

// privateDir makes dir with mode 0700, and takes away the access of the group
// and others when an existing dir grants it, since dir holds tokens.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.Wrap(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return errors.Wrap(err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		slog.Warn("config directory is readable by others, changing its mode to 0700", "path", dir, "mode", perm.String())
		if err := os.Chmod(dir, 0o700); err != nil {
			return errors.Wrap(err)
		}
	}
	return nil
}

// isLoopback is true when the host of u is localhost or a loopback address.
func isLoopback(u *url.URL) bool {
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkSecure refuses a URL that is not https, unless it is http to a
// loopback address or insecure allows plain http.
func checkSecure(what, raw string, insecure bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.Format("invalid %s URL %q", what, raw)
	}
	switch {
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http" && (insecure || isLoopback(u)):
		return nil
	case u.Scheme == "http":
		return errors.Format("%s %s is plain http: use https", what, raw)
	}
	return errors.Format("invalid %s URL %q: scheme must be https", what, raw)
}

// normalizeServer returns the server URL without a trailing slash.  A server
// without a scheme is taken as https.
func normalizeServer(server string) (string, error) {
	if server == "" {
		return "", errors.New("no server: pass --server or run holos api config set-context")
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		u, err = url.Parse("https://" + server)
		if err != nil {
			return "", errors.Format("invalid server %q: %w", server, err)
		}
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", errors.Format("invalid server %q: scheme must be https", server)
	}
	u.Path = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}
