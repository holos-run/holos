//go:build unix

package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/holos-run/holos/internal/manifest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRenderWaitsForLock checks that a render takes the lock on the write-to
// directory before it reads the previous manifest: while another holder has
// the lock, a render with a broken previous manifest fails on the lock, not
// on the manifest, and writes nothing.  Once the lock is released the render
// reads the manifest.
func TestRenderWaitsForLock(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "deploy")
	held, err := manifest.Lock(t.Context(), dir, time.Second)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, manifest.Name), []byte("not json"), 0o666))

	cfg := Config{Root: root, WriteTo: "deploy", LockTimeout: 200 * time.Millisecond}
	err = Render(t.Context(), cfg, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not lock write-to directory "+dir)

	require.NoError(t, held.Release())
	err = Render(t.Context(), cfg, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "previous manifest")

	// With the broken manifest gone, an empty render writes a manifest and
	// releases the lock, so it can be taken again.
	require.NoError(t, os.Remove(filepath.Join(dir, manifest.Name)))
	require.NoError(t, Render(t.Context(), cfg, nil))
	assert.FileExists(t, filepath.Join(dir, manifest.SidecarName))
	again, err := manifest.Lock(t.Context(), dir, 200*time.Millisecond)
	require.NoError(t, err)
	require.NoError(t, again.Release())
}
