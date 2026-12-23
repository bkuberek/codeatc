package protocol

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

// secretBytes is the entropy of a join token secret and of a machine credential.
const secretBytes = 32

// secretLength is the length of 32 bytes in unpadded base64url.
const secretLength = 43

// NewSecret returns 32 random bytes in unpadded base64url, 43 characters: the form of a join token's
// secret and of a machine credential.
func NewSecret() string {
	var raw [secretBytes]byte
	_, _ = rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

// ValidSecret says whether s has the form NewSecret makes.
func ValidSecret(s string) bool {
	if len(s) != secretLength {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(raw) == secretBytes
}

// JoinToken returns "<grant_id>.<secret>", the token a join string carries.
func JoinToken(grantID, secret string) string { return grantID + "." + secret }

// errJoinToken is the one refusal of a malformed token. It repeats nothing of the token.
var errJoinToken = errors.New("the join token is not a grant ID and a secret")

// ParseJoinToken splits a token into its grant ID and secret, and refuses one that is not of the
// form JoinToken makes. The error never repeats any part of the token.
func ParseJoinToken(token string) (grantID, secret string, err error) {
	grantID, secret, ok := strings.Cut(token, ".")
	if !ok || !ValidULID(grantID) || !ValidSecret(secret) {
		return "", "", errJoinToken
	}
	return grantID, secret, nil
}

// Digest returns the SHA-256 of s in lowercase hex. The console stores only the digest of a join
// token's secret and of a machine credential, never the value.
func Digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// DigestEqual compares a value with a stored digest in constant time.
func DigestEqual(value, digest string) bool {
	return subtle.ConstantTimeCompare([]byte(Digest(value)), []byte(digest)) == 1
}
