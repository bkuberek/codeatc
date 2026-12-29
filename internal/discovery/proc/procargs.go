package proc

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// KERN_PROCARGS2 contains argc, executable path, padding, argc NUL-terminated
// arguments, then NUL-delimited environment entries. Argument values are opaque.
func processArgsEnvironment(data []byte) ([]byte, error) {
	_, environment, err := splitProcessArgs(data)
	return environment, err
}

// processArgs returns argv from KERN_PROCARGS2 with its exact argc boundaries, so an argument holding spaces (a
// quoted prompt) stays one argument.
func processArgs(data []byte) ([]string, error) {
	args, _, err := splitProcessArgs(data)
	return args, err
}

func splitProcessArgs(data []byte) ([]string, []byte, error) {
	malformed := errors.New("malformed process argument boundaries")
	if len(data) < 4 {
		return nil, nil, malformed
	}
	argc := int(binary.NativeEndian.Uint32(data[:4]))
	if argc < 1 || argc > len(data)-4 {
		return nil, nil, malformed
	}
	_, rest, ok := bytes.Cut(data[4:], []byte{0})
	if !ok {
		return nil, nil, malformed
	}
	rest = bytes.TrimLeft(rest, "\x00")
	args := make([]string, 0, argc)
	for range argc {
		arg, remaining, found := bytes.Cut(rest, []byte{0})
		if !found {
			return nil, nil, malformed
		}
		args = append(args, string(arg))
		rest = remaining
	}
	if len(rest) > 0 && rest[len(rest)-1] != 0 {
		return nil, nil, malformed
	}
	return args, rest, nil
}
