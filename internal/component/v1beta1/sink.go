package v1beta1

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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

// artifact writes the single input from the artifact store to the final
// artifact path relative to the write-to directory (schema.md D2).  The write
// is atomic (rendering.md R8): a file by rename(2), a directory by the
// .holos-new and .holos-old sequence of [writeDirAtomic].  A reader never sees
// a partly written artifact, and a re-render never leaves stale files from a
// previous render under a directory artifact.
func (t *taskRunner) artifact(ctx context.Context) error {
	input := string(t.task.Inputs[0])
	dest := filepath.Join(t.opts.AbsWriteTo(), SinkPath(t.task))

	if data, ok := t.opts.Store.Get(input); ok {
		if err := writeFileAtomic(dest, data); err != nil {
			return errors.Wrap(err)
		}
	} else if err := t.artifactDir(input, dest); err != nil {
		return errors.Wrap(err)
	}

	logger.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("wrote %s", dest))
	if t.env.OnWrite != nil {
		t.env.OnWrite(dest)
	}
	return nil
}

// artifactDir writes the store paths under the directory input to dest.
func (t *taskRunner) artifactDir(input, dest string) error {
	store, ok := t.opts.Store.(keyer)
	if !ok {
		return errors.Format("could not list directory input %s: store does not list its paths", input)
	}
	prefix := input + "/"
	files := make(map[string][]byte)
	for _, key := range store.Keys() {
		if rel, ok := strings.CutPrefix(key, prefix); ok {
			files[rel], _ = t.opts.Store.Get(key)
		}
	}
	if len(files) == 0 {
		if SinkPath(t.task) != input {
			return errors.Format("missing input %s", input)
		}
		// An empty directory input written in place leaves nothing, as it
		// did before the write was atomic.
		return errors.Wrap(os.RemoveAll(dest))
	}
	return writeDirAtomic(dest, files)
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
