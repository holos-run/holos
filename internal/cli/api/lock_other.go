//go:build !unix

package api

import "os"

// tryLock takes no lock where there is no flock, such as on Windows.
func tryLock(*os.File) (bool, error) { return true, nil }
