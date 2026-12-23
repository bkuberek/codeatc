//go:build !unix

package attachpath

// noFollow is not available here; the real path is resolved before the open, and the open file is compared with
// the one that was checked.
const noFollow = 0
