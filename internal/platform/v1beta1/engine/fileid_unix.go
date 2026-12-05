//go:build unix

package engine

import (
	"os"
	"syscall"
)

// fileID returns the device and inode of fi, which name one file whatever
// path reached it.  The prune step uses it to see a stale path that is
// another name of a file this render wrote, as on a case-insensitive
// filesystem.  Tests replace it to simulate such aliasing.
var fileID = func(_ string, fi os.FileInfo) (any, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, false
	}
	return [2]uint64{uint64(st.Dev), st.Ino}, true //nolint:unconvert // Dev is int32 on some platforms.
}
