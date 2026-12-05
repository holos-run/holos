package manifest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/logger"
)

// LockTimeout is how long [Lock] waits for another holos process to release
// the write-to directory when the caller gives no timeout.
const LockTimeout = 10 * time.Minute

// lockPoll is how often [Lock] tries again while another process holds the
// lock.
const lockPoll = 100 * time.Millisecond

// DirLock is an exclusive lock on a write-to directory, held from before a
// render reads the previous manifest until it wrote the sidecar.
type DirLock struct {
	dir string
	f   *os.File
	// made lists the directories Lock made, deepest first, which Release
	// removes again while they are empty.
	made []string
	// released is set once Release ran.
	released bool
}

// Lock takes an exclusive lock on the write-to directory dir, which it makes
// if it is missing, so two holos processes cannot read the previous manifest,
// write artifacts, prune and write the manifest at the same time.
//
// On Linux, macOS and the BSDs the lock is flock(2) on a descriptor of the
// directory itself: no file is created, so the lock never shows in the
// manifest, in pruning or in git status, and the kernel releases it when the
// holding process exits, so it cannot go stale.  The descriptor is close on
// exec, so commands a render runs do not inherit it.  On Windows Lock takes
// no lock and logs that at debug level.  A filesystem that refuses flock
// gets no lock and a warning.
//
// A directory Lock made is removed by [DirLock.Release], or by Lock itself
// when it fails, while it is empty, so a render that fails before it writes
// leaves no write-to directory.
//
// While another process holds the lock, Lock logs the path once and tries
// again every 100ms.  It fails after timeout, [LockTimeout] when timeout is
// not positive, and returns early when ctx is done.  Release the lock with
// [DirLock.Release].
func Lock(ctx context.Context, dir string, timeout time.Duration) (*DirLock, error) {
	if timeout <= 0 {
		timeout = LockTimeout
	}
	log := logger.FromContext(ctx)
	if !lockSupported {
		log.DebugContext(ctx, fmt.Sprintf("not locking write-to directory %s: no directory lock on this platform", dir), "path", dir)
		return &DirLock{dir: dir}, nil
	}
	made, err := mkdirAll(dir)
	if err != nil {
		return nil, errors.Format("could not make write-to directory %s: %w", dir, err)
	}
	var f *os.File
	// fail closes f, removes the directories Lock made while they are empty,
	// and returns err.
	fail := func(err error) (*DirLock, error) {
		if f != nil {
			_ = f.Close()
		}
		removeEmpty(made)
		return nil, err
	}
	if f, err = os.Open(dir); err != nil {
		return fail(errors.Format("could not open write-to directory %s to lock it: %w", dir, err))
	}

	start := time.Now()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(lockPoll)
	defer ticker.Stop()
	waiting := false
	for {
		ok, err := tryLock(f)
		if err == nil && ok {
			var same bool
			if same, err = sameDir(f, dir); err == nil && !same {
				// The holder removed the directory it made, and another
				// process may have made it again: drop this lock, open the
				// directory at the path now, and try again at the next tick.
				ok = false
				_ = f.Close()
				f = nil
				again, err := mkdirAll(dir)
				if err != nil {
					return fail(errors.Format("could not make write-to directory %s: %w", dir, err))
				}
				// Both lists run up from dir, so the longer holds the other.
				if len(again) > len(made) {
					made = again
				}
				if f, err = os.Open(dir); err != nil {
					return fail(errors.Format("could not open write-to directory %s to lock it: %w", dir, err))
				}
			}
		}
		if err != nil {
			// A filesystem without flock, such as some NFS mounts, refuses
			// it.  Render as before the lock existed rather than fail.  The
			// lock keeps the directories Lock made for Release.
			_ = f.Close()
			log.WarnContext(ctx, fmt.Sprintf("could not lock write-to directory %s, rendering without a lock: %v", dir, err), "path", dir)
			return &DirLock{dir: dir, made: made}, nil
		}
		if ok {
			if waiting {
				log.InfoContext(ctx, fmt.Sprintf("locked write-to directory %s after waiting %s", dir, time.Since(start).Round(time.Millisecond)), "path", dir)
			} else {
				log.DebugContext(ctx, fmt.Sprintf("locked write-to directory %s", dir), "path", dir)
			}
			return &DirLock{dir: dir, f: f, made: made}, nil
		}
		if !waiting {
			waiting = true
			log.InfoContext(ctx, fmt.Sprintf("waiting for another holos process to release the lock on write-to directory %s", dir), "path", dir, "timeout", timeout)
		}
		select {
		case <-ctx.Done():
			return fail(errors.Format("could not lock write-to directory %s: %w", dir, ctx.Err()))
		case <-deadline.C:
			return fail(errors.Format("could not lock write-to directory %s: another holos process held the lock for %s; the lock is a flock on the directory, which the kernel releases when the holding process exits, so it cannot be stale: wait for or stop the other holos render (lsof %s lists the processes that have the directory open), then render again", dir, timeout, dir))
		case <-ticker.C:
		}
	}
}

// Release releases the lock and removes the directories Lock made while they
// are empty.  Releasing a released lock does nothing.
func (l *DirLock) Release() error {
	if l == nil || l.released {
		return nil
	}
	l.released = true
	// Remove the directories under the lock, so a waiter finds the path gone
	// or made again (see sameDir).
	removeEmpty(l.made)
	if l.f == nil {
		return nil
	}
	// Closing the only descriptor of the open file releases the flock.
	if err := l.f.Close(); err != nil {
		return errors.Format("could not release the lock on write-to directory %s: %w", l.dir, err)
	}
	return nil
}

// removeEmpty removes the directories made, deepest first, and stops at the
// first that is not empty or cannot be removed.
func removeEmpty(made []string) {
	for _, d := range made {
		if os.Remove(d) != nil {
			return
		}
	}
}

// mkdirAll makes dir and its missing parents, and returns the directories it
// made, deepest first.
func mkdirAll(dir string) ([]string, error) {
	var missing []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			break
		}
		missing = append(missing, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, err
	}
	return missing, nil
}

// sameDir reports whether the open directory f is still the directory at the
// path dir.  A missing path is not the same directory; a failure to stat f
// is an error.  Tests replace it.
var sameDir = func(f *os.File, dir string) (bool, error) {
	fi, err := f.Stat()
	if err != nil {
		return false, err
	}
	di, err := os.Stat(dir)
	if err != nil {
		return false, nil
	}
	return os.SameFile(fi, di), nil
}
