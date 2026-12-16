// Package api implements holos api, the commands that work with a Holos API
// server: login, contexts, and kubectl-like verbs over its resources.
package api

import (
	"context"
	"io"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/holos-run/holos/internal/cli/command"
	"github.com/holos-run/holos/internal/errors"
	"github.com/spf13/cobra"
	"golang.org/x/oauth2"
)

// Options are the flags and streams shared by every holos api command.
type Options struct {
	ConfigDir string
	Context   string
	Server    string
	Project   string
	// InsecureHTTP allows a plain http server that is not on a loopback
	// address.
	InsecureHTTP bool
	// RequestTimeout bounds each call but a log stream.
	RequestTimeout time.Duration

	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer

	// HTTPClient is the base client of every call, http.DefaultClient when nil.
	HTTPClient *http.Client
	// PollInterval is how often wait polls a resource.
	PollInterval time.Duration
}

// New returns the holos api command group.
func New(o *Options) *cobra.Command {
	if o.ConfigDir == "" {
		o.ConfigDir = defaultConfigDir()
	}
	if o.PollInterval == 0 {
		o.PollInterval = 2 * time.Second
	}
	if o.RequestTimeout == 0 {
		o.RequestTimeout = 30 * time.Second
	}
	cmd := command.New("api")
	cmd.Short = "work with resources of a Holos API server"
	cmd.Long = "The api commands work with a Holos API server, as kubectl works with a\n" +
		"Kubernetes API server.  Run holos api login to sign in."
	cmd.RunE = func(c *cobra.Command, _ []string) error { return c.Usage() }
	pf := cmd.PersistentFlags()
	pf.StringVar(&o.ConfigDir, "config-dir", o.ConfigDir, "directory of the contexts and tokens files")
	pf.StringVar(&o.Context, "context", "", "context to use instead of the current context")
	pf.StringVar(&o.Server, "server", "", "server URL, overrides the context's server")
	pf.StringVarP(&o.Project, "project", "p", "", "project, overrides the context's project")
	pf.BoolVar(&o.InsecureHTTP, "insecure-http", false, "allow a plain http server that is not on a loopback address")
	pf.DurationVar(&o.RequestTimeout, "request-timeout", o.RequestTimeout, "timeout of each call but a log stream")

	cmd.AddCommand(newLoginCmd(o))
	cmd.AddCommand(newConfigCmd(o))
	cmd.AddCommand(newGetCmd(o))
	cmd.AddCommand(newDescribeCmd(o))
	cmd.AddCommand(newCreateCmd(o))
	cmd.AddCommand(newDeleteCmd(o))
	cmd.AddCommand(newApplyCmd(o))
	cmd.AddCommand(newWaitCmd(o))
	cmd.AddCommand(newLogsCmd(o))
	clearVersion(cmd)
	return cmd
}

// clearVersion drops the --version flag cobra adds to every command, which
// the api group does not need and create uses for a data service's version.
func clearVersion(cmd *cobra.Command) {
	cmd.Version = ""
	for _, c := range cmd.Commands() {
		clearVersion(c)
	}
}

// timeoutInterceptor bounds each unary call by d.  A log stream is not unary,
// so it may follow for as long as the person wants.
func timeoutInterceptor(d time.Duration) connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			ctx, cancel := context.WithTimeout(ctx, d)
			defer cancel()
			return next(ctx, req)
		}
	}
}

func (o *Options) httpClient() *http.Client {
	if o.HTTPClient != nil {
		return o.HTTPClient
	}
	return http.DefaultClient
}

// target resolves the server and the project from the flags and the context.
func (o *Options) target() (server, project string, err error) {
	cfg, err := loadConfig(o.ConfigDir)
	if err != nil {
		return "", "", err
	}
	name := o.Context
	if name == "" {
		name = cfg.CurrentContext
	}
	var cur *Context
	if name != "" {
		if cur = cfg.Context(name); cur == nil && o.Context != "" {
			return "", "", errors.Format("no context named %q", name)
		}
	}
	if cur != nil {
		server, project = cur.Server, cur.Project
	}
	if o.Server != "" {
		server = o.Server
	}
	if o.Project != "" {
		project = o.Project
	}
	if server, err = normalizeServer(server); err != nil {
		return "", "", err
	}
	if err := checkSecure("server", server, o.InsecureHTTP); err != nil {
		return "", "", errors.Format("%w, or pass --insecure-http", err)
	}
	return server, project, nil
}

// session is a resolved server with an authenticated client.
type session struct {
	server  string
	project string
	clients *clients
}

func (o *Options) session(ctx context.Context) (*session, error) {
	server, project, err := o.target()
	if err != nil {
		return nil, err
	}
	src, err := tokenSource(context.WithValue(ctx, oauth2.HTTPClient, o.httpClient()), newTokenStore(o.ConfigDir), server)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{Transport: &oauth2.Transport{Source: src, Base: o.httpClient().Transport}}
	return &session{server: server, project: project, clients: newClients(hc, server, connect.WithInterceptors(timeoutInterceptor(o.RequestTimeout)))}, nil
}

// requireProject returns the project for a type that lives in one.
func (s *session) requireProject(t *resourceType) (string, error) {
	if t.inProject && s.project == "" {
		return "", errors.Format("%s live in a project: pass -p or set the context's project", t.plural)
	}
	return s.project, nil
}
