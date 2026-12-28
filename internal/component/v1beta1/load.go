package v1beta1

import (
	"fmt"
	"log/slog"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/modcheck"
	"github.com/holos-run/holos/internal/util"
)

// BuildValue loads and evaluates the cue instance at leaf, relative to the
// cue module at root, with tags and tag variables, and returns its root
// value.  Each call has its own cue.Context and takes no lock, so callers may
// run it in concurrent goroutines (rendering.md R9).  It is the loader under
// the v1beta1 case of the platform switch; the v1alpha5 and v1alpha6 loaders
// and their cueMutex locks are left as they are (rendering-migration.md).
func BuildValue(root, leaf string, tags []string, tagVars map[string]load.TagVar) (cue.Value, error) {
	cfg := &load.Config{
		Dir:        root,
		ModuleRoot: root,
		Tags:       tags,
		TagVars:    tagVars,
	}
	cleanup, err := modcheck.UseSum(cfg)
	if err != nil {
		return cue.Value{}, errors.Wrap(err)
	}
	defer cleanup()
	ctxt := cuecontext.New()
	bis := load.Instances([]string{util.DotSlash(leaf)}, cfg)
	values, err := ctxt.BuildInstances(bis)
	if err != nil {
		return cue.Value{}, errors.Wrap(err)
	}
	return values[0], nil
}

// HolosValue returns the holos field of the root value v.  A component that
// has no holos field is deprecated usage: HolosValue warns naming leaf and
// returns v itself, as the loaders of holos render component do.
func HolosValue(v cue.Value, leaf string) (cue.Value, error) {
	holos := v.LookupPath(cue.ParsePath("holos"))
	if err := holos.Err(); err != nil {
		if strings.HasPrefix(err.Error(), "field not found") {
			slog.Warn(fmt.Sprintf("%s: deprecated usage: nest output under holos: %s", err, util.DotSlash(leaf)), "err", err)
			return v, nil
		}
		return holos, err
	}
	return holos, nil
}
