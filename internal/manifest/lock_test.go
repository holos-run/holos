//go:build unix

package manifest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLockMakesNoFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "deploy")
	l, err := Lock(context.Background(), dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("lock created %v in the write-to directory", entries)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatalf("second release: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("release left the empty directory it made: %v", err)
	}
}

func TestLockKeepsDirectoryWithFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "deploy")
	l, err := Lock(context.Background(), dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, Name), nil, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, Name)); err != nil {
		t.Fatalf("release removed a directory holding files: %v", err)
	}
}

// TestLockDirectoryRemoved checks that a waiter whose holder removed the empty
// directory it made locks the directory at the path, not the removed one.
func TestLockDirectoryRemoved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "deploy")
	first, err := Lock(context.Background(), dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan *DirLock, 1)
	go func() {
		l, err := Lock(context.Background(), dir, 10*time.Second)
		if err != nil {
			t.Error(err)
		}
		done <- l
	}()
	time.Sleep(300 * time.Millisecond)
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	second := <-done
	if second == nil {
		return
	}
	defer func() { _ = second.Release() }()
	if same, err := sameDir(second.f, dir); err != nil || !same {
		t.Fatal("waiter holds a lock on a removed directory")
	}
	// A third process locking the path now waits for the second.
	if _, err := Lock(context.Background(), dir, 200*time.Millisecond); err == nil {
		t.Fatal("third Lock took the lock the second holds")
	}
}

func TestLockWaitsForRelease(t *testing.T) {
	dir := t.TempDir()
	first, err := Lock(context.Background(), dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		l   *DirLock
		err error
	}
	done := make(chan result, 1)
	go func() {
		l, err := Lock(context.Background(), dir, 10*time.Second)
		done <- result{l, err}
	}()
	select {
	case r := <-done:
		t.Fatalf("second Lock returned while the first held the lock: %v", r.err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("second Lock after release: %v", r.err)
		}
		if err := r.l.Release(); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second Lock did not take the released lock")
	}
}

func TestLockTimeout(t *testing.T) {
	dir := t.TempDir()
	first, err := Lock(context.Background(), dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Release() }()
	start := time.Now()
	_, err = Lock(context.Background(), dir, 250*time.Millisecond)
	if err == nil {
		t.Fatal("second Lock took a held lock")
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Fatalf("second Lock failed before the timeout: %v", err)
	}
	for _, want := range []string{"could not lock write-to directory " + dir, "held the lock for 250ms", "releases when the holding process exits", "cannot be stale", "lsof " + dir} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not hold %q", err, want)
		}
	}
}

func TestLockContextCanceled(t *testing.T) {
	dir := t.TempDir()
	first, err := Lock(context.Background(), dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Release() }()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	start := time.Now()
	_, err = Lock(ctx, dir, time.Minute)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("Lock did not return promptly on cancel")
	}
}

// replaceSameDir replaces sameDir for the test.
func replaceSameDir(t *testing.T, fn func(*os.File, string) (bool, error)) {
	saved := sameDir
	sameDir = fn
	t.Cleanup(func() { sameDir = saved })
}

// TestLockMismatchTimeout checks that a directory that is never the one at
// the path waits at each tick, fails at the timeout, and removes the empty
// directory Lock made.
func TestLockMismatchTimeout(t *testing.T) {
	calls := 0
	replaceSameDir(t, func(*os.File, string) (bool, error) {
		calls++
		return false, nil
	})
	dir := filepath.Join(t.TempDir(), "a", "deploy")
	start := time.Now()
	_, err := Lock(context.Background(), dir, 300*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "held the lock for 300ms") {
		t.Fatalf("got %v, want the timeout error", err)
	}
	if time.Since(start) < 300*time.Millisecond {
		t.Fatal("Lock failed before the timeout")
	}
	if calls > 10 {
		t.Fatalf("Lock checked the directory %d times in 300ms: it spins", calls)
	}
	if _, err := os.Stat(filepath.Dir(dir)); !os.IsNotExist(err) {
		t.Fatalf("failed Lock left the directories it made: %v", err)
	}
}

func TestLockMismatchContextCanceled(t *testing.T) {
	replaceSameDir(t, func(*os.File, string) (bool, error) { return false, nil })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	_, err := Lock(ctx, filepath.Join(t.TempDir(), "deploy"), time.Minute)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

// TestLockSameDirError checks that a failure to stat the locked directory
// renders without a lock, and that Release still removes the empty
// directory Lock made.
func TestLockSameDirError(t *testing.T) {
	replaceSameDir(t, func(*os.File, string) (bool, error) { return false, errors.New("stat failed") })
	dir := filepath.Join(t.TempDir(), "deploy")
	l, err := Lock(context.Background(), dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if l.f != nil {
		t.Fatal("Lock holds a descriptor after it fell back to no lock")
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("release left the empty directory Lock made: %v", err)
	}
}
