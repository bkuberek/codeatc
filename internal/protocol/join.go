// Copied from RopeShift internal/api/joinstring.go at a830cb4.

package protocol

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"
)

// A join string is how the owner hands atcd everything it needs to join a console and trust it:
// the URL atcd reaches the console at, the fingerprint of the console's certificate authority when
// the console is its own authority (tests only, in production), and the join token. It is one opaque
// value, `lab-join-1.` followed by the unpadded base64url of one JSON object, and it is a credential
// until its token is spent, so nothing here puts a field of it in an error, a log, or what a program
// prints when it is handed to one by mistake.

// JoinPrefix begins every join string, and its last digit is the format's version.
const JoinPrefix = "lab-join-1."

const (
	joinPrefixFamily = "lab-join-"
	// maxJoinToken is the most a token is, which a ULID and a 43-character secret come nowhere near.
	maxJoinToken = 512
)

// JoinString is what a join string holds. Its token is a credential, so printing one prints none of its fields.
type JoinString struct {
	// ConsoleURL is where atcd reaches the console: an https:// URL, or an http:// URL of a loopback address.
	ConsoleURL string
	// CASHA256 is the SHA-256 of the console's certificate authority in lowercase hex, which atcd pins.
	// It is empty when atcd verifies the console through the system's roots (the production case,
	// since the console never writes one), and for an http:// URL.
	CASHA256 string
	// Token is the single-use join token, "<grant_id>.<secret>".
	Token string
}

// String says nothing of what the join string holds, so a log line that prints one holds no credential.
func (JoinString) String() string { return "a join string" }

// GoString says nothing of what the join string holds either.
func (JoinString) GoString() string { return "protocol.JoinString{}" }

// joinFields is the object a join string holds. The fingerprint is a pointer so that a string that holds an
// empty one is no string that holds none.
type joinFields struct {
	ConsoleURL string  `json:"console_url"`
	CASHA256   *string `json:"ca_sha256,omitempty"`
	Token      string  `json:"token"`
}

// check refuses a join string no atcd could use, and returns it in the form atcd keeps: the URL in its one
// form, and the fingerprint in lowercase. Its errors name the field and never repeat it.
func (j JoinString) check() (JoinString, error) {
	if j.Token == "" || len(j.Token) > maxJoinToken || strings.IndexFunc(j.Token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return JoinString{}, errors.New("the join string holds no usable join token")
	}
	var err error
	if j.ConsoleURL, err = CheckConsoleURL(j.ConsoleURL); err != nil {
		return JoinString{}, errors.New("the join string's console URL is not one atcd reaches a console at: " + err.Error())
	}
	if j.CASHA256 != "" {
		if !strings.HasPrefix(j.ConsoleURL, "https://") {
			return JoinString{}, errors.New("the join string pins a certificate authority for a URL that has none")
		}
		raw, err := hex.DecodeString(j.CASHA256)
		if err != nil || len(raw) != 32 {
			return JoinString{}, errors.New("the join string's fingerprint is not the SHA-256 of a certificate authority in hexadecimal")
		}
		j.CASHA256 = hex.EncodeToString(raw)
	}
	return j, nil
}

// Encode makes the join string. It refuses what atcd would refuse, so a console never makes one that
// fails at atcd's end.
func (j JoinString) Encode() (string, error) {
	checked, err := j.check()
	if err != nil {
		return "", err
	}
	fields := joinFields{ConsoleURL: checked.ConsoleURL, Token: checked.Token}
	if checked.CASHA256 != "" {
		fields.CASHA256 = &checked.CASHA256
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	return JoinPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// ParseJoinString reads a join string, with the space around it a copy and a paste adds taken off. A string
// that is not one is refused with a sentence that says what kind of wrong it is and holds none of the string.
func ParseJoinString(text string) (JoinString, error) {
	text = strings.TrimSpace(text)
	switch {
	case len(text) > MaxJoinStringBytes:
		return JoinString{}, errors.New("this is no join string: it is longer than any join string is")
	case !strings.HasPrefix(text, joinPrefixFamily):
		return JoinString{}, errors.New("this is no join string: it does not start with the prefix of one (" + strings.TrimSuffix(JoinPrefix, ".") + ")")
	case !strings.HasPrefix(text, JoinPrefix):
		return JoinString{}, errors.New("this build reads join strings of version 1, and this one is of another: make a new one with the build the console runs")
	}
	body := strings.TrimPrefix(text, JoinPrefix)
	raw, err := base64.RawURLEncoding.Strict().DecodeString(body)
	if err != nil || len(raw) == 0 {
		return JoinString{}, errors.New("this join string is damaged: copy it again whole")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var fields joinFields
	if err := decoder.Decode(&fields); err != nil {
		return JoinString{}, errors.New("this join string is damaged: copy it again whole")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return JoinString{}, errors.New("this join string is damaged: copy it again whole")
	}
	got := JoinString{ConsoleURL: fields.ConsoleURL, Token: fields.Token}
	if fields.CASHA256 != nil {
		if *fields.CASHA256 == "" {
			return JoinString{}, errors.New("the join string's fingerprint is empty")
		}
		got.CASHA256 = *fields.CASHA256
	}
	return got.check()
}
