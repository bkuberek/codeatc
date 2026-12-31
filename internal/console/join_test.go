package console_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// The whole of joining: the owner makes a join token, the machine exchanges it for a credential, opens its first
// session and heartbeats. The console stores digests only, and writes an event for each step.
func TestAMachineJoinsOpensASessionAndHeartbeats(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()

	r := owner.post(protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: "beta"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create join token = %d %s", r.StatusCode, r.Body)
	}
	var created protocol.JoinTokenCreated
	r.json(t, &created)
	if want := h.nowMs() + protocol.DefaultJoinTokenLifetimeMs; created.ExpiresAt != want {
		t.Errorf("the token expires at %d, want %d: one hour by default", created.ExpiresAt, want)
	}
	js, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		t.Fatal(err)
	}
	if js.ConsoleURL != "https://console.example.ts.net:443" || js.CASHA256 != "" {
		t.Errorf("join string URL %q, pin %q: the console's own address in its one form, and no pin", js.ConsoleURL, js.CASHA256)
	}
	grantID, secret, err := protocol.ParseJoinToken(js.Token)
	if err != nil || grantID != created.ID {
		t.Fatalf("token %v, %v", grantID, err)
	}

	d := h.register("beta", js.Token)
	machine, err := h.st.GetMachine(h.ctx(), d.machineID)
	if err != nil {
		t.Fatal(err)
	}
	if machine.CredentialDigest == nil || *machine.CredentialDigest != protocol.Digest(d.credential) || *machine.CredentialDigest == d.credential {
		t.Errorf("the console stores the digest of the credential, not the credential")
	}
	grant, err := h.st.GetJoinGrant(h.ctx(), created.ID)
	if err != nil || grant.SecretDigest != protocol.Digest(secret) || grant.UsedBy == nil || *grant.UsedBy != d.machineID {
		t.Errorf("grant = %+v, %v: the digest of the secret, used by the machine", grant, err)
	}

	open := d.open()
	if open.Epoch != 1 || open.Protocol != 1 || open.HeartbeatMs != 10_000 || open.ServerTimeMs != h.nowMs() || open.EventsHighWater != 0 {
		t.Errorf("session open = %+v", open)
	}
	if err := open.Validate(); err != nil {
		t.Errorf("the answer is one atcd cannot run on: %v", err)
	}

	beat := d.mustBeat(report(), nil)
	// The first report says the machine has capacity, which changes accept_launches and so the revision, and names
	// its home, which moves every machine's checkout paths once more (data-model.md, "Checkout paths").
	if len(beat.Lanes) != 0 || beat.DesiredRev != 2 || beat.ServerTimeMs != h.nowMs() {
		t.Errorf("heartbeat answer = %+v", beat)
	}
	machine, _ = h.st.GetMachine(h.ctx(), d.machineID)
	if !machine.Reachable || !machine.CapacityAvailable || machine.Epoch != 1 || machine.LastReport == nil || *machine.LastBeatAt != h.nowMs() {
		t.Errorf("machine after the first heartbeat = %+v", machine)
	}
	if machine.Protocol == nil || *machine.Protocol != 1 || string(machine.Manifest) == "{}" {
		t.Errorf("the session's protocol and manifest were not stored: %+v", machine)
	}

	want := []string{"join_grant.created", "machine.registered", "machine.session_opened", "machine.reachable"}
	if got := h.eventTypes(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestEverySessionOpenStartsANewEpochAndTheOldOneIsStale(t *testing.T) {
	h := newHarness(t)
	first := h.joined("beta")
	first.mustBeat(report(), nil)

	// A second atcd process of the machine opens a session.
	second := &daemon{h: h, name: "beta", machineID: first.machineID, credential: first.credential, client: first.client, nextSeq: 1}
	if got := second.open(); got.Epoch != 2 {
		t.Fatalf("epoch = %d, want 2", got.Epoch)
	}

	if _, err := first.beat(0, nil, nil); protocol.CodeOf(err) != protocol.CodeStaleEpoch {
		t.Errorf("heartbeat of the old epoch = %v", err)
	}
	if _, err := first.client.Desired(h.ctx(), first.epoch, 0); protocol.CodeOf(err) != protocol.CodeStaleEpoch {
		t.Errorf("desired state of the old epoch = %v", err)
	}
	_, err := first.client.Upload(h.ctx(), protocol.UploadRequest{Epoch: first.epoch, Events: []protocol.Event{
		first.event(protocol.EventSessionUnbound, "", 0, protocol.SessionUnbound{Reason: protocol.UnboundNoRollout}),
	}})
	if protocol.CodeOf(err) != protocol.CodeStaleEpoch {
		t.Errorf("upload of the old epoch = %v", err)
	}
	if _, err := first.client.Watch(h.ctx(), first.epoch, 0); protocol.CodeOf(err) != protocol.CodeStaleEpoch {
		t.Errorf("watch of the old epoch = %v", err)
	}

	// The new epoch works, and a header with no epoch at all is a plain refusal.
	if _, err := second.beat(0, nil, nil); err != nil {
		t.Errorf("heartbeat of the new epoch: %v", err)
	}
	if _, err := second.client.Desired(h.ctx(), 0, 0); protocol.CodeOf(err) != protocol.CodeInvalid {
		t.Errorf("desired state with no epoch = %v, want invalid", err)
	}
}

func TestTheProtocolIsNegotiatedAtSessionOpenAndEveryHeartbeat(t *testing.T) {
	h := newHarness(t)
	d := h.joinMachine("beta")
	manifest := protocol.Manifest{Hostname: "beta", OS: "linux", Arch: "amd64"}
	for _, version := range []int{2, 7} {
		_, err := d.client.OpenSession(h.ctx(), protocol.SessionRequest{Protocol: version, LabdVersion: "9", Manifest: manifest})
		refused := refusedWith(t, err, protocol.CodeProtocol)
		if refused.Status != http.StatusUpgradeRequired || refused.Detail.WorkerProtocol != version ||
			refused.Detail.OldestProtocol != 1 || refused.Detail.NewestProtocol != 1 {
			t.Errorf("refusal for protocol %d = %+v", version, refused.Detail)
		}
		if link.Classify(err).Action != link.ActionExitProtocol {
			t.Errorf("atcd does not exit for protocol %d", version)
		}
	}
	// A protocol this console does not speak is told so whatever else its request holds.
	_, err := d.client.OpenSession(h.ctx(), protocol.SessionRequest{Protocol: 9})
	refusedWith(t, err, protocol.CodeProtocol)
	// A value of the manifest this console does not know does not stop a session from opening.
	odd := manifest
	odd.Providers = []protocol.ProviderInfo{{Provider: "claude", Present: true, SignIn: "expired"}}
	got, err := d.client.OpenSession(h.ctx(), protocol.SessionRequest{Protocol: 1, LabdVersion: "0.2.0", Manifest: odd})
	if err != nil || got.Epoch != 1 {
		t.Fatalf("open with an unknown sign-in status = %+v, %v", got, err)
	}
	d.epoch = got.Epoch
	_, err = d.client.Heartbeat(h.ctx(), protocol.HeartbeatRequest{Epoch: d.epoch, Protocol: 3, Nonce: protocol.NewULID()})
	refusedWith(t, err, protocol.CodeProtocol)
	if m, _ := h.st.GetMachine(h.ctx(), d.machineID); m.Epoch != 1 {
		t.Errorf("a refused protocol opened an epoch: %d", m.Epoch)
	}
}

func TestRegistrationRefusals(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	anonymous, err := link.New(link.ServerLink{URL: h.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer anonymous.Close()
	try := func(token, name, machineID string) error {
		_, err := anonymous.Register(h.ctx(), protocol.RegisterRequest{
			JoinToken: token, MachineID: machineID, Name: name, OS: "linux", Arch: "amd64", LabdVersion: "0.1.0",
		})
		return err
	}
	// A secret in the right form that no grant holds.
	strangerToken := protocol.JoinToken(protocol.NewULID(), protocol.NewSecret())

	tests := []struct {
		name    string
		attempt func() error
		code    string
		status  int
	}{
		{"a token that is not a token", func() error { return try("not-a-token", "beta", h.st.NewID()) }, protocol.CodeBadJoinToken, 401},
		{"a grant nobody made", func() error { return try(strangerToken, "beta", h.st.NewID()) }, protocol.CodeBadJoinToken, 401},
		{"a wrong secret", func() error {
			good := h.joinToken(owner, "beta")
			grant, _, _ := protocol.ParseJoinToken(good)
			return try(protocol.JoinToken(grant, protocol.NewSecret()), "beta", h.st.NewID())
		}, protocol.CodeBadJoinToken, 401},
		{"a token for another name", func() error { return try(h.joinToken(owner, "alpha"), "beta", h.st.NewID()) }, protocol.CodeNameMismatch, 409},
		{"a revoked token", func() error {
			token := h.joinToken(owner, "delta")
			grant, _, _ := protocol.ParseJoinToken(token)
			if r := owner.post(protocol.JoinTokenRevokePath(grant), nil); r.StatusCode != http.StatusOK {
				t.Fatalf("revoke = %d %s", r.StatusCode, r.Body)
			}
			return try(token, "delta", h.st.NewID())
		}, protocol.CodeJoinTokenRevoked, 401},
		{"an expired token", func() error {
			r := owner.post(protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: "gamma", ExpiresInMs: 60_000})
			var created protocol.JoinTokenCreated
			r.json(t, &created)
			js, _ := protocol.ParseJoinString(created.JoinString)
			h.clock.Advance(2 * time.Minute)
			return try(js.Token, "gamma", h.st.NewID())
		}, protocol.CodeJoinTokenExpired, 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refused := refusedWith(t, tt.attempt(), tt.code)
			if refused.Status != tt.status {
				t.Errorf("status = %d, want %d", refused.Status, tt.status)
			}
		})
	}

	t.Run("a token another machine used", func(t *testing.T) {
		token := h.joinToken(owner, "kiosk")
		h.register("kiosk", token)
		refusedWith(t, try(token, "kiosk", h.st.NewID()), protocol.CodeJoinTokenUsed)
	})
	t.Run("a name a live machine holds", func(t *testing.T) {
		h.register("alpha", h.joinToken(owner, "alpha"))
		refusedWith(t, try(h.joinToken(owner, "alpha"), "alpha", h.st.NewID()), protocol.CodeNameTaken)
		// Revoking the old machine frees the name.
		live, _ := h.st.GetLiveMachineByName(h.ctx(), "alpha")
		if r := owner.post("/v1/machines/"+live.ID+"/revoke", nil); r.StatusCode != http.StatusOK {
			t.Fatalf("revoke = %d %s", r.StatusCode, r.Body)
		}
		if err := try(h.joinToken(owner, "alpha"), "alpha", h.st.NewID()); err != nil {
			t.Errorf("registering after the revocation: %v", err)
		}
	})
	t.Run("a request that is not a registration", func(t *testing.T) {
		_, err := anonymous.Register(h.ctx(), protocol.RegisterRequest{JoinToken: h.joinToken(owner, "x1"), MachineID: "nope", Name: "x1", OS: "linux", Arch: "amd64", LabdVersion: "1"})
		refusedWith(t, err, protocol.CodeInvalid)
	})
}

// A machine that lost the answer registers again with the same machine ID and the same token, and gets a new
// credential, until it opens its first session.
func TestARetriedRegistrationReissuesTheCredentialUntilTheFirstSession(t *testing.T) {
	h := newHarness(t)
	token := h.joinToken(h.owner(), "beta")
	first := h.register("beta", token)

	again, err := first.client.Register(h.ctx(), protocol.RegisterRequest{
		JoinToken: token, MachineID: first.machineID, Name: "beta", OS: "linux", Arch: "amd64", LabdVersion: "0.1.0",
	})
	if err != nil || again.MachineID != first.machineID || again.Credential == first.credential {
		t.Fatalf("second registration = %+v, %v", again, err)
	}
	// The lost credential no longer opens the machine's routes; the new one does.
	if _, err := first.client.OpenSession(h.ctx(), protocol.SessionRequest{Protocol: 1, LabdVersion: "1", Manifest: protocol.Manifest{Hostname: "beta", OS: "linux", Arch: "amd64"}}); protocol.CodeOf(err) != protocol.CodeBadCredential {
		t.Errorf("the replaced credential = %v", err)
	}
	renewed := &daemon{h: h, name: "beta", machineID: again.MachineID, credential: again.Credential, client: first.client.WithIdentity(again.MachineID, again.Credential), nextSeq: 1}
	renewed.open()

	_, err = first.client.Register(h.ctx(), protocol.RegisterRequest{
		JoinToken: token, MachineID: first.machineID, Name: "beta", OS: "linux", Arch: "amd64", LabdVersion: "0.1.0",
	})
	refusedWith(t, err, protocol.CodeJoinTokenUsed)
}

// Behind tailscale serve every request comes from loopback, so the guess limit is global: ten failures in a window
// lock registration for the window, and a good token is refused while it lasts.
func TestTooManyFailedRegistrationsLockRegistration(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	anonymous, err := link.New(link.ServerLink{URL: h.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer anonymous.Close()
	register := func(token string) error {
		_, err := anonymous.Register(h.ctx(), protocol.RegisterRequest{
			JoinToken: token, MachineID: h.st.NewID(), Name: "beta", OS: "linux", Arch: "amd64", LabdVersion: "0.1.0",
		})
		return err
	}
	good := h.joinToken(owner, "beta")
	for i := 0; i < protocol.FailedRegisterLimit; i++ {
		refusedWith(t, register(protocol.JoinToken(protocol.NewULID(), protocol.NewSecret())), protocol.CodeBadJoinToken)
	}

	err = register(good)
	refused := refusedWith(t, err, protocol.CodeTooManyAttempts)
	if refused.Status != http.StatusTooManyRequests || refused.RetryAfter != protocol.FailedRegisterWindow {
		t.Errorf("lockout = %d, wait %s", refused.Status, refused.RetryAfter)
	}
	if decision := link.Classify(err); decision.Action != link.ActionWait || decision.Wait != 15*time.Minute {
		t.Errorf("atcd's decision = %+v", decision)
	}

	h.clock.Advance(protocol.FailedRegisterWindow - time.Second)
	refusedWith(t, register(good), protocol.CodeTooManyAttempts)
	h.clock.Advance(2 * time.Second)
	if err := register(good); err != nil {
		t.Errorf("after the window: %v", err)
	}
}

// Failures spread over more than the window never reach the limit.
func TestSlowFailedRegistrationsDoNotLockRegistration(t *testing.T) {
	h := newHarness(t)
	anonymous, err := link.New(link.ServerLink{URL: h.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer anonymous.Close()
	for i := 0; i < 3*protocol.FailedRegisterLimit; i++ {
		_, err := anonymous.Register(h.ctx(), protocol.RegisterRequest{
			JoinToken: protocol.JoinToken(protocol.NewULID(), protocol.NewSecret()), MachineID: h.st.NewID(),
			Name: "beta", OS: "linux", Arch: "amd64", LabdVersion: "0.1.0",
		})
		refusedWith(t, err, protocol.CodeBadJoinToken)
		h.clock.Advance(2 * time.Minute)
	}
}

func TestAJoinTokenOfTheOwnerAPI(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()

	t.Run("lifetime", func(t *testing.T) {
		for _, tt := range []struct {
			body any
			want int
		}{
			{protocol.CreateJoinToken{MachineName: "ok", ExpiresInMs: protocol.MaxJoinTokenLifetimeMs}, http.StatusCreated},
			{protocol.CreateJoinToken{MachineName: "late", ExpiresInMs: protocol.MaxJoinTokenLifetimeMs + 1}, http.StatusBadRequest},
			{protocol.CreateJoinToken{MachineName: "Bad_Name"}, http.StatusBadRequest},
			{protocol.CreateJoinToken{MachineName: "auto"}, http.StatusBadRequest},
			{map[string]any{"machine_name": 7}, http.StatusBadRequest},
		} {
			if r := owner.post(protocol.PathJoinTokens, tt.body); r.StatusCode != tt.want {
				t.Errorf("%+v = %d %s, want %d", tt.body, r.StatusCode, r.Body, tt.want)
			}
		}
	})

	t.Run("listing holds no secret and revoking a used token is refused", func(t *testing.T) {
		token := h.joinToken(owner, "listed")
		grant, secret, _ := protocol.ParseJoinToken(token)
		r := owner.get(protocol.PathJoinTokens)
		var listed struct {
			JoinTokens []struct {
				ID          string `json:"id"`
				MachineName string `json:"machine_name"`
			} `json:"join_tokens"`
		}
		r.json(t, &listed)
		found := false
		for _, g := range listed.JoinTokens {
			found = found || (g.ID == grant && g.MachineName == "listed")
		}
		if !found || strings.Contains(string(r.Body), secret) || strings.Contains(string(r.Body), protocol.Digest(secret)) {
			t.Errorf("listing = %s", r.Body)
		}
		h.register("listed", token)
		used := owner.post(protocol.JoinTokenRevokePath(grant), nil)
		if used.StatusCode != http.StatusConflict || used.code() != protocol.CodeJoinTokenUsed {
			t.Errorf("revoking a used token = %d %s", used.StatusCode, used.Body)
		}
		if r := owner.post(protocol.JoinTokenRevokePath(protocol.NewULID()), nil); r.StatusCode != http.StatusNotFound {
			t.Errorf("revoking an unknown token = %d", r.StatusCode)
		}
	})
}

// A credential opens the routes of its own machine and no other: a daemon cannot report for, or take work for,
// another machine.
func TestACredentialBelongsToItsMachine(t *testing.T) {
	h := newHarness(t)
	beta, alpha := h.joined("beta"), h.joined("alpha")

	other := beta.client.WithIdentity(alpha.machineID, beta.credential)
	_, err := other.Heartbeat(h.ctx(), protocol.HeartbeatRequest{Epoch: alpha.epoch, Protocol: 1, Nonce: protocol.NewULID()})
	refusedWith(t, err, protocol.CodeBadCredential)
	if _, err := other.Desired(h.ctx(), alpha.epoch, 0); protocol.CodeOf(err) != protocol.CodeBadCredential {
		t.Errorf("desired state of another machine = %v", err)
	}
	if _, err := other.Watch(h.ctx(), alpha.epoch, 0); protocol.CodeOf(err) != protocol.CodeBadCredential {
		t.Errorf("watch of another machine = %v", err)
	}
	_, err = other.Upload(h.ctx(), protocol.UploadRequest{Epoch: alpha.epoch, Events: []protocol.Event{
		alpha.event(protocol.EventSessionUnbound, "", 0, protocol.SessionUnbound{Reason: protocol.UnboundNoRollout}),
	}})
	if protocol.CodeOf(err) != protocol.CodeBadCredential {
		t.Errorf("upload for another machine = %v", err)
	}
	if m, _ := h.st.GetMachine(h.ctx(), alpha.machineID); m.LastBeatAt != nil {
		t.Error("a heartbeat of another machine's credential stamped the machine")
	}
	if _, err := beta.beat(0, nil, nil); err != nil {
		t.Errorf("a machine with its own credential: %v", err)
	}
}
