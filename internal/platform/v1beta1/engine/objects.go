package engine

import (
	"context"
	"path"
	"strings"

	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/modcheck"
)

// checkObjects fails when two components have the same Kubernetes object
// (Config.UniqueObjects, modules.md M8).  The objects are known only once the
// tasks ran, so it compares the held artifacts, before any is written.
func checkObjects(ctx context.Context, units []*unit) error {
	var files []modcheck.File
	for _, u := range units {
		files = append(files, u.objectFiles()...)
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
	return nil
}

// objectFiles returns the files that the unit holds.
func (u *unit) objectFiles() []modcheck.File {
	var files []modcheck.File
	add := func(p string, data []byte) {
		files = append(files, modcheck.File{Component: u.key, Name: u.name(), Path: p, Data: data})
	}
	if u.taskSet == nil {
		for p, data := range u.held {
			add(p, data)
		}
		return files
	}
	for _, a := range u.taskSet.Held() {
		for rel, data := range a.Files {
			add(path.Join(a.Path, rel), data)
		}
	}
	return files
}
