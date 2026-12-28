package engine

import (
	"context"
	"path"
	"path/filepath"
	"strings"

	core "github.com/holos-run/holos/api/core/v1beta1"
	v1beta1 "github.com/holos-run/holos/internal/component/v1beta1"
	"github.com/holos-run/holos/internal/dag"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/modcheck"
)

// This file refuses a platform in which two components have the same
// Kubernetes object (Config.UniqueObjects, modules.md M8).  The objects are
// known only once the tasks ran, so each sink and opaque node hands over what
// it would write ([engine.hold]), and nothing is written until the objects
// were compared ([engine.writeHeld]).

// heldWrite is the write of one artifact, held until the objects of all
// components were compared.
type heldWrite struct {
	// name is the canonical task ID of a sink, or the key of an opaque node.
	name  string
	files []modcheck.File
	write func(context.Context) error
}

func (e *engine) hold(w heldWrite) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.held = append(e.held, w)
}

// holdSink returns the run of an Artifact sink that holds its write.
func (e *engine) holdSink(t *task, write dag.RunFunc) dag.RunFunc {
	return func(context.Context) error {
		files, err := sinkFiles(t.unit, t.task)
		if err != nil {
			return err
		}
		e.hold(heldWrite{name: t.id, files: files, write: write})
		return nil
	}
}

// sinkFiles returns the files that an Artifact task writes.
func sinkFiles(u *unit, task core.Task) ([]modcheck.File, error) {
	input := string(task.Inputs[0])
	dest := path.Clean(filepath.ToSlash(v1beta1.SinkPath(task)))
	if data, ok := u.opts.Store.Get(input); ok {
		return []modcheck.File{{Component: u.key, Name: u.name(), Path: dest, Data: data}}, nil
	}
	tree, err := storeTree(u.opts.Store, input)
	if err != nil {
		return nil, err
	}
	files := make([]modcheck.File, 0, len(tree))
	for rel, data := range tree {
		files = append(files, modcheck.File{Component: u.key, Name: u.name(), Path: path.Join(dest, rel), Data: data})
	}
	return files, nil
}

// writeHeld fails when two components have the same Kubernetes object, and
// otherwise writes every held artifact.
func (e *engine) writeHeld(ctx context.Context) error {
	var files []modcheck.File
	for _, w := range e.held {
		files = append(files, w.files...)
	}
	problems, skipped, err := modcheck.DuplicateObjects(files)
	if err != nil {
		return surface(err)
	}
	if len(problems) > 0 {
		return surface(errors.Format("two components have the same Kubernetes object, so nothing was written:\n  %s\nremove it from one of them, or give the components of each cluster their own output base directory", strings.Join(problems, "\n  ")))
	}
	if len(skipped) > 0 {
		logger.FromContext(ctx).WarnContext(ctx, "did not compare the objects of components that do not write to one directory with their name: "+strings.Join(skipped, ", "), "components", skipped)
	}
	for _, w := range e.held {
		if err := w.write(ctx); err != nil {
			return surface(errors.Format("could not write the artifact of %s: %w", w.name, err))
		}
	}
	return nil
}
