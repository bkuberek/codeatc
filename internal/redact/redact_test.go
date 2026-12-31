package redact_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/redact"
)

// the formats security.md, "Secrets in data", promises, at the redactor every path shares (message bodies,
// replies, requests, notes, exit-report pane lines, launch-failure details). Every value is fake and built from
// parts, so this file holds no credential shape.
func TestTheRedactorCoversTheSpecFormats(t *testing.T) {
	value := "q6fake" + "value0123456789"
	google := "AI" + "za" + strings.Repeat("Q", 34) + "-"
	keyBody := "Q6FAKEKEYMATERIAL" + strings.Repeat("Ab3+", 11) + "Ab3"
	for _, tc := range []struct{ name, in, secret string }{
		// "the value of an assignment whose name holds key, ..."
		{"a name that holds key", "SIGNING_KEY=" + value, value},
		{"a name that ends in api key", "x-api-key: " + value, value},
		{"a camel case apiKey", "apiKey=" + value, value},
		{"a private_key name", "private_key: " + value, value},
		// An assignment whose name is quoted, as JSON writes every name.
		{"a JSON password", `{"password": "` + value + `"}`, value},
		{"a JSON api_key", `{"api_key":"` + value + `"}`, value},
		// Google API keys (AIza…): 35 characters of [0-9A-Za-z_-]; a final hyphen defeats the trailing \b.
		{"a Google key ending in a hyphen", "key " + google + " end", google},
		// Slack (xox…): refresh (xoxe) and client (xoxc) tokens.
		{"a Slack refresh token", "xo" + "xe-1-" + strings.Repeat("A1", 20), strings.Repeat("A1", 20)},
		{"a Slack client token", "xo" + "xc-" + strings.Repeat("1", 12) + "-" + strings.Repeat("a1", 20), strings.Repeat("a1", 20)},
		// PEM private key blocks: the tail of a pane whose BEGIN line scrolled out of the 40-line window.
		{"a PEM block cut above its BEGIN line", keyBody + "\n" + keyBody + "\n-----END RSA " + "PRIVATE KEY-----", keyBody},
		// An assignment whose value also ends its name: the name is replaced and the value kept.
		{"a value that the name repeats", "secret_q6abcdefghijkl=q6abcdefghijkl", "=q6abcdefghijkl"},
	} {
		got, changed := redact.Text(tc.in)
		if strings.Contains(got, tc.secret) {
			t.Errorf("%s: not redacted (changed=%v)\n  in:  %q\n  out: %q", tc.name, changed, tc.in, got)
		}
	}
}

// The exact text the redactor leaves: only the secret goes, and text that holds none comes back as it was.
func TestTextReplacesOnlyTheSecret(t *testing.T) {
	value := "fakevalue" + "0123456789"
	for _, tc := range []struct {
		name, in, want string
		changed        bool
	}{
		{"a JSON member keeps its quotes", `{"api_key":"` + value + `"}`, `{"api_key":"[redacted:assignment]"}`, true},
		{"a value that the name repeats", "secret_abcdefghijkl=abcdefghijkl", "secret_abcdefghijkl=[redacted:assignment]", true},
		{"two assignments", "access_key=" + value + " token=" + value, "access_key=[redacted:assignment] token=[redacted:assignment]", true},
		{"a rotated Slack user token", "xo" + "xe.xoxp-1-" + strings.Repeat("B2", 20), "[redacted:slack_token]", true},
		{"a number set to a key name", "max_keys=123456789012345", "max_keys=123456789012345", false},
		{"a short value", "key: abc", "key: abc", false},
		// A name that merely contains key, or is key, is not a secret name.
		{"a Key line that names a file", "Key: docs/specs/security.md needs a fix", "Key: docs/specs/security.md needs a fix", false},
		{"a sort_key", `{"sort_key": "created_at_desc"}`, `{"sort_key": "created_at_desc"}`, false},
		{"keyboard", "keyboard: us-international-dvorak", "keyboard: us-international-dvorak", false},
		{"an idempotency_key ULID", `"idempotency_key": "01MB5T1D2WBBETW64QFD0SR89Q"`, `"idempotency_key": "01MB5T1D2WBBETW64QFD0SR89Q"`, false},
		{"a primary key", "Primary key: users.account_id_pk", "Primary key: users.account_id_pk", false},
		{"prose that quotes an END line", "Step 1: run the migration.\nStep 2: the file must end with -----END OPENSSH " + "PRIVATE KEY----- and a newline.\nStep 3: done.",
			"Step 1: run the migration.\nStep 2: the file must end with -----END OPENSSH " + "PRIVATE KEY----- and a newline.\nStep 3: done.", false},
		{"prose above a key cut above its BEGIN line", "Step 2: cat the file\nAAAA\nBBBB\n-----END EC " + "PRIVATE KEY-----\n$ ls", "Step 2: cat the file\n[redacted:private_key]\n$ ls", true},
		{"a key block that ends", "see\n-----BEGIN " + "PRIVATE KEY-----\nAAAA\n-----END " + "PRIVATE KEY-----\ndone",
			"see\n[redacted:private_key]\ndone", true},
		{"a key cut above its BEGIN line", "AAAA\nBBBB\n-----END EC " + "PRIVATE KEY-----\n$ ls", "[redacted:private_key]\n$ ls", true},
		{"a key body whose lines a program echoes", "echo: AAAAAAAAAAAAAAAA\necho: BBBBBBBBBBBBBBBB\n-----END EC " + "PRIVATE KEY-----\n$ ls", "[redacted:private_key]\n$ ls", true},
		{"a key body with blank lines and an echoed END line", "Q6\n\necho: AAAAAAAAAAAAAAAA\n\n-----END EC " + "PRIVATE KEY-----\necho: -----END EC " + "PRIVATE KEY-----\n$ ls", "[redacted:private_key]\necho: -----END EC " + "PRIVATE KEY-----\n$ ls", true},
		{"a public key's END line", "AAAA\n-----END PUBLIC KEY-----", "AAAA\n-----END PUBLIC KEY-----", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := redact.Text(tc.in)
			if got != tc.want || changed != tc.changed {
				t.Errorf("Text(%q) = %q, %v; want %q, %v", tc.in, got, changed, tc.want, tc.changed)
			}
		})
	}
}
