package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	apiv1 "github.com/holos-run/api/gen/holos/api/v1"
	"github.com/holos-run/holos/internal/cli/command"
	"github.com/holos-run/holos/internal/errors"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const typesHelp = "Types: organizations, projects, kinds, layers, stacks, postgresInstances,\n" +
	"valkeyInstances and buckets, singular or plural."

// ref is a resource named on the command line.
type ref struct {
	typ  *resourceType
	name string
}

// resolveRefs turns TYPE [NAME...] or TYPE/NAME... into full resource names.
// A NAME may be a full resource name.
func (s *session) resolveRefs(args []string) (*resourceType, []ref, error) {
	if len(args) == 0 {
		return nil, nil, errors.New("name a resource type")
	}
	var refs []ref
	var typ *resourceType
	if strings.Contains(args[0], "/") {
		for _, arg := range args {
			typeName, id, _ := strings.Cut(arg, "/")
			t, err := lookupType(typeName)
			if err != nil {
				return nil, nil, err
			}
			if typ == nil {
				typ = t
			}
			r, err := s.ref(t, id)
			if err != nil {
				return nil, nil, err
			}
			refs = append(refs, r)
		}
		return typ, refs, nil
	}
	typ, err := lookupType(args[0])
	if err != nil {
		return nil, nil, err
	}
	for _, id := range args[1:] {
		r, err := s.ref(typ, id)
		if err != nil {
			return nil, nil, err
		}
		refs = append(refs, r)
	}
	return typ, refs, nil
}

func (s *session) ref(t *resourceType, id string) (ref, error) {
	if strings.Contains(id, "/") {
		nt, _, _, err := typeOfName(id)
		if err != nil {
			return ref{}, err
		}
		if nt != t {
			return ref{}, errors.Format("%s is not a %s", id, t.singular)
		}
		return ref{typ: t, name: id}, nil
	}
	project, err := s.requireProject(t)
	if err != nil {
		return ref{}, err
	}
	return ref{typ: t, name: t.Name(project, id)}, nil
}

// refName expands the id of a resource the user names in a flag, such as
// --kind or --layer, to its full name in project.
func refName(t *resourceType, project, id string) string {
	if strings.Contains(id, "/") {
		return id
	}
	return t.Name(project, id)
}

func newGetCmd(o *Options) *cobra.Command {
	var output string
	cmd := command.New("get")
	cmd.Use = "get TYPE [NAME...]"
	cmd.Short = "list resources or get them by name"
	cmd.Long = "get lists the resources of a type, or gets the named ones.\n" + typesHelp
	cmd.Example = "  holos api get stacks\n  holos api get stack my-branch -o yaml"
	cmd.Args = cobra.MinimumNArgs(1)
	cmd.Flags().StringVarP(&output, "output", "o", "", "output format: yaml, json, name or wide")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		ctx := c.Context()
		s, err := o.session(ctx)
		if err != nil {
			return err
		}
		t, refs, err := s.resolveRefs(args)
		if err != nil {
			return err
		}
		if len(refs) == 0 {
			if t.list == nil {
				return errors.Format("%s cannot be listed", t.plural)
			}
			project, err := s.requireProject(t)
			if err != nil {
				return err
			}
			items, err := t.list(ctx, s.clients, t.Parent(project))
			if err != nil {
				return apiError(err)
			}
			return printItems(o.Stdout, t, output, items, true)
		}
		items := make([]proto.Message, 0, len(refs))
		for _, r := range refs {
			m, err := r.typ.get(ctx, s.clients, r.name)
			if err != nil {
				return apiError(err)
			}
			items = append(items, m)
		}
		return printItems(o.Stdout, t, output, items, len(args) > 2)
	}
	return cmd
}

func newDescribeCmd(o *Options) *cobra.Command {
	cmd := command.New("describe")
	cmd.Use = "describe TYPE NAME..."
	cmd.Short = "show the details of resources"
	cmd.Long = "describe prints the fields and the conditions of each named resource.\n" + typesHelp
	cmd.Args = cobra.MinimumNArgs(1)
	cmd.RunE = func(c *cobra.Command, args []string) error {
		ctx := c.Context()
		s, err := o.session(ctx)
		if err != nil {
			return err
		}
		_, refs, err := s.resolveRefs(args)
		if err != nil {
			return err
		}
		if len(refs) == 0 {
			return errors.New("name a resource to describe")
		}
		for i, r := range refs {
			m, err := r.typ.get(ctx, s.clients, r.name)
			if err != nil {
				return apiError(err)
			}
			if i > 0 {
				_, _ = fmt.Fprintln(o.Stdout)
			}
			if err := describe(o.Stdout, m); err != nil {
				return err
			}
		}
		return nil
	}
	return cmd
}

// createFlags are the fields create takes from flags.
type createFlags struct {
	file        string
	kind        string
	layers      []string
	image       string
	images      []string
	labels      []string
	params      []string
	dependsOn   []string
	displayName string
	version     string
	storageSize string
	memorySize  string
	wait        bool
	timeout     time.Duration
}

// pairs parses k=v flags into a map.
func pairs(flag string, values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(values))
	for _, v := range values {
		k, val, ok := strings.Cut(v, "=")
		if !ok || k == "" {
			return nil, errors.Format("--%s %q: want key=value", flag, v)
		}
		out[k] = val
	}
	return out, nil
}

// message builds the resource to create from the flags.
func (f *createFlags) message(t *resourceType, project string) (proto.Message, error) {
	params, err := pairs("param", f.params)
	if err != nil {
		return nil, err
	}
	switch t {
	case stackType:
		if f.kind == "" {
			return nil, errors.New("a stack needs --kind")
		}
		images, err := pairs("images", f.images)
		if err != nil {
			return nil, err
		}
		labels, err := pairs("label", f.labels)
		if err != nil {
			return nil, err
		}
		layers := make([]string, 0, len(f.layers))
		for _, l := range f.layers {
			layers = append(layers, refName(layerType, project, l))
		}
		return &apiv1.Stack{
			Kind:       refName(kindType, project, f.kind),
			Layers:     layers,
			Image:      f.image,
			Images:     images,
			Labels:     labels,
			Parameters: params,
		}, nil
	case layerType:
		if f.kind == "" {
			return nil, errors.New("a layer needs --kind")
		}
		images, err := pairs("images", f.images)
		if err != nil {
			return nil, err
		}
		deps := make([]string, 0, len(f.dependsOn))
		for _, d := range f.dependsOn {
			deps = append(deps, refName(layerType, project, d))
		}
		return &apiv1.Layer{
			Kind:       refName(kindType, project, f.kind),
			Parameters: params,
			Images:     images,
			DependsOn:  deps,
		}, nil
	case organizationType:
		return &apiv1.Organization{DisplayName: f.displayName}, nil
	case postgresType:
		return &apiv1.PostgresInstance{Version: f.version, StorageSize: f.storageSize}, nil
	case valkeyType:
		return &apiv1.ValkeyInstance{Version: f.version, MemorySize: f.memorySize}, nil
	case bucketType:
		return &apiv1.Bucket{}, nil
	}
	return nil, errors.Format("%s cannot be created", t.plural)
}

func newCreateCmd(o *Options) *cobra.Command {
	f := &createFlags{}
	cmd := command.New("create")
	cmd.Use = "create TYPE NAME [flags] | create -f FILE"
	cmd.Short = "create a resource from flags or a file"
	cmd.Long = "create makes a resource from flags, or each resource of a YAML, JSON or CUE\n" +
		"file in the form get -o yaml prints.  Layers are given lowest first.\n" + typesHelp
	cmd.Example = "  holos api create stack my-branch --kind onyx-app \\\n" +
		"    --layer onyx-data --layer onyx-workers --image REF --wait\n" +
		"  holos api create layer onyx-data --kind onyx-layer --param schema=6fb7"
	cmd.Args = cobra.RangeArgs(0, 2)
	fs := cmd.Flags()
	fs.StringVarP(&f.file, "filename", "f", "", "file of resources to create, - for stdin")
	fs.StringVar(&f.kind, "kind", "", "kind of a stack or a layer")
	fs.StringArrayVar(&f.layers, "layer", nil, "layer of a stack, repeatable, lowest first")
	fs.StringVar(&f.image, "image", "", "image of the containers that take the stack's image")
	fs.StringArrayVar(&f.images, "images", nil, "image of one container as name=ref, repeatable")
	fs.StringArrayVar(&f.labels, "label", nil, "label as key=value, repeatable")
	fs.StringArrayVar(&f.params, "param", nil, "parameter as key=value, repeatable")
	fs.StringArrayVar(&f.dependsOn, "depends-on", nil, "layer this layer depends on, repeatable")
	fs.StringVar(&f.displayName, "display-name", "", "display name of an organization")
	fs.StringVar(&f.version, "version", "", "version of a postgres or valkey instance")
	fs.StringVar(&f.storageSize, "storage-size", "", "storage size of a postgres instance")
	fs.StringVar(&f.memorySize, "memory-size", "", "memory size of a valkey instance")
	fs.BoolVar(&f.wait, "wait", false, "wait until the resource is ready")
	fs.DurationVar(&f.timeout, "timeout", 15*time.Minute, "how long --wait waits")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		ctx := c.Context()
		s, err := o.session(ctx)
		if err != nil {
			return err
		}
		var docs []*document
		if f.file != "" {
			if len(args) > 0 {
				return errors.New("pass a file or TYPE NAME, not both")
			}
			if docs, err = readDocuments(f.file, o.Stdin); err != nil {
				return err
			}
			for _, d := range docs {
				if err := checkProject(o, d); err != nil {
					return err
				}
				clearOutputOnly(d.msg)
			}
		} else {
			if len(args) != 2 {
				return errors.New("create needs TYPE NAME or -f FILE")
			}
			t, err := lookupType(args[0])
			if err != nil {
				return err
			}
			project, err := s.requireProject(t)
			if err != nil {
				return err
			}
			m, err := f.message(t, project)
			if err != nil {
				return err
			}
			docs = []*document{{typ: t, project: project, id: args[1], msg: m}}
		}
		for _, d := range docs {
			if d.typ.create == nil {
				return errors.Format("%s cannot be created", d.typ.plural)
			}
			if err := d.typ.create(ctx, s.clients, d.typ.Parent(d.project), d.id, d.msg); err != nil {
				return apiError(err)
			}
			_, _ = fmt.Fprintf(o.Stdout, "%s/%s created\n", d.typ.singular, d.id)
		}
		if f.wait {
			return waitAll(ctx, o, s, docs, f.timeout)
		}
		return nil
	}
	return cmd
}

// waitAll waits until each document's resource is ready, printing the URI of
// each stack.
func waitAll(ctx context.Context, o *Options, s *session, docs []*document, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for _, d := range docs {
		m, err := waitReady(ctx, o, s, d.typ, d.typ.Name(d.project, d.id), true)
		if err != nil {
			return err
		}
		printReady(o, d.typ, m)
	}
	return nil
}

func printReady(o *Options, t *resourceType, m proto.Message) {
	if st, ok := m.(*apiv1.Stack); ok && st.GetUri() != "" {
		_, _ = fmt.Fprintf(o.Stdout, "%s/%s ready: %s\n", t.singular, shortName(nameOf(m)), st.GetUri())
		return
	}
	_, _ = fmt.Fprintf(o.Stdout, "%s/%s ready\n", t.singular, shortName(nameOf(m)))
}

// waitReady polls a resource until its state is ready or failed.  The server
// derives each long-running operation from the resource's status, so polling
// Get follows the operation.  missingOK keeps polling a resource that is not
// found yet, as after a create.
func waitReady(ctx context.Context, o *Options, s *session, t *resourceType, name string, missingOK bool) (proto.Message, error) {
	ticker := time.NewTicker(o.PollInterval)
	defer ticker.Stop()
	state := "NOT FOUND"
	for {
		m, err := t.get(ctx, s.clients, name)
		switch {
		case err == nil:
			var ph phase
			state, ph = t.phase(m)
			switch ph {
			case phaseReady:
				return m, nil
			case phaseFailed:
				return nil, failedError(name, state, conditionsOf(m))
			}
		case isNotFound(err) && missingOK:
		case ctx.Err() != nil:
		default:
			return nil, apiError(err)
		}
		select {
		case <-ctx.Done():
			return nil, errors.Format("timed out waiting for %s to be ready: state %s", name, state)
		case <-ticker.C:
		}
	}
}

// waitDeleted polls a resource until it is not found.
func waitDeleted(ctx context.Context, o *Options, s *session, t *resourceType, name string) error {
	ticker := time.NewTicker(o.PollInterval)
	defer ticker.Stop()
	for {
		_, err := t.get(ctx, s.clients, name)
		switch {
		case isNotFound(err):
			return nil
		case err == nil, ctx.Err() != nil:
		default:
			return apiError(err)
		}
		select {
		case <-ctx.Done():
			return errors.Format("timed out waiting for %s to be deleted", name)
		case <-ticker.C:
		}
	}
}

func failedError(name, state string, conds []*apiv1.Condition) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s is %s", name, state)
	for _, c := range conds {
		if c.GetStatus() == apiv1.Condition_STATUS_TRUE && c.GetType() == "Ready" {
			continue
		}
		fmt.Fprintf(&b, "; %s %s", c.GetType(), strings.TrimPrefix(c.GetStatus().String(), "STATUS_"))
		if c.GetReason() != "" {
			fmt.Fprintf(&b, " (%s)", c.GetReason())
		}
		if c.GetMessage() != "" {
			fmt.Fprintf(&b, ": %s", c.GetMessage())
		}
	}
	return errors.New(b.String())
}

func newDeleteCmd(o *Options) *cobra.Command {
	var wait bool
	var timeout time.Duration
	cmd := command.New("delete")
	cmd.Use = "delete TYPE NAME..."
	cmd.Short = "delete resources"
	cmd.Long = "delete deletes each named resource.\n" + typesHelp
	cmd.Args = cobra.MinimumNArgs(1)
	cmd.Flags().BoolVar(&wait, "wait", false, "wait until each resource is gone")
	cmd.Flags().DurationVar(&timeout, "timeout", 15*time.Minute, "how long --wait waits")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		ctx := c.Context()
		s, err := o.session(ctx)
		if err != nil {
			return err
		}
		_, refs, err := s.resolveRefs(args)
		if err != nil {
			return err
		}
		if len(refs) == 0 {
			return errors.New("name a resource to delete")
		}
		for _, r := range refs {
			if r.typ.delete == nil {
				return errors.Format("%s cannot be deleted", r.typ.plural)
			}
			if err := r.typ.delete(ctx, s.clients, r.name, ""); err != nil {
				return apiError(err)
			}
			_, _ = fmt.Fprintf(o.Stdout, "%s/%s deleted\n", r.typ.singular, shortName(r.name))
		}
		if !wait {
			return nil
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		for _, r := range refs {
			if err := waitDeleted(ctx, o, s, r.typ, r.name); err != nil {
				return err
			}
		}
		return nil
	}
	return cmd
}

func newApplyCmd(o *Options) *cobra.Command {
	var file string
	var wait, strictEtag bool
	var timeout time.Duration
	cmd := command.New("apply")
	cmd.Use = "apply -f FILE"
	cmd.Short = "create or update resources from a file"
	cmd.Long = "apply reads each resource of a YAML, JSON or CUE file in the form get -o yaml\n" +
		"prints, gets it, and creates it when it is not found.  Otherwise it updates the\n" +
		"fields the file sets that differ, with an update mask and the server's etag,\n" +
		"or the file's etag with --strict-etag.  A field the file leaves out keeps its\n" +
		"value on the server: removing a field from the file does not clear it."
	cmd.Flags().StringVarP(&file, "filename", "f", "", "file of resources, - for stdin")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait until each resource is ready")
	cmd.Flags().BoolVar(&strictEtag, "strict-etag", false, "update with the file's etag, failing if the resource changed since")
	cmd.Flags().DurationVar(&timeout, "timeout", 15*time.Minute, "how long --wait waits")
	cmd.RunE = func(c *cobra.Command, _ []string) error {
		if file == "" {
			return errors.New("apply needs -f FILE")
		}
		ctx := c.Context()
		s, err := o.session(ctx)
		if err != nil {
			return err
		}
		docs, err := readDocuments(file, o.Stdin)
		if err != nil {
			return err
		}
		for _, d := range docs {
			if err := checkProject(o, d); err != nil {
				return err
			}
			result, err := apply(ctx, s, d, strictEtag)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(o.Stdout, "%s/%s %s\n", d.typ.singular, d.id, result)
		}
		if wait {
			return waitAll(ctx, o, s, docs, timeout)
		}
		return nil
	}
	return cmd
}

// checkProject refuses a resource of a file outside the project -p names.
func checkProject(o *Options, d *document) error {
	if o.Project != "" && d.typ.inProject && d.project != o.Project {
		return errors.Format("%s is not in project %s", nameOf(d.msg), o.Project)
	}
	return nil
}

// apply creates or updates one resource and says which it did.  The update
// carries the server's etag, or the file's with strictEtag, so a change made
// since the file was written fails rather than being overwritten.
func apply(ctx context.Context, s *session, d *document, strictEtag bool) (string, error) {
	t := d.typ
	name := t.Name(d.project, d.id)
	live, err := t.get(ctx, s.clients, name)
	if isNotFound(err) {
		if t.create == nil {
			return "", errors.Format("%s cannot be created", t.plural)
		}
		clearOutputOnly(d.msg)
		if err := t.create(ctx, s.clients, t.Parent(d.project), d.id, d.msg); err != nil {
			return "", apiError(err)
		}
		return "created", nil
	}
	if err != nil {
		return "", apiError(err)
	}
	paths, immutable := changedFields(d.msg, live)
	if len(immutable) > 0 {
		return "", errors.Format("%s: cannot change immutable fields %s: delete it and apply again", name, strings.Join(immutable, ", "))
	}
	if len(paths) == 0 {
		return "unchanged", nil
	}
	if t.update == nil {
		return "", errors.Format("%s: %s cannot be updated, the file changes %s: delete it and apply again", name, t.plural, strings.Join(paths, ", "))
	}
	etag := etagOf(live)
	if strictEtag {
		if etag = etagOf(d.msg); etag == "" {
			return "", errors.Format("%s: --strict-etag needs the file to set etag", name)
		}
	}
	clearOutputOnly(d.msg)
	r := d.msg.ProtoReflect()
	r.Set(r.Descriptor().Fields().ByName("etag"), protoreflect.ValueOfString(etag))
	if err := t.update(ctx, s.clients, d.msg, paths); err != nil {
		return "", apiError(err)
	}
	return "configured", nil
}

func newWaitCmd(o *Options) *cobra.Command {
	var forCond string
	var timeout time.Duration
	cmd := command.New("wait")
	cmd.Use = "wait TYPE/NAME... --for=ready|delete"
	cmd.Short = "wait until resources are ready or deleted"
	cmd.Long = "wait polls each resource until its state is ready, or until it is gone with\n" +
		"--for=delete.  It fails at once when a resource fails, with its conditions.\n" +
		"A sleeping stack counts as ready."
	cmd.Args = cobra.MinimumNArgs(1)
	cmd.Flags().StringVar(&forCond, "for", "ready", "condition to wait for: ready or delete")
	cmd.Flags().DurationVar(&timeout, "timeout", 15*time.Minute, "how long to wait")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		ctx := c.Context()
		s, err := o.session(ctx)
		if err != nil {
			return err
		}
		_, refs, err := s.resolveRefs(args)
		if err != nil {
			return err
		}
		if len(refs) == 0 {
			return errors.New("name a resource to wait for")
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		for _, r := range refs {
			switch strings.ToLower(forCond) {
			case "ready", "condition=ready":
				m, err := waitReady(ctx, o, s, r.typ, r.name, false)
				if err != nil {
					return err
				}
				printReady(o, r.typ, m)
			case "delete":
				if err := waitDeleted(ctx, o, s, r.typ, r.name); err != nil {
					return err
				}
				_, _ = fmt.Fprintf(o.Stdout, "%s/%s deleted\n", r.typ.singular, shortName(r.name))
			default:
				return errors.Format("--for=%s: want ready or delete", forCond)
			}
		}
		return nil
	}
	return cmd
}

func newLogsCmd(o *Options) *cobra.Command {
	var container string
	var follow bool
	var tail int32
	cmd := command.New("logs")
	cmd.Use = "logs (stack|layer)/NAME"
	cmd.Short = "print the logs of a stack's or a layer's containers"
	cmd.Long = "logs prints the logs of every container of a stack or a layer, each line\n" +
		"prefixed with its container, or of one container with -c."
	cmd.Args = cobra.RangeArgs(1, 2)
	cmd.Flags().StringVarP(&container, "container", "c", "", "print the logs of this container only")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "follow the logs")
	cmd.Flags().Int32Var(&tail, "tail", 0, "lines of recent logs to print, 0 for all")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		ctx := c.Context()
		s, err := o.session(ctx)
		if err != nil {
			return err
		}
		_, refs, err := s.resolveRefs(args)
		if err != nil {
			return err
		}
		if len(refs) != 1 {
			return errors.New("name one stack or layer")
		}
		r := refs[0]
		if r.typ.logs == nil {
			return errors.Format("%s have no logs: name a stack or a layer", r.typ.plural)
		}
		err = r.typ.logs(ctx, s.clients, r.name, container, follow, tail, func(e *apiv1.LogEntry) error {
			text := strings.TrimSuffix(e.GetText(), "\n")
			if container == "" {
				_, err := fmt.Fprintf(o.Stdout, "[%s] %s\n", e.GetContainer(), text)
				return errors.Wrap(err)
			}
			_, err := fmt.Fprintln(o.Stdout, text)
			return errors.Wrap(err)
		})
		return apiError(err)
	}
	return cmd
}
