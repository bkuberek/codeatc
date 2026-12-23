// Copied from RopeShift internal/ledger/ulid.go at a830cb4.

package protocol

import (
	"crypto/rand"
	"strings"
	"time"
)

// ulidAlphabet is Crockford's base32, which sorts in the order of its values.
const ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// ULIDEntropy is the number of random bytes in a ULID.
const ULIDEntropy = 10

// ULIDLength is the length of an encoded ULID.
const ULIDLength = 26

// EncodeULID writes a 26-character ULID from a millisecond timestamp and 80 bits
// of entropy. The caller supplies both, because the domain reads neither a clock
// nor a random source.
func EncodeULID(ms int64, entropy [ULIDEntropy]byte) string {
	var raw [16]byte
	for i := range 6 {
		raw[i] = byte(uint64(ms) >> (40 - 8*i))
	}
	copy(raw[6:], entropy[:])

	var out [26]byte
	// 128 bits in 130 bits of output: the two top bits of the first character
	// are zero, so a shift by 125 bits gives its value.
	var acc uint
	bits := 2
	cursor := 0
	for _, b := range raw {
		acc = acc<<8 | uint(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out[cursor] = ulidAlphabet[(acc>>bits)&31]
			cursor++
		}
	}
	return string(out[:])
}

// NewULID returns a ULID for the present moment from the system's random source.
func NewULID() string { return NewULIDAt(time.Now()) }

// NewULIDAt returns a ULID stamped with t. crypto/rand.Read fills its buffer or ends the program, so it
// has no error to handle.
func NewULIDAt(t time.Time) string {
	var entropy [ULIDEntropy]byte
	_, _ = rand.Read(entropy[:])
	return EncodeULID(t.UnixMilli(), entropy)
}

// ValidULID says whether s is a well-formed ULID: 26 characters of Crockford's
// base32, in uppercase, whose first character fits the 128 bits.
func ValidULID(s string) bool {
	if len(s) != ULIDLength || s[0] > '7' {
		return false
	}
	for i := range len(s) {
		if !strings.ContainsRune(ulidAlphabet, rune(s[i])) {
			return false
		}
	}
	return true
}
