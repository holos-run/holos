//go:build !unix

package manifest

import "os"

// lockSupported reports whether [Lock] takes a lock on this platform.  There
// is no flock on Windows, so [Lock] takes none there.
const lockSupported = false

func tryLock(*os.File) (bool, error) { return true, nil }
