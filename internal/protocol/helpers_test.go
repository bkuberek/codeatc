package protocol_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func mustSecret(t *testing.T) string {
	t.Helper()
	return protocol.NewSecret()
}

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

// base64DecodeJoin returns the JSON object inside a join string.
func base64DecodeJoin(text string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(text, protocol.JoinPrefix))
	return string(raw), err
}
