package api

import (
	"fmt"
	"io"
	"net/url"
	"text/tabwriter"

	"github.com/holos-run/holos/internal/cli/command"
	"github.com/holos-run/holos/internal/errors"
	"github.com/spf13/cobra"
)

func newLoginCmd(o *Options) *cobra.Command {
	lo := loginOptions{ClientID: DefaultClientID, Scopes: []string{"openid"}}
	cmd := command.New("login")
	cmd.Short = "sign in to a Holos API server with the device flow"
	cmd.Long = "login signs in with the OAuth 2.0 device flow and PKCE.  It finds the\n" +
		"issuer in the server's protected resource metadata unless --issuer names it,\n" +
		"and stores the token apart from the contexts file.  Commands refresh it\n" +
		"when it expires.  A server with no context gets one named after its host.\n\n" +
		"The issuer and its endpoints must be https, or http on a loopback address,\n" +
		"and the issuer must name itself in its metadata.  Keycloak gives a refresh\n" +
		"token with the openid scope, which lasts as long as the SSO session; add\n" +
		"--scope offline_access for an offline token where the client allows it."
	cmd.Flags().StringVar(&lo.Issuer, "issuer", "", "OIDC issuer URL, discovered from the server when empty")
	cmd.Flags().StringVar(&lo.ClientID, "client-id", lo.ClientID, "public OAuth client ID")
	cmd.Flags().StringSliceVar(&lo.Scopes, "scope", lo.Scopes, "OAuth scopes")
	cmd.RunE = func(c *cobra.Command, _ []string) error {
		server, _, err := o.target()
		if err != nil {
			return err
		}
		lo.Server = server
		st, err := deviceLogin(c.Context(), o.httpClient(), o.Stderr, lo)
		if err != nil {
			return err
		}
		if err := newTokenStore(o.ConfigDir).Put(c.Context(), server, st); err != nil {
			return err
		}
		if err := ensureContext(o.ConfigDir, server, st.Issuer, o.Stderr); err != nil {
			return err
		}
		_, err = fmt.Fprintf(o.Stdout, "Logged in to %s\n", server)
		return errors.Wrap(err)
	}
	return cmd
}

// ensureContext records the issuer of server in its contexts, adding a context
// when none names server and making it current when there is no current
// context.  It warns when the issuer differs from the one a login found
// before.
func ensureContext(dir, server, issuer string, w io.Writer) error {
	cfg, err := loadConfig(dir)
	if err != nil {
		return err
	}
	found := false
	for _, ctx := range cfg.Contexts {
		if ctx.Server != server {
			continue
		}
		found = true
		if ctx.Issuer != "" && ctx.Issuer != issuer {
			_, _ = fmt.Fprintf(w, "warning: context %q signed in at %s before, and now at %s\n", ctx.Name, ctx.Issuer, issuer)
		}
		ctx.Issuer = issuer
	}
	if !found {
		name := server
		if u, err := url.Parse(server); err == nil && u.Host != "" {
			name = u.Host
		}
		if cfg.Context(name) != nil {
			return errors.Format("a context named %q has another server: run holos api config set-context", name)
		}
		cfg.Contexts = append(cfg.Contexts, &Context{Name: name, Server: server, Issuer: issuer})
		if cfg.CurrentContext == "" {
			cfg.CurrentContext = name
		}
	}
	return saveConfig(dir, cfg)
}

func newConfigCmd(o *Options) *cobra.Command {
	cmd := command.New("config")
	cmd.Short = "manage the contexts of holos api"
	cmd.RunE = func(c *cobra.Command, _ []string) error { return c.Usage() }

	use := command.New("use-context")
	use.Use = "use-context NAME"
	use.Short = "make a context current"
	use.Args = cobra.ExactArgs(1)
	use.RunE = func(_ *cobra.Command, args []string) error {
		cfg, err := loadConfig(o.ConfigDir)
		if err != nil {
			return err
		}
		if cfg.Context(args[0]) == nil {
			return errors.Format("no context named %q", args[0])
		}
		cfg.CurrentContext = args[0]
		if err := saveConfig(o.ConfigDir, cfg); err != nil {
			return err
		}
		_, err = fmt.Fprintf(o.Stdout, "Switched to context %q.\n", args[0])
		return errors.Wrap(err)
	}

	get := command.New("get-contexts")
	get.Short = "list the contexts"
	get.RunE = func(_ *cobra.Command, _ []string) error {
		cfg, err := loadConfig(o.ConfigDir)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(o.Stdout, 0, 8, 3, ' ', 0)
		_, _ = fmt.Fprintln(tw, "CURRENT\tNAME\tSERVER\tPROJECT")
		for _, ctx := range cfg.Contexts {
			cur := ""
			if ctx.Name == cfg.CurrentContext {
				cur = "*"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", cur, ctx.Name, ctx.Server, ctx.Project)
		}
		return errors.Wrap(tw.Flush())
	}

	set := command.New("set-context")
	set.Use = "set-context [NAME]"
	set.Short = "add or change a context; the current one when NAME is empty"
	set.Long = "set-context sets the server and the project of a context, taken from the\n" +
		"--server and --project flags.  It changes the current context when NAME is\n" +
		"empty, and adds a context when NAME names none, making it current if there\n" +
		"is no current context."
	set.Args = cobra.MaximumNArgs(1)
	set.RunE = func(_ *cobra.Command, args []string) error {
		cfg, err := loadConfig(o.ConfigDir)
		if err != nil {
			return err
		}
		name := cfg.CurrentContext
		if len(args) == 1 {
			name = args[0]
		}
		if name == "" {
			return errors.New("no current context: name one")
		}
		ctx := cfg.Context(name)
		if ctx == nil {
			ctx = &Context{Name: name}
			cfg.Contexts = append(cfg.Contexts, ctx)
		}
		if o.Server != "" {
			if ctx.Server, err = normalizeServer(o.Server); err != nil {
				return err
			}
			if err := checkSecure("server", ctx.Server, o.InsecureHTTP); err != nil {
				return errors.Format("%w, or pass --insecure-http", err)
			}
		}
		if o.Project != "" {
			ctx.Project = o.Project
		}
		if ctx.Server == "" {
			return errors.Format("context %q has no server: pass --server", name)
		}
		if cfg.CurrentContext == "" {
			cfg.CurrentContext = name
		}
		if err := saveConfig(o.ConfigDir, cfg); err != nil {
			return err
		}
		_, err = fmt.Fprintf(o.Stdout, "Context %q set.\n", name)
		return errors.Wrap(err)
	}

	cmd.AddCommand(use, get, set)
	return cmd
}
