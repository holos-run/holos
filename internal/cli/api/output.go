package api

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/holos-run/api/gen/holos/api/v1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"sigs.k8s.io/yaml"
)

// now is the clock of age, replaced in tests.
var now = time.Now

// shortName returns the last segment of a resource name.
func shortName(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[i+1:]
	}
	return name
}

func shortNames(names []string) string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, shortName(n))
	}
	return strings.Join(out, ",")
}

func age(ts *timestamppb.Timestamp) string {
	if ts == nil {
		return ""
	}
	return holos.RoundDuration(now().Sub(ts.AsTime()))
}

var marshalOptions = protojson.MarshalOptions{Indent: "  "}

func toJSON(m proto.Message) ([]byte, error) {
	data, err := marshalOptions.Marshal(m)
	return data, errors.Wrap(err)
}

func toYAML(m proto.Message) ([]byte, error) {
	data, err := toJSON(m)
	if err != nil {
		return nil, err
	}
	out, err := yaml.JSONToYAML(data)
	return out, errors.Wrap(err)
}

// printItems writes items in format: yaml, json, name, wide or the table when
// format is empty.  list is true when the user asked for a collection, so json
// prints an array and yaml a stream of documents.
func printItems(w io.Writer, t *resourceType, format string, items []proto.Message, list bool) error {
	switch format {
	case "", "wide":
		return printTable(w, t, items, format == "wide")
	case "name":
		for _, m := range items {
			if _, err := fmt.Fprintf(w, "%s/%s\n", t.singular, shortName(nameOf(m))); err != nil {
				return errors.Wrap(err)
			}
		}
		return nil
	case "yaml":
		for i, m := range items {
			data, err := toYAML(m)
			if err != nil {
				return err
			}
			if i > 0 {
				if _, err := io.WriteString(w, "---\n"); err != nil {
					return errors.Wrap(err)
				}
			}
			if _, err := w.Write(data); err != nil {
				return errors.Wrap(err)
			}
		}
		return nil
	case "json":
		if !list && len(items) == 1 {
			data, err := toJSON(items[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(w, "%s\n", data)
			return errors.Wrap(err)
		}
		raw := make([]json.RawMessage, 0, len(items))
		for _, m := range items {
			data, err := protojson.Marshal(m)
			if err != nil {
				return errors.Wrap(err)
			}
			raw = append(raw, data)
		}
		data, err := json.MarshalIndent(raw, "", "  ")
		if err != nil {
			return errors.Wrap(err)
		}
		_, err = fmt.Fprintf(w, "%s\n", data)
		return errors.Wrap(err)
	}
	return errors.Format("invalid output format %q: must be yaml, json, name or wide", format)
}

func printTable(w io.Writer, t *resourceType, items []proto.Message, wide bool) error {
	tw := tabwriter.NewWriter(w, 0, 8, 3, ' ', 0)
	cols := t.columns
	if wide {
		cols = append(slices.Clone(cols), t.wideColumns...)
	}
	_, _ = fmt.Fprintln(tw, strings.Join(cols, "\t"))
	for _, m := range items {
		_, _ = fmt.Fprintln(tw, strings.Join(t.row(m, wide), "\t"))
	}
	return errors.Wrap(tw.Flush())
}

// nameOf returns the name field of a resource.
func nameOf(m proto.Message) string {
	fd := m.ProtoReflect().Descriptor().Fields().ByName("name")
	if fd == nil {
		return ""
	}
	return m.ProtoReflect().Get(fd).String()
}

// etagOf returns the etag field of a resource.
func etagOf(m proto.Message) string {
	fd := m.ProtoReflect().Descriptor().Fields().ByName("etag")
	if fd == nil {
		return ""
	}
	return m.ProtoReflect().Get(fd).String()
}

// conditionsOf returns the conditions field of a resource.
func conditionsOf(m proto.Message) []*apiv1.Condition {
	if c, ok := m.(interface{ GetConditions() []*apiv1.Condition }); ok {
		return c.GetConditions()
	}
	return nil
}

// describe writes a resource for a person: its fields as YAML, then its
// conditions as a table.
func describe(w io.Writer, m proto.Message) error {
	data, err := protojson.Marshal(m)
	if err != nil {
		return errors.Wrap(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		return errors.Wrap(err)
	}
	delete(fields, "conditions")
	out, err := yaml.Marshal(fields)
	if err != nil {
		return errors.Wrap(err)
	}
	if _, err := w.Write(out); err != nil {
		return errors.Wrap(err)
	}
	conds := conditionsOf(m)
	if len(conds) == 0 {
		return nil
	}
	_, _ = fmt.Fprintln(w, "conditions:")
	tw := tabwriter.NewWriter(w, 0, 8, 3, ' ', 0)
	_, _ = fmt.Fprintln(tw, "  TYPE\tSTATUS\tREASON\tAGE\tMESSAGE")
	for _, c := range conds {
		_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", c.GetType(),
			strings.TrimPrefix(c.GetStatus().String(), "STATUS_"),
			c.GetReason(), age(c.GetLastTransitionTime()), c.GetMessage())
	}
	return errors.Wrap(tw.Flush())
}

// apiError returns err with the code, the message and the ErrorInfo reason and
// metadata the server gave, so a person sees why a call was refused.
func apiError(err error) error {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s", ce.Code(), ce.Message())
	for _, d := range ce.Details() {
		v, derr := d.Value()
		if derr != nil {
			continue
		}
		info, ok := v.(*errdetails.ErrorInfo)
		if !ok {
			continue
		}
		fmt.Fprintf(&b, " (reason %s", info.GetReason())
		if info.GetDomain() != "" {
			fmt.Fprintf(&b, ", domain %s", info.GetDomain())
		}
		keys := make([]string, 0, len(info.GetMetadata()))
		for k := range info.GetMetadata() {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, ", %s=%s", k, info.GetMetadata()[k])
		}
		b.WriteString(")")
	}
	return errors.New(b.String())
}

// isNotFound is true when err is a Connect NotFound.
func isNotFound(err error) bool {
	return connect.CodeOf(err) == connect.CodeNotFound
}
