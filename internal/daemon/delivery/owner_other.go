//go:build !unix

package delivery

import "io/fs"

// ownedByUs says whether a file belongs to the user atcd runs as. Only Unix systems run atcd.
func ownedByUs(fs.FileInfo) bool { return true }
