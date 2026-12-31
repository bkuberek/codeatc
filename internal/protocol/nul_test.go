package protocol_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// A null character in any string of a JSON body is 400 invalid, wherever the field sits: Postgres refuses it in
// text and in jsonb, so a body that carried one answered 500 and the sender retried (X126).
func TestDecodeJSONRefusesANullCharacterInAnyString(t *testing.T) {
	type body struct {
		Name   string         `json:"name"`
		Nested map[string]any `json:"nested"`
		List   []string       `json:"list"`
	}
	for name, text := range map[string]string{
		"a value":                `{"name":"a\u0000b"}`,
		"a null before a digit":  `{"name":"a\u00001b"}`,
		"a key":                  `{"na\u0000me":"x"}`,
		"a nested value":         `{"nested":{"deep":{"x":"\u0000"}}}`,
		"a list item":            `{"list":["ok","a\u0000"]}`,
		"after an escaped quote": `{"name":"say \"hi\" \u0000"}`,
	} {
		err := protocol.DecodeJSON(strings.NewReader(text), &body{})
		if !protocol.IsCode(err, protocol.CodeInvalid) {
			t.Errorf("%s: %v, want invalid", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "a\\u0000b") {
			t.Errorf("%s: the refusal repeats the body: %v", name, err)
		}
	}
	for name, text := range map[string]string{
		"an escaped backslash before u0000": `{"name":"a\\u0000b"}`,
		"u0001":                             `{"name":"a\u0001b"}`,
		"the text outside a string":         `{"name":"x","list":[]}`,
		"other escapes":                     `{"name":"tab\there\nline \u00e9 \ud83d\ude00"}`,
	} {
		if err := protocol.DecodeJSON(strings.NewReader(text), &body{}); err != nil {
			t.Errorf("%s: %v, want none", name, err)
		}
	}
}

// ScrubNUL turns each null escape of a string into U+FFFD and leaves the rest of the text as it was (X126).
func TestScrubNULReplacesOnlyNullEscapesInsideStrings(t *testing.T) {
	for in, want := range map[string]string{
		`{"a\u0000":"x\u0000y\u00001"}`: `{"a\ufffd":"x\ufffdy\ufffd1"}`,
		`{"list":["\u0000"]}`:           `{"list":["\ufffd"]}`,
		`{"a":"back\\u0000slash"}`:      `{"a":"back\\u0000slash"}`,
		`{"a":"\u0001 \u00e9 \n"}`:      `{"a":"\u0001 \u00e9 \n"}`,
		`{"a":1}`:                       `{"a":1}`,
	} {
		if got := string(protocol.ScrubNUL([]byte(in))); got != want {
			t.Errorf("ScrubNUL(%s) = %s, want %s", in, got, want)
		}
	}
	in := []byte(`{"a":"\u0000"}`)
	protocol.ScrubNUL(in)
	if string(in) != `{"a":"\u0000"}` {
		t.Error("ScrubNUL changed its argument")
	}
}
