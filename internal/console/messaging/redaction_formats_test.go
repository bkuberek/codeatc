package messaging_test

import (
	"strings"
	"testing"
)

// security.md, "Secrets in data", promises that the console takes out of a message body, before storing it,
// "the value of an assignment whose name holds key, secret, token, password, credential or private_key (12
// characters or more, and not only digits)", Google API keys (AIza…) and Slack tokens (xox…). Each body below is
// sent by a session and the stored row is read back. Every value is fake and built from parts.
func TestSpecFormatsAreRedactedBeforeStoring(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	sender := r.claude(alpha, "sender")
	target := r.claude(alpha, "target")

	value := "q6fake" + "value0123456789"
	google := "AI" + "za" + strings.Repeat("Q", 34) + "-" // 35 characters after AIza, the last one a hyphen
	slackRefresh := "xo" + "xe-1-" + strings.Repeat("A1", 20)
	for _, tc := range []struct{ name, body, secret string }{
		{"a name that holds key (SIGNING_KEY)", "export SIGNING_KEY=" + value, value},
		{"a name that holds key (ACCESS_KEY)", "ACCESS_KEY: " + value, value},
		{"a JSON member whose name holds password", `{"password": "` + value + `"}`, value},
		{"a JSON member whose name holds api_key", `{"api_key":"` + value + `"}`, value},
		{"a JSON member whose name holds secret", `"client_secret": "` + value + `"`, value},
		{"a Google API key that ends in a hyphen", "maps key " + google + " for the demo", google},
		{"a Slack refresh token", "slack " + slackRefresh, slackRefresh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if m := r.stored(got.Messages[0].ID); strings.Contains(m.Body, tc.secret) {
				t.Errorf("the stored body holds the secret (redacted=%v): %q", got.Redacted, m.Body)
			}
		})
	}
}
