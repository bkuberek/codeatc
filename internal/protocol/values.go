package protocol

import (
	"bytes"
	"encoding/json"
	"time"
)

// Millis returns t as UTC epoch milliseconds, the unit of every time on the wire.
func Millis(t time.Time) int64 { return t.UnixMilli() }

// FromMillis returns the UTC time of an epoch millisecond count.
func FromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

// NullString is a string that crosses the wire as JSON null when it is empty.
// The spec makes lane_id null for what no session could label, so an empty
// NullString and a null are the same thing in Go.
type NullString string

// MarshalJSON writes an empty NullString as null.
func (n NullString) MarshalJSON() ([]byte, error) {
	if n == "" {
		return []byte("null"), nil
	}
	return json.Marshal(string(n))
}

// UnmarshalJSON reads null as the empty string.
func (n *NullString) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*n = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	*n = NullString(s)
	return nil
}

// String returns the value, empty for null.
func (n NullString) String() string { return string(n) }
