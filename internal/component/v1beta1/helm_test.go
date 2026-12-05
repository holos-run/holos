package v1beta1

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pull that waits on another holder's lock fails when the holder releases
// the lock without the chart, rather than returning a missing chart.
func TestPullChartWaiterSeesHolderFailure(t *testing.T) {
	dir := t.TempDir()
	chart := core.Chart{Name: "valkey", Version: "1.4.0", Repository: core.Repository{URL: "https://charts.invalid"}}
	lockDir := filepath.Join(dir, "valkey.lock")
	require.NoError(t, os.Mkdir(lockDir, 0o777))
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = os.Remove(lockDir)
	}()
	_, err := PullChart(t.Context(), chart, dir)
	assert.ErrorContains(t, err, "without creating it")
}

// A chart already in the cache is returned without a pull.
func TestPullChartCached(t *testing.T) {
	dir := t.TempDir()
	chart := core.Chart{Name: "oci://registry.invalid/charts/valkey", Version: "1.4.0"}
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "valkey"), 0o777))
	path, err := PullChart(t.Context(), chart, dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "valkey"), path)
}
