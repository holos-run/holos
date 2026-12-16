package api

import (
	"context"
	"strings"

	"connectrpc.com/connect"
	apiv1 "github.com/holos-run/api/gen/holos/api/v1"
	"github.com/holos-run/api/gen/holos/api/v1/apiv1connect"
	"github.com/holos-run/holos/internal/errors"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// clients holds a Connect client of each service.
type clients struct {
	orgs     apiv1connect.OrganizationServiceClient
	projects apiv1connect.ProjectServiceClient
	kinds    apiv1connect.KindServiceClient
	layers   apiv1connect.LayerServiceClient
	stacks   apiv1connect.StackServiceClient
	postgres apiv1connect.PostgresInstanceServiceClient
	valkey   apiv1connect.ValkeyInstanceServiceClient
	buckets  apiv1connect.BucketServiceClient
}

func newClients(hc connect.HTTPClient, server string, opts ...connect.ClientOption) *clients {
	return &clients{
		orgs:     apiv1connect.NewOrganizationServiceClient(hc, server, opts...),
		projects: apiv1connect.NewProjectServiceClient(hc, server, opts...),
		kinds:    apiv1connect.NewKindServiceClient(hc, server, opts...),
		layers:   apiv1connect.NewLayerServiceClient(hc, server, opts...),
		stacks:   apiv1connect.NewStackServiceClient(hc, server, opts...),
		postgres: apiv1connect.NewPostgresInstanceServiceClient(hc, server, opts...),
		valkey:   apiv1connect.NewValkeyInstanceServiceClient(hc, server, opts...),
		buckets:  apiv1connect.NewBucketServiceClient(hc, server, opts...),
	}
}

// phase is where a resource's state stands.
type phase int

const (
	phasePending phase = iota
	phaseReady
	phaseFailed
)

// logFunc receives each log entry of a stream.
type logFunc func(*apiv1.LogEntry) error

// resourceType describes one resource of the API and how to call it.  A nil
// function means the API has no such method for the type.
type resourceType struct {
	singular string
	plural   string
	// collection is the segment of the resource name, such as stacks in
	// projects/{p}/stacks/{s}.
	collection string
	// inProject is true for resources whose parent is a project.
	inProject bool

	newMessage func() proto.Message
	get        func(ctx context.Context, c *clients, name string) (proto.Message, error)
	list       func(ctx context.Context, c *clients, parent string) ([]proto.Message, error)
	create     func(ctx context.Context, c *clients, parent, id string, m proto.Message) error
	update     func(ctx context.Context, c *clients, m proto.Message, mask []string) error
	delete     func(ctx context.Context, c *clients, name, etag string) error
	logs       func(ctx context.Context, c *clients, name, container string, follow bool, tail int32, fn logFunc) error
	// phase returns the state of a resource as text and where it stands.
	phase func(m proto.Message) (string, phase)
	// columns and row make the default table; wide adds wideColumns.
	columns     []string
	wideColumns []string
	row         func(m proto.Message, wide bool) []string
}

// Name returns the full resource name of id.
func (t *resourceType) Name(project, id string) string {
	if t.inProject {
		return "projects/" + project + "/" + t.collection + "/" + id
	}
	return t.collection + "/" + id
}

// Parent returns the parent of the type's resources in project.
func (t *resourceType) Parent(project string) string {
	if t.inProject {
		return "projects/" + project
	}
	return ""
}

var resourceTypes = []*resourceType{
	organizationType,
	projectType,
	kindType,
	layerType,
	stackType,
	postgresType,
	valkeyType,
	bucketType,
}

// lookupType finds a type by its singular or plural name, case insensitive.
func lookupType(name string) (*resourceType, error) {
	for _, t := range resourceTypes {
		if strings.EqualFold(name, t.singular) || strings.EqualFold(name, t.plural) {
			return t, nil
		}
	}
	names := make([]string, 0, len(resourceTypes))
	for _, t := range resourceTypes {
		names = append(names, t.plural)
	}
	return nil, errors.Format("unknown resource type %q: must be one of %s", name, strings.Join(names, ", "))
}

// typeOfName returns the type of a full resource name and its id and project.
func typeOfName(name string) (t *resourceType, project, id string, err error) {
	parts := strings.Split(name, "/")
	switch {
	case len(parts) == 2:
		for _, t := range resourceTypes {
			if !t.inProject && t.collection == parts[0] {
				return t, "", parts[1], nil
			}
		}
	case len(parts) == 4 && parts[0] == "projects":
		for _, t := range resourceTypes {
			if t.inProject && t.collection == parts[2] {
				return t, parts[1], parts[3], nil
			}
		}
	}
	return nil, "", "", errors.Format("invalid resource name %q", name)
}

func mask(paths []string) *fieldmaskpb.FieldMask {
	return &fieldmaskpb.FieldMask{Paths: paths}
}

// collect turns a typed slice into messages.
func collect[T proto.Message](items []T) []proto.Message {
	out := make([]proto.Message, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func stateName(s interface{ String() string }) string {
	return strings.TrimPrefix(s.String(), "STATE_")
}

// dataPhase maps the state of a data service, which share one enum shape.
func dataPhase(name string) phase {
	switch name {
	case "READY":
		return phaseReady
	case "FAILED":
		return phaseFailed
	}
	return phasePending
}

var organizationType = &resourceType{
	singular:   "organization",
	plural:     "organizations",
	collection: "organizations",
	newMessage: func() proto.Message { return &apiv1.Organization{} },
	get: func(ctx context.Context, c *clients, name string) (proto.Message, error) {
		resp, err := c.orgs.GetOrganization(ctx, connect.NewRequest(&apiv1.GetOrganizationRequest{Name: name}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	},
	list: func(ctx context.Context, c *clients, _ string) ([]proto.Message, error) {
		var out []proto.Message
		req := &apiv1.ListOrganizationsRequest{}
		for {
			resp, err := c.orgs.ListOrganizations(ctx, connect.NewRequest(req))
			if err != nil {
				return nil, err
			}
			out = append(out, collect(resp.Msg.GetOrganizations())...)
			if req.PageToken = resp.Msg.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	},
	create: func(ctx context.Context, c *clients, _, id string, m proto.Message) error {
		_, err := c.orgs.CreateOrganization(ctx, connect.NewRequest(&apiv1.CreateOrganizationRequest{
			Organization: m.(*apiv1.Organization), OrganizationId: id,
		}))
		return err
	},
	delete: func(ctx context.Context, c *clients, name, etag string) error {
		_, err := c.orgs.DeleteOrganization(ctx, connect.NewRequest(&apiv1.DeleteOrganizationRequest{Name: name, Etag: etag}))
		return err
	},
	phase:   func(proto.Message) (string, phase) { return "", phaseReady },
	columns: []string{"NAME", "DISPLAY NAME", "AGE"},
	row: func(m proto.Message, _ bool) []string {
		o := m.(*apiv1.Organization)
		return []string{shortName(o.GetName()), o.GetDisplayName(), age(o.GetCreateTime())}
	},
}

var projectType = &resourceType{
	singular:   "project",
	plural:     "projects",
	collection: "projects",
	newMessage: func() proto.Message { return &apiv1.Project{} },
	get: func(ctx context.Context, c *clients, name string) (proto.Message, error) {
		resp, err := c.projects.GetProject(ctx, connect.NewRequest(&apiv1.GetProjectRequest{Name: name}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	},
	list: func(ctx context.Context, c *clients, _ string) ([]proto.Message, error) {
		var out []proto.Message
		req := &apiv1.ListProjectsRequest{}
		for {
			resp, err := c.projects.ListProjects(ctx, connect.NewRequest(req))
			if err != nil {
				return nil, err
			}
			out = append(out, collect(resp.Msg.GetProjects())...)
			if req.PageToken = resp.Msg.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	},
	update: func(ctx context.Context, c *clients, m proto.Message, paths []string) error {
		_, err := c.projects.UpdateProject(ctx, connect.NewRequest(&apiv1.UpdateProjectRequest{
			Project: m.(*apiv1.Project), UpdateMask: mask(paths),
		}))
		return err
	},
	phase:   func(proto.Message) (string, phase) { return "", phaseReady },
	columns: []string{"NAME", "DISPLAY NAME", "ORGANIZATION", "AGE"},
	row: func(m proto.Message, _ bool) []string {
		p := m.(*apiv1.Project)
		return []string{shortName(p.GetName()), p.GetDisplayName(), shortName(p.GetParent()), age(p.GetCreateTime())}
	},
}

var kindType = &resourceType{
	singular:   "kind",
	plural:     "kinds",
	collection: "kinds",
	inProject:  true,
	newMessage: func() proto.Message { return &apiv1.Kind{} },
	get: func(ctx context.Context, c *clients, name string) (proto.Message, error) {
		resp, err := c.kinds.GetKind(ctx, connect.NewRequest(&apiv1.GetKindRequest{Name: name}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	},
	list: func(ctx context.Context, c *clients, parent string) ([]proto.Message, error) {
		var out []proto.Message
		req := &apiv1.ListKindsRequest{Parent: parent}
		for {
			resp, err := c.kinds.ListKinds(ctx, connect.NewRequest(req))
			if err != nil {
				return nil, err
			}
			out = append(out, collect(resp.Msg.GetKinds())...)
			if req.PageToken = resp.Msg.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	},
	phase:       func(proto.Message) (string, phase) { return "", phaseReady },
	columns:     []string{"NAME", "TYPE", "DISPLAY NAME", "AGE"},
	wideColumns: []string{"ROLE", "DESCRIPTION"},
	row: func(m proto.Message, wide bool) []string {
		k := m.(*apiv1.Kind)
		r := []string{shortName(k.GetName()), strings.TrimPrefix(k.GetType().String(), "TYPE_"), k.GetDisplayName(), age(k.GetCreateTime())}
		if wide {
			r = append(r, k.GetRole(), k.GetDescription())
		}
		return r
	},
}

var layerType = &resourceType{
	singular:   "layer",
	plural:     "layers",
	collection: "layers",
	inProject:  true,
	newMessage: func() proto.Message { return &apiv1.Layer{} },
	get: func(ctx context.Context, c *clients, name string) (proto.Message, error) {
		resp, err := c.layers.GetLayer(ctx, connect.NewRequest(&apiv1.GetLayerRequest{Name: name}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	},
	list: func(ctx context.Context, c *clients, parent string) ([]proto.Message, error) {
		var out []proto.Message
		req := &apiv1.ListLayersRequest{Parent: parent}
		for {
			resp, err := c.layers.ListLayers(ctx, connect.NewRequest(req))
			if err != nil {
				return nil, err
			}
			out = append(out, collect(resp.Msg.GetLayers())...)
			if req.PageToken = resp.Msg.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	},
	create: func(ctx context.Context, c *clients, parent, id string, m proto.Message) error {
		_, err := c.layers.CreateLayer(ctx, connect.NewRequest(&apiv1.CreateLayerRequest{
			Parent: parent, LayerId: id, Layer: m.(*apiv1.Layer),
		}))
		return err
	},
	delete: func(ctx context.Context, c *clients, name, etag string) error {
		_, err := c.layers.DeleteLayer(ctx, connect.NewRequest(&apiv1.DeleteLayerRequest{Name: name, Etag: etag}))
		return err
	},
	logs: func(ctx context.Context, c *clients, name, container string, follow bool, tail int32, fn logFunc) error {
		stream, err := c.layers.StreamLayerLogs(ctx, connect.NewRequest(&apiv1.StreamLayerLogsRequest{
			Name: name, Container: container, Follow: follow, TailLines: tail,
		}))
		if err != nil {
			return err
		}
		defer func() { _ = stream.Close() }()
		for stream.Receive() {
			for _, e := range stream.Msg().GetEntries() {
				if err := fn(e); err != nil {
					return err
				}
			}
		}
		return stream.Err()
	},
	phase: func(m proto.Message) (string, phase) {
		s := stateName(m.(*apiv1.Layer).GetState())
		return s, dataPhase(s)
	},
	columns:     []string{"NAME", "KIND", "STATE", "AGE"},
	wideColumns: []string{"DEPENDS ON", "SCHEMA REVISION"},
	row: func(m proto.Message, wide bool) []string {
		l := m.(*apiv1.Layer)
		r := []string{shortName(l.GetName()), shortName(l.GetKind()), stateName(l.GetState()), age(l.GetCreateTime())}
		if wide {
			r = append(r, shortNames(l.GetDependsOn()), l.GetSchemaRevision())
		}
		return r
	},
}

var stackType = &resourceType{
	singular:   "stack",
	plural:     "stacks",
	collection: "stacks",
	inProject:  true,
	newMessage: func() proto.Message { return &apiv1.Stack{} },
	get: func(ctx context.Context, c *clients, name string) (proto.Message, error) {
		resp, err := c.stacks.GetStack(ctx, connect.NewRequest(&apiv1.GetStackRequest{Name: name}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	},
	list: func(ctx context.Context, c *clients, parent string) ([]proto.Message, error) {
		var out []proto.Message
		req := &apiv1.ListStacksRequest{Parent: parent}
		for {
			resp, err := c.stacks.ListStacks(ctx, connect.NewRequest(req))
			if err != nil {
				return nil, err
			}
			out = append(out, collect(resp.Msg.GetStacks())...)
			if req.PageToken = resp.Msg.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	},
	create: func(ctx context.Context, c *clients, parent, id string, m proto.Message) error {
		_, err := c.stacks.CreateStack(ctx, connect.NewRequest(&apiv1.CreateStackRequest{
			Parent: parent, StackId: id, Stack: m.(*apiv1.Stack),
		}))
		return err
	},
	update: func(ctx context.Context, c *clients, m proto.Message, paths []string) error {
		_, err := c.stacks.UpdateStack(ctx, connect.NewRequest(&apiv1.UpdateStackRequest{
			Stack: m.(*apiv1.Stack), UpdateMask: mask(paths),
		}))
		return err
	},
	delete: func(ctx context.Context, c *clients, name, etag string) error {
		_, err := c.stacks.DeleteStack(ctx, connect.NewRequest(&apiv1.DeleteStackRequest{Name: name, Etag: etag}))
		return err
	},
	logs: func(ctx context.Context, c *clients, name, container string, follow bool, tail int32, fn logFunc) error {
		stream, err := c.stacks.StreamStackLogs(ctx, connect.NewRequest(&apiv1.StreamStackLogsRequest{
			Name: name, Container: container, Follow: follow, TailLines: tail,
		}))
		if err != nil {
			return err
		}
		defer func() { _ = stream.Close() }()
		for stream.Receive() {
			for _, e := range stream.Msg().GetEntries() {
				if err := fn(e); err != nil {
					return err
				}
			}
		}
		return stream.Err()
	},
	phase: func(m proto.Message) (string, phase) {
		s := stateName(m.(*apiv1.Stack).GetState())
		switch s {
		// A sleeping stack is ready: it wakes on its next request.
		case "READY", "SLEEPING":
			return s, phaseReady
		case "FAILED":
			return s, phaseFailed
		}
		return s, phasePending
	},
	columns:     []string{"NAME", "KIND", "STATE", "URI", "AGE"},
	wideColumns: []string{"LAYERS", "IMAGE"},
	row: func(m proto.Message, wide bool) []string {
		s := m.(*apiv1.Stack)
		r := []string{shortName(s.GetName()), shortName(s.GetKind()), stateName(s.GetState()), s.GetUri(), age(s.GetCreateTime())}
		if wide {
			r = append(r, shortNames(s.GetLayers()), s.GetImage())
		}
		return r
	},
}

var postgresType = &resourceType{
	singular:   "postgresInstance",
	plural:     "postgresInstances",
	collection: "postgresInstances",
	inProject:  true,
	newMessage: func() proto.Message { return &apiv1.PostgresInstance{} },
	get: func(ctx context.Context, c *clients, name string) (proto.Message, error) {
		resp, err := c.postgres.GetPostgresInstance(ctx, connect.NewRequest(&apiv1.GetPostgresInstanceRequest{Name: name}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	},
	list: func(ctx context.Context, c *clients, parent string) ([]proto.Message, error) {
		var out []proto.Message
		req := &apiv1.ListPostgresInstancesRequest{Parent: parent}
		for {
			resp, err := c.postgres.ListPostgresInstances(ctx, connect.NewRequest(req))
			if err != nil {
				return nil, err
			}
			out = append(out, collect(resp.Msg.GetPostgresInstances())...)
			if req.PageToken = resp.Msg.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	},
	create: func(ctx context.Context, c *clients, parent, id string, m proto.Message) error {
		_, err := c.postgres.CreatePostgresInstance(ctx, connect.NewRequest(&apiv1.CreatePostgresInstanceRequest{
			Parent: parent, PostgresInstanceId: id, PostgresInstance: m.(*apiv1.PostgresInstance),
		}))
		return err
	},
	delete: func(ctx context.Context, c *clients, name, etag string) error {
		_, err := c.postgres.DeletePostgresInstance(ctx, connect.NewRequest(&apiv1.DeletePostgresInstanceRequest{Name: name, Etag: etag}))
		return err
	},
	phase: func(m proto.Message) (string, phase) {
		s := stateName(m.(*apiv1.PostgresInstance).GetState())
		return s, dataPhase(s)
	},
	columns:     []string{"NAME", "STATE", "LAYER", "AGE"},
	wideColumns: []string{"VERSION", "ENDPOINT"},
	row: func(m proto.Message, wide bool) []string {
		p := m.(*apiv1.PostgresInstance)
		r := []string{shortName(p.GetName()), stateName(p.GetState()), shortName(p.GetLayer()), age(p.GetCreateTime())}
		if wide {
			r = append(r, p.GetVersion(), p.GetEndpoint())
		}
		return r
	},
}

var valkeyType = &resourceType{
	singular:   "valkeyInstance",
	plural:     "valkeyInstances",
	collection: "valkeyInstances",
	inProject:  true,
	newMessage: func() proto.Message { return &apiv1.ValkeyInstance{} },
	get: func(ctx context.Context, c *clients, name string) (proto.Message, error) {
		resp, err := c.valkey.GetValkeyInstance(ctx, connect.NewRequest(&apiv1.GetValkeyInstanceRequest{Name: name}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	},
	list: func(ctx context.Context, c *clients, parent string) ([]proto.Message, error) {
		var out []proto.Message
		req := &apiv1.ListValkeyInstancesRequest{Parent: parent}
		for {
			resp, err := c.valkey.ListValkeyInstances(ctx, connect.NewRequest(req))
			if err != nil {
				return nil, err
			}
			out = append(out, collect(resp.Msg.GetValkeyInstances())...)
			if req.PageToken = resp.Msg.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	},
	create: func(ctx context.Context, c *clients, parent, id string, m proto.Message) error {
		_, err := c.valkey.CreateValkeyInstance(ctx, connect.NewRequest(&apiv1.CreateValkeyInstanceRequest{
			Parent: parent, ValkeyInstanceId: id, ValkeyInstance: m.(*apiv1.ValkeyInstance),
		}))
		return err
	},
	delete: func(ctx context.Context, c *clients, name, etag string) error {
		_, err := c.valkey.DeleteValkeyInstance(ctx, connect.NewRequest(&apiv1.DeleteValkeyInstanceRequest{Name: name, Etag: etag}))
		return err
	},
	phase: func(m proto.Message) (string, phase) {
		s := stateName(m.(*apiv1.ValkeyInstance).GetState())
		return s, dataPhase(s)
	},
	columns:     []string{"NAME", "STATE", "LAYER", "AGE"},
	wideColumns: []string{"VERSION", "ENDPOINT"},
	row: func(m proto.Message, wide bool) []string {
		v := m.(*apiv1.ValkeyInstance)
		r := []string{shortName(v.GetName()), stateName(v.GetState()), shortName(v.GetLayer()), age(v.GetCreateTime())}
		if wide {
			r = append(r, v.GetVersion(), v.GetEndpoint())
		}
		return r
	},
}

var bucketType = &resourceType{
	singular:   "bucket",
	plural:     "buckets",
	collection: "buckets",
	inProject:  true,
	newMessage: func() proto.Message { return &apiv1.Bucket{} },
	get: func(ctx context.Context, c *clients, name string) (proto.Message, error) {
		resp, err := c.buckets.GetBucket(ctx, connect.NewRequest(&apiv1.GetBucketRequest{Name: name}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	},
	list: func(ctx context.Context, c *clients, parent string) ([]proto.Message, error) {
		var out []proto.Message
		req := &apiv1.ListBucketsRequest{Parent: parent}
		for {
			resp, err := c.buckets.ListBuckets(ctx, connect.NewRequest(req))
			if err != nil {
				return nil, err
			}
			out = append(out, collect(resp.Msg.GetBuckets())...)
			if req.PageToken = resp.Msg.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	},
	create: func(ctx context.Context, c *clients, parent, id string, m proto.Message) error {
		_, err := c.buckets.CreateBucket(ctx, connect.NewRequest(&apiv1.CreateBucketRequest{
			Parent: parent, BucketId: id, Bucket: m.(*apiv1.Bucket),
		}))
		return err
	},
	delete: func(ctx context.Context, c *clients, name, etag string) error {
		_, err := c.buckets.DeleteBucket(ctx, connect.NewRequest(&apiv1.DeleteBucketRequest{Name: name, Etag: etag}))
		return err
	},
	phase: func(m proto.Message) (string, phase) {
		s := stateName(m.(*apiv1.Bucket).GetState())
		return s, dataPhase(s)
	},
	columns:     []string{"NAME", "STATE", "LAYER", "AGE"},
	wideColumns: []string{"STORE BUCKET", "ENDPOINT"},
	row: func(m proto.Message, wide bool) []string {
		b := m.(*apiv1.Bucket)
		r := []string{shortName(b.GetName()), stateName(b.GetState()), shortName(b.GetLayer()), age(b.GetCreateTime())}
		if wide {
			r = append(r, b.GetStoreBucket(), b.GetEndpoint())
		}
		return r
	},
}
