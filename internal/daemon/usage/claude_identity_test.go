package usage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

const (
	// Invented identities; the digests below are HMAC-SHA-256 under the key of 32 bytes of 0xab.
	vectorOrg     = "11111111-1111-4111-8111-111111111111"
	vectorAccount = "22222222-2222-4222-8222-222222222222"
	otherOrg      = "33333333-3333-4333-8333-333333333333"

	// fixtureOrg is the organization of testdata/claude-auth-status-max.json.
	fixtureOrg = "00000000-0000-0000-0000-000000000001"
)

func TestParseClaudeIdentity(t *testing.T) {
	type read struct {
		loggedIn         bool
		org, email, plan string
	}
	maxStatus := fixture(t, "claude-auth-status-max.json")
	maxRead := read{loggedIn: true, org: fixtureOrg, email: testEmail, plan: "max"}
	for _, tc := range []struct {
		name    string
		raw     []byte
		want    read
		wantErr bool
	}{
		{name: "max", raw: maxStatus, want: maxRead},
		{name: "text before the object", raw: append([]byte("Checking the login...\n"), maxStatus...), want: maxRead},
		{name: "text after the object", raw: append(append([]byte{}, maxStatus...), []byte("\nDone.\n")...), want: maxRead},
		{name: "signed out", raw: fixture(t, "claude-auth-status-signed-out.json")},
		{name: "no organization", raw: fixture(t, "claude-auth-status-no-email.json"), want: read{loggedIn: true}},
		{name: "not an address", raw: []byte(`{"loggedIn": true, "email": "not an address"}`), want: read{loggedIn: true}},
		{name: "a space inside", raw: []byte(`{"loggedIn": true, "email": "a b@example.com"}`), want: read{loggedIn: true}},
		{name: "padded", raw: []byte(`{"loggedIn": true, "email": "  alice@example.com "}`), want: read{loggedIn: true, email: testEmail}},
		{name: "signed out with an email", raw: []byte(`{"loggedIn": false, "email": "alice@example.com"}`), want: read{email: testEmail}},
		{name: "text", raw: []byte("Logged in"), wantErr: true},
		{name: "empty", raw: nil, wantErr: true},
		{name: "no loggedIn", raw: []byte(`{"orgId":"org-alpha","email":"alice@example.com"}`), wantErr: true},
		{name: "loggedIn that is not a boolean", raw: []byte(`{"loggedIn": "yes"}`), wantErr: true},
		{name: "a broken object", raw: []byte(`{"loggedIn": tru`), wantErr: true},
		{name: "an email that is not text", raw: []byte(`{"loggedIn": true, "email": 5}`), wantErr: true},
		{name: "an organization that is not text", raw: []byte(`{"loggedIn": true, "orgId": 5}`), wantErr: true},
		{name: "a plan that is not text", raw: []byte(`{"loggedIn": true, "subscriptionType": ["max"]}`), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, err := parseClaudeIdentity(tc.raw)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			got := read{loggedIn: *status.LoggedIn, org: status.Organization, email: validEmail(status.Email), plan: status.Plan}
			if got != tc.want {
				t.Errorf("read %+v, want %+v", got, tc.want)
			}
		})
	}
}

// The keys of a Claude sign-in are fixed: the digests were computed outside this code, from the JSON array that
// metrics.md gives, so a change of the input shows up here.
func TestClaudeKeysMatchFixedVectors(t *testing.T) {
	secret := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		name string
		got  string
		want string
	}{
		{"the files' account and organization", subscriptionFingerprint(secret, "claude", vectorAccount, vectorOrg, "max").SubscriptionKey,
			"bd49269b82fc1cda40c872947fd94b1df6bc75fab7784e2e98dfb6862382e38e"},
		{"the files' account without an organization", subscriptionFingerprint(secret, "claude", vectorAccount, "", "").SubscriptionKey,
			"d1fbd7e5a5f219e9084f67404ab8f2a3bdf019bf6d71b731fb500561857f4d48"},
		{"the live organization and email", claudeLiveSubscription(secret, vectorOrg, "alice@example.com", "max").SubscriptionKey,
			"3e4ece35a327d7e5f6a07d86c5cb53a96d563502e0f69626d46c1d19951074fa"},
		{"the live organization and an email in another case", claudeLiveSubscription(secret, vectorOrg, "Alice@Example.COM", "pro").SubscriptionKey,
			"3e4ece35a327d7e5f6a07d86c5cb53a96d563502e0f69626d46c1d19951074fa"},
		{"the live organization alone", claudeLiveSubscription(secret, vectorOrg, "", "max").SubscriptionKey,
			"d0b17ec43db76179e9c4605ceb9062a63ac026c8c49b67085f102675d81536c5"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: key %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

// A live key, like every subscription key, leaves the plan out: a plan change keeps the subscription. Another
// organization or another email is another subscription.
func TestClaudeLiveKeyIgnoresThePlan(t *testing.T) {
	secret := strings.Repeat("ab", 32)
	pro := claudeLiveSubscription(secret, "org-alpha", "alice@example.com", "pro")
	maxPlan := claudeLiveSubscription(secret, "org-alpha", "alice@example.com", "max")
	if pro.SubscriptionKey == "" || pro.SubscriptionKey != maxPlan.SubscriptionKey {
		t.Fatalf("a plan change changed the key: %q vs %q", pro.SubscriptionKey, maxPlan.SubscriptionKey)
	}
	if pro.PlanType != "pro" || maxPlan.PlanType != "max" {
		t.Fatalf("plans not reported: %q, %q", pro.PlanType, maxPlan.PlanType)
	}
	for name, other := range map[string]protocol.UsageSubscription{
		"another organization": claudeLiveSubscription(secret, "org-beta", "alice@example.com", "max"),
		"another email":        claudeLiveSubscription(secret, "org-alpha", "bob@example.com", "max"),
		"no email":             claudeLiveSubscription(secret, "org-alpha", "", "max"),
		"another secret":       claudeLiveSubscription(strings.Repeat("cd", 32), "org-alpha", "alice@example.com", "max"),
		"the files' key":       subscriptionFingerprint(secret, "claude", "org-alpha", "org-alpha", "max"),
	} {
		if other.SubscriptionKey == maxPlan.SubscriptionKey {
			t.Errorf("%s shares the key", name)
		}
	}
	if empty := claudeLiveSubscription(secret, "", "alice@example.com", "max"); empty.SubscriptionKey != "" {
		t.Fatalf("no organization gave a key: %q", empty.SubscriptionKey)
	}
}

// writeClaudeConfig writes the metadata that Claude Code keeps in ~/.claude.json for an account.
func (e *emailRig) writeClaudeConfig(t *testing.T, account, org, email string) {
	t.Helper()
	oauth := map[string]string{"accountUuid": account, "organizationUuid": org}
	if email != "" {
		oauth["emailAddress"] = email
	}
	data, err := json.Marshal(map[string]any{"oauthAccount": oauth})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.home, ".claude.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// liveStatus is what `claude auth status --json` prints for a sign-in.
func liveStatus(t *testing.T, org, email string) []byte {
	t.Helper()
	status := map[string]any{"loggedIn": true, "authMethod": "claude.ai", "subscriptionType": "max"}
	if org != "" {
		status["orgId"] = org
	}
	if email != "" {
		status["email"] = email
	}
	raw, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The files are current only when the CLI's organization is theirs and, when they hold an email, so is its email.
// Two seats of one organization differ by email, and the key follows the CLI.
func TestClaudeFileIsCurrentOnlyForTheSameOrganizationAndEmail(t *testing.T) {
	const fileEmail, otherEmail = "alpha@example.com", "beta@example.com"
	for _, tc := range []struct {
		name               string
		fileOrg, fileEmail string
		liveOrg, liveEmail string
		wantFile           bool // the files' key stands; otherwise the live key does
	}{
		{name: "the files hold no email", fileOrg: vectorOrg, liveOrg: vectorOrg, liveEmail: fileEmail, wantFile: true},
		{name: "the same email", fileOrg: vectorOrg, fileEmail: fileEmail, liveOrg: vectorOrg, liveEmail: fileEmail, wantFile: true},
		{name: "the same email in another case", fileOrg: vectorOrg, fileEmail: "Alpha@Example.com", liveOrg: vectorOrg, liveEmail: "ALPHA@example.COM", wantFile: true},
		{name: "another seat of the organization", fileOrg: vectorOrg, fileEmail: fileEmail, liveOrg: vectorOrg, liveEmail: otherEmail},
		{name: "another organization", fileOrg: vectorOrg, fileEmail: fileEmail, liveOrg: otherOrg, liveEmail: otherEmail},
		{name: "another organization and no file email", fileOrg: vectorOrg, liveOrg: otherOrg, liveEmail: fileEmail},
		{name: "the CLI reports no email and the files hold one", fileOrg: vectorOrg, fileEmail: fileEmail, liveOrg: vectorOrg},
		{name: "the CLI reports no email in another organization", fileOrg: vectorOrg, fileEmail: fileEmail, liveOrg: otherOrg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEmailRig(t)
			e.writeClaudeConfig(t, vectorAccount, tc.fileOrg, tc.fileEmail)
			e.claude.set(liveStatus(t, tc.liveOrg, tc.liveEmail), nil)
			e.poll()
			got := e.c.subscription(protocol.ProviderClaude)
			want := claudeLiveSubscription(e.secret, tc.liveOrg, tc.liveEmail, "max")
			if tc.wantFile {
				want = subscriptionFingerprint(e.secret, protocol.ProviderClaude, vectorAccount, tc.fileOrg, "max")
			}
			want.Email = tc.liveEmail
			if got != want {
				t.Fatalf("subscription = %+v, want %+v", got, want)
			}
			if tc.wantFile == strings.Contains(e.logs.String(), "Claude live organization differs") {
				t.Errorf("the log has the wrong account line:\n%s", e.logs.String())
			}
			for _, private := range []string{vectorAccount, vectorOrg, otherOrg, fileEmail, otherEmail, "example.com"} {
				if strings.Contains(e.logs.String(), private) {
					t.Errorf("the log holds %q:\n%s", private, e.logs.String())
				}
			}
		})
	}
}

// The log line about stale files means that files name another account. With no files, there is nothing to differ
// from.
func TestClaudeStaleFilesAreLoggedOnlyWhenThereAreFiles(t *testing.T) {
	const line = "Claude live organization differs"
	e := newEmailRig(t)
	e.claude.set(liveStatus(t, otherOrg, "beta@example.com"), nil)
	e.poll()
	if got := e.c.subscription(protocol.ProviderClaude); got.SubscriptionKey == "" || got.Email != "beta@example.com" {
		t.Fatalf("without files: %+v", got)
	}
	if strings.Contains(e.logs.String(), line) {
		t.Fatalf("a missing file was logged as stale:\n%s", e.logs.String())
	}
	e.writeClaudeConfig(t, vectorAccount, vectorOrg, "")
	e.poll()
	e.clock.Advance(claudeCheckEvery)
	e.poll()
	if strings.Count(e.logs.String(), line) != 1 {
		t.Fatalf("want one line about stale files:\n%s", e.logs.String())
	}
}

// One failed lookup never moves the machine to the files' account: the last answer stands, key and email, until the
// files change or the CLI answers again.
func TestAClaudeLookupFailureKeepsTheLastLiveIdentity(t *testing.T) {
	e := newEmailRig(t)
	failing := errors.New("unavailable")
	current := func() protocol.UsageSubscription { return e.c.subscription(protocol.ProviderClaude) }
	lookup := func(status []byte, err error) {
		t.Helper()
		before := e.claude.calls.Load()
		e.claude.set(status, err)
		e.clock.Advance(claudeCheckRetry)
		e.poll()
		if e.claude.calls.Load() != before+1 {
			t.Fatal("the CLI was not asked")
		}
	}
	files := func(account string) string {
		return subscriptionFingerprint(e.secret, protocol.ProviderClaude, account, vectorOrg, "max").SubscriptionKey
	}
	live := func(org, email string) protocol.UsageSubscription {
		sub := claudeLiveSubscription(e.secret, org, email, "max")
		sub.Email = email
		return sub
	}

	// With no earlier answer, the files' key and no email.
	e.writeClaudeConfig(t, "account-alpha", vectorOrg, "")
	lookup(nil, failing)
	if got := current(); got.SubscriptionKey != files("account-alpha") || got.Email != "" {
		t.Fatalf("first failure: %+v", got)
	}

	// The CLI names another organization than the files do: the live identity, which failures and answers that name
	// no organization keep.
	lookup(liveStatus(t, otherOrg, "beta@example.com"), nil)
	beta := live(otherOrg, "beta@example.com")
	if got := current(); got != beta {
		t.Fatalf("live answer: %+v, want %+v", got, beta)
	}
	for i := 0; i < 2; i++ {
		lookup(nil, failing)
		if got := current(); got != beta {
			t.Fatalf("failure %d moved the machine: %+v", i+1, got)
		}
	}
	lookup([]byte(`{"loggedIn": true, "authMethod": "api_key"}`), nil)
	if got := current(); got != beta {
		t.Fatalf("an answer without an organization moved the machine: %+v", got)
	}
	lookup([]byte("not a status"), nil)
	if got := current(); got != beta {
		t.Fatalf("an unreadable answer moved the machine: %+v", got)
	}

	// A new answer replaces it, and a signed-out answer clears detection, which a failure keeps.
	lookup(liveStatus(t, otherOrg, "gamma@example.com"), nil)
	if got := current(); got != live(otherOrg, "gamma@example.com") {
		t.Fatalf("new answer: %+v", got)
	}
	lookup([]byte(`{"loggedIn": false}`), nil)
	if got := current(); got.SubscriptionKey != "" || got.Email != "" {
		t.Fatalf("signed out: %+v", got)
	}
	lookup(nil, failing)
	if got := current(); got.SubscriptionKey != "" {
		t.Fatalf("a failure after a sign-out restored %+v", got)
	}

	// Another sign-in in the files ends the kept answer, and so does going back to the earlier files.
	lookup(liveStatus(t, otherOrg, "beta@example.com"), nil)
	e.writeClaudeConfig(t, "account-gamma", vectorOrg, "")
	lookup(nil, failing)
	if got := current(); got.SubscriptionKey != files("account-gamma") || got.Email != "" {
		t.Fatalf("after the files changed: %+v", got)
	}
	e.writeClaudeConfig(t, "account-alpha", vectorOrg, "")
	lookup(nil, failing)
	if got := current(); got.SubscriptionKey != files("account-alpha") || got.Email != "" {
		t.Fatalf("after the files changed back: %+v", got)
	}
	e.reports(t, protocol.ProviderClaude) // every report validates
}

// A secret that changes while the CLI runs makes the answer's keys the old secret's: none is kept or reported.
func TestASecretChangeDuringAClaudeLookupKeepsNothing(t *testing.T) {
	e := newEmailRig(t)
	e.writeClaudeConfig(t, vectorAccount, fixtureOrg, "")
	next := strings.Repeat("cd", 32)
	var once sync.Once
	e.c.subscriptions.claudeStatus = func(ctx context.Context, env []string) ([]byte, error) {
		once.Do(func() {
			if err := e.c.Apply(context.Background(), protocol.DesiredState{SubscriptionHMACSecret: next}); err != nil {
				t.Error(err)
			}
		})
		return e.claude.run(ctx, env)
	}
	e.poll()
	if got := e.c.subscription(protocol.ProviderClaude); got.SubscriptionKey != "" {
		t.Fatalf("a key of the old secret was reported: %+v", got)
	}
	e.c.subscriptions.mu.RLock()
	kept := e.c.subscriptions.claude
	e.c.subscriptions.mu.RUnlock()
	if kept.known || kept.hasLive {
		t.Fatal("an answer under the old secret was kept")
	}
	e.poll()
	want := subscriptionFingerprint(next, protocol.ProviderClaude, vectorAccount, fixtureOrg, "max").SubscriptionKey
	if got := e.c.subscription(protocol.ProviderClaude); got.SubscriptionKey != want || got.Email != testEmail {
		t.Fatalf("under the new secret: %+v", got)
	}
	if got := e.claude.calls.Load(); got != 2 {
		t.Fatalf("the CLI ran %d times, want 2", got)
	}
}
