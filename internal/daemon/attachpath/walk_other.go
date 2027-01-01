//go:build !linux && !darwin

package attachpath

import "os"

// openNoLinks opens target without following a link at its last element where the system can; the open file is
// compared with the one that was checked. It answers no directories, so places are checked by their spelling only.
func openNoLinks(target string) (*os.File, []step, error) {
	f, err := os.OpenFile(target, os.O_RDONLY|noFollow, 0)
	return f, nil, err
}

// idOf answers no identity here.
func idOf(os.FileInfo) (fileID, bool) { return fileID{}, false }
