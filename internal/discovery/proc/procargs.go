package proc

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// KERN_PROCARGS2 contains argc, executable path, padding, argc NUL-terminated
// arguments, then NUL-delimited environment entries. Argument values are opaque.
func processArgsEnvironment(data []byte) ([]byte, error) {
	malformed := errors.New("malformed process argument boundaries")
	if len(data) < 4 {
		return nil, malformed
	}
	argc := int(binary.NativeEndian.Uint32(data[:4]))
	if argc < 1 || argc > len(data)-4 {
		return nil, malformed
	}
	_, rest, ok := bytes.Cut(data[4:], []byte{0})
	if !ok {
		return nil, malformed
	}
	rest = bytes.TrimLeft(rest, "\x00")
	for range argc {
		_, remaining, found := bytes.Cut(rest, []byte{0})
		if !found {
			return nil, malformed
		}
		rest = remaining
	}
	if len(rest) > 0 && rest[len(rest)-1] != 0 {
		return nil, malformed
	}
	return rest, nil
}
