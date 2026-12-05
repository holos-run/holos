//go:build !unix

package engine

import "os"

// fileID reports no identity where the platform gives no device and inode;
// [ownedFiles] then compares candidates with [os.SameFile].
var fileID = func(_ string, _ os.FileInfo) (any, bool) {
	return nil, false
}
