package v1beta1

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/logger"
)

// The well-known suffixes of the atomic write of rendering.md R8.
const (
	// NewSuffix names the path an artifact is materialized at before it is
	// renamed into place.
	NewSuffix = ".holos-new"
	// OldSuffix names the path a directory artifact's previous tree is moved
	// to while the new tree is renamed into place.
	OldSuffix = ".holos-old"
)

// keyer is the part of [artifact.MapStore] that lists every store path.
type keyer interface {
	Keys() []string
}

// HeldArtifact is the final artifact of one Artifact task (schema.md D2), held
// in memory until every task of the render succeeded (rendering.md R8).
type HeldArtifact struct {
	// Task is the name of the Artifact task.
	Task string
	// Path is the final path, clean, slash-separated and relative to the
	// write-to directory.
	Path string
	// Type and Format are those of the Artifact config of the task.
	Type, Format string
	// IsDir is true for a directory artifact.
	IsDir bool
	// Files holds the content of each file by its slash-separated path
	// relative to Path, "" for a file artifact.  The bytes are those of the
	// artifact store: replace a value, do not modify it.
	Files map[string][]byte
}

// write writes the artifact to the absolute path dest.  The write is atomic
// (rendering.md R8): a file by rename(2), a directory by the .holos-new and
// .holos-old sequence of [writeDirAtomic].  A reader never sees a partly
// written artifact, and a re-render never leaves stale files from a previous
// render under a directory artifact.  An empty directory removes dest.
func (a *HeldArtifact) write(dest string) error {
	switch {
	case !a.IsDir:
		return writeFileAtomic(dest, a.Files[""])
	case len(a.Files) == 0:
		return errors.Wrap(os.RemoveAll(dest))
	default:
		return writeDirAtomic(dest, a.Files)
	}
}

// Held returns the artifacts that the tasks run so far hold, sorted by path.
func (b *TaskSet) Held() []*HeldArtifact {
	b.heldMu.Lock()
	defer b.heldMu.Unlock()
	return slices.SortedFunc(slices.Values(b.held), func(x, y *HeldArtifact) int {
		return strings.Compare(x.Path, y.Path)
	})
}

// hold holds the artifact a until [TaskSet.WriteHeld].
func (b *TaskSet) hold(a *HeldArtifact) {
	b.heldMu.Lock()
	defer b.heldMu.Unlock()
	b.held = append(b.held, a)
}

// WriteHeld writes the held artifacts to the write-to directory.  Call it
// only after every task of the render succeeded.
func (b *TaskSet) WriteHeld(ctx context.Context) error {
	log := logger.FromContext(ctx)
	for _, a := range b.Held() {
		dest := filepath.Join(b.Opts.AbsWriteTo(), filepath.FromSlash(a.Path))
		if err := a.write(dest); err != nil {
			return errors.Format("could not write the artifact of task %s: %w", a.Task, err)
		}
		log.DebugContext(ctx, fmt.Sprintf("wrote %s", dest))
	}
	return nil
}

// artifact holds the single input from the artifact store as the final
// artifact of the task.  It writes nothing: see [TaskSet.WriteHeld].
func (t *taskRunner) artifact() error {
	input := string(t.task.Inputs[0])
	a := &HeldArtifact{
		Task:   t.name,
		Path:   path.Clean(filepath.ToSlash(SinkPath(t.task))),
		Type:   t.task.Artifact.Type,
		Format: t.task.Artifact.Format,
	}
	if data, ok := t.opts.Store.Get(input); ok {
		a.Files = map[string][]byte{"": data}
	} else {
		files, err := t.directory(input)
		if err != nil {
			return err
		}
		// An empty directory input written in place leaves nothing.
		if len(files) == 0 && SinkPath(t.task) != input {
			return errors.Format("missing input %s", input)
		}
		a.IsDir = true
		a.Files = files
	}
	t.hold(a)
	return nil
}

// directory returns the files of the store under the directory dir, by their
// clean paths relative to dir.
func (t *taskRunner) directory(dir string) (map[string][]byte, error) {
	store, ok := t.opts.Store.(keyer)
	if !ok {
		return nil, errors.Format("could not list directory input %s: store does not list its paths", dir)
	}
	files := make(map[string][]byte)
	for _, key := range store.Keys() {
		if rel, ok := strings.CutPrefix(key, dir+"/"); ok {
			files[path.Clean(strings.TrimLeft(rel, "/"))], _ = t.opts.Store.Get(key)
		}
	}
	return files, nil
}

// writeFileAtomic writes data to dest.  It materializes the file at
// dest.holos-new, on the same filesystem, then renames it over dest, which
// atomically replaces an existing file.
func writeFileAtomic(dest string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o777); err != nil {
		return errors.Wrap(err)
	}
	tmp := dest + NewSuffix
	if err := os.RemoveAll(tmp); err != nil {
		return errors.Wrap(err)
	}
	if err := os.WriteFile(tmp, data, 0o666); err != nil {
		return errors.Wrap(err)
	}
	// A directory left at dest by an earlier render cannot be renamed over.
	if fi, err := os.Lstat(dest); err == nil && fi.IsDir() {
		if err := os.RemoveAll(dest); err != nil {
			return errors.Wrap(err)
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return errors.Wrap(err)
	}
	return nil
}

// writeDirAtomic writes files, keyed by path relative to dest, as the
// directory dest.  POSIX has no atomic directory swap, so it uses the
// recoverable two-rename sequence of rendering.md R8: materialize the
// complete tree at dest.holos-new, rename an existing dest to
// dest.holos-old, rename dest.holos-new to dest, then delete dest.holos-old.
// At least one complete tree exists at every instant; [RecoverArtifact]
// restores the old tree after a crash between the two renames.
func writeDirAtomic(dest string, files map[string][]byte) error {
	newDir := dest + NewSuffix
	oldDir := dest + OldSuffix
	if err := os.RemoveAll(newDir); err != nil {
		return errors.Wrap(err)
	}
	for rel, data := range files {
		path := filepath.Join(newDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			return errors.Wrap(err)
		}
		if err := os.WriteFile(path, data, 0o666); err != nil {
			return errors.Wrap(err)
		}
	}
	if _, err := os.Lstat(dest); err == nil {
		// dest exists, so a leftover dest.holos-old is not the only copy.
		if err := os.RemoveAll(oldDir); err != nil {
			return errors.Wrap(err)
		}
		if err := os.Rename(dest, oldDir); err != nil {
			return errors.Wrap(err)
		}
	} else if !os.IsNotExist(err) {
		return errors.Wrap(err)
	}
	if err := os.Rename(newDir, dest); err != nil {
		return errors.Wrap(err)
	}
	return errors.Wrap(os.RemoveAll(oldDir))
}

// RecoverArtifact applies the recovery rule of rendering.md R8 to the final
// artifact path dest before a render writes it, so the last complete render
// is never destroyed: when dest is missing and dest.holos-old exists, the old
// tree is renamed back; a leftover dest.holos-new is always deleted; and
// dest.holos-old is deleted only while dest exists.
func RecoverArtifact(dest string) error {
	if err := os.RemoveAll(dest + NewSuffix); err != nil {
		return errors.Wrap(err)
	}
	oldDir := dest + OldSuffix
	if _, err := os.Lstat(oldDir); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return errors.Wrap(err)
	}
	if _, err := os.Lstat(dest); os.IsNotExist(err) {
		return errors.Wrap(os.Rename(oldDir, dest))
	} else if err != nil {
		return errors.Wrap(err)
	}
	return errors.Wrap(os.RemoveAll(oldDir))
}
