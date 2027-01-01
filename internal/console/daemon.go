package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// registerMachine exchanges a join token for a machine credential (worker-protocol.md, "Register"). It carries
// no bearer. A wrong, expired or revoked token counts as a failed guess, and after the limit the route refuses
// everyone for a while, because behind tailscale serve every caller looks the same.
func (c *Console) registerMachine(w http.ResponseWriter, r *http.Request) error {
	now := c.now()
	if wait, blocked := c.register.blocked(now); blocked {
		return protocol.NewError(protocol.CodeTooManyAttempts, "too many failed registrations: wait").WaitFor(wait)
	}
	var req protocol.RegisterRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	grantID, secret, err := protocol.ParseJoinToken(req.JoinToken)
	if err != nil {
		c.register.fail(now)
		return protocol.NewError(protocol.CodeBadJoinToken, "the join token was refused")
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	credential := protocol.NewSecret()
	m, err := c.st.RegisterMachine(r.Context(), store.Registration{
		GrantID: grantID, SecretDigest: protocol.Digest(secret), MachineID: req.MachineID, Name: req.Name,
		OS: req.OS, Arch: req.Arch, LabdVersion: req.LabdVersion, CredentialDigest: protocol.Digest(credential),
	})
	if err != nil {
		return c.registrationRefusal(err, now)
	}
	c.log.Info("machine registered", "machine", m.Name, "id", m.ID, "os", req.OS, "arch", req.Arch, "atcd", req.LabdVersion)
	protocol.WriteJSON(w, http.StatusOK, protocol.RegisterResponse{MachineID: m.ID, Credential: credential})
	return nil
}

// registrationRefusal maps what the store refuses a registration with to the codes of the protocol, and counts
// the refusals that are guesses at a token: a wrong, expired or revoked one.
func (c *Console) registrationRefusal(err error, now time.Time) error {
	guess := func(code, message string) error {
		c.register.fail(now)
		return protocol.NewError(code, "%s", message)
	}
	switch {
	case errors.Is(err, store.ErrBadJoinToken):
		return guess(protocol.CodeBadJoinToken, "the join token was refused")
	case errors.Is(err, store.ErrJoinTokenExpired):
		return guess(protocol.CodeJoinTokenExpired, "the join token has expired")
	case errors.Is(err, store.ErrJoinTokenRevoked):
		return guess(protocol.CodeJoinTokenRevoked, "the join token was revoked")
	case errors.Is(err, store.ErrJoinTokenUsed):
		return protocol.NewError(protocol.CodeJoinTokenUsed, "the join token was used by another machine")
	case errors.Is(err, store.ErrNameMismatch):
		return protocol.NewError(protocol.CodeNameMismatch, "the join token is for another machine name")
	case errors.Is(err, store.ErrNameTaken):
		return protocol.NewError(protocol.CodeNameTaken, "a live machine holds this name: revoke it first")
	}
	return err
}

// openSession opens a new epoch: the console increments the machine's epoch, so any older process of the machine
// is stale from that commit on, and answers with what the daemon needs to start (worker-protocol.md, "Open a
// session and negotiate").
func (c *Console) openSession(w http.ResponseWriter, r *http.Request, m store.Machine) error {
	var req protocol.SessionRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	// The protocol is negotiated before anything else of the body is judged: a daemon of a protocol this console
	// does not speak must hear 426 and exit, whatever else it wrote differently. The manifest is for display, so a
	// value in it this console does not know is logged and kept, and does not stop the session from opening.
	negotiated, err := protocol.Negotiate(protocol.Version, req.Protocol)
	if err != nil {
		return err
	}
	if req.LabdVersion == "" || len(req.LabdVersion) > 64 {
		return protocol.Invalid("labd_version is missing or too long")
	}
	protocol.CleanProviderVersions(req.Manifest.Providers)
	if err := req.Manifest.Validate(); err != nil {
		c.log.Warn("session manifest has a value this console does not know", "machine", m.Name, "reason", err.Error())
	}
	// The features the atcd names are kept in the manifest, the ones this console knows only: desired state reads them
	// to send an item only to an atcd that handles it, and a machine's page shows them.
	req.Manifest.Features = protocol.KnownFeaturesOf(req.Features)
	manifest, err := json.Marshal(req.Manifest)
	if err != nil {
		return err
	}
	opened, err := c.st.OpenMachineSession(r.Context(), m.ID, store.SessionOpen{
		Protocol: negotiated, LabdVersion: req.LabdVersion, Manifest: manifest,
	})
	if err != nil {
		return err
	}
	c.log.Info("session opened", "machine", m.Name, "epoch", opened.Epoch, "atcd", req.LabdVersion, "features", req.Manifest.Features)
	c.hub.Poke()
	protocol.WriteJSON(w, http.StatusOK, protocol.SessionResponse{
		Epoch: opened.Epoch, Protocol: negotiated, HeartbeatMs: protocol.DefaultHeartbeatMs,
		DesiredRev: opened.DesiredRev, EventsHighWater: opened.EventsHighWater, ServerTimeMs: c.nowMs(),
		SummaryIntervalMs: protocol.DefaultSummaryIntervalMs, PaneIntervalMs: protocol.DefaultPaneIntervalMs,
	})
	return nil
}

// heartbeat is the liveness proof, the resource report and the revision exchange. It stamps the machine
// reachable, keeps the report, applies the session snapshot when there is one, and answers with the revision of
// desired state and the lane assignments the daemon has not confirmed yet.
func (c *Console) heartbeat(w http.ResponseWriter, r *http.Request, m store.Machine) error {
	var req protocol.HeartbeatRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	// The report and the snapshot are checked on their own below. A heartbeat is the proof of life, so a report
	// or a row that a newer daemon wrote in a way this console does not read must not turn it into a refusal,
	// which would make the machine unreachable until the daemon is fixed.
	report, snapshot := req.Report, req.Snapshot
	req.Report, req.Snapshot = nil, nil
	if _, err := protocol.Negotiate(protocol.Version, req.Protocol); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	var reportError string
	if report != nil {
		// A CLI version is what the CLI printed: one this console would not show is dropped, not the report.
		protocol.CleanProviderVersions(report.Providers)
		// Likewise a busiest-process entry that is out of bounds is dropped, not the report.
		if report.Machine.CleanTopProcesses() {
			c.log.Warn("heartbeat top processes cleaned", "machine", m.Name)
		}
		if err := report.Validate(); err != nil {
			c.log.Warn("heartbeat report not kept", "machine", m.Name, "reason", err.Error())
			reportError = "the report was not kept: " + err.Error()
			report = nil
		}
	}
	beat := store.Heartbeat{Epoch: req.Epoch}
	if report != nil {
		raw, err := json.Marshal(report)
		if err != nil {
			return err
		}
		available := report.Capacity.Available
		beat.Report, beat.ReportAgeMs, beat.CapacityAvailable = raw, report.AgeMs, &available
	}
	res, err := c.st.RecordHeartbeat(r.Context(), m.ID, beat)
	if err != nil {
		return err
	}
	// A checkout the report says is ready is pinned to the machine on first use (data-model.md, "Checkout paths"). A
	// failure is logged: it never fails the heartbeat, and the next report tries again.
	if report != nil && len(report.Checkouts) > 0 {
		if err := c.st.PinReadyCheckouts(r.Context(), res.Machine); err != nil {
			c.log.Warn("checkouts could not be pinned", "machine", m.Name, "error", err)
		}
	}
	rev := res.Machine.DesiredRev
	if res.BecameReachable {
		c.log.Info("machine reachable", "machine", m.Name)
		c.hub.Poke()
	}
	if res.CapacityChanged {
		c.hub.Poke()
	}
	if snapshot != nil {
		if err := c.applySnapshot(r.Context(), res.Machine, snapshot.Sessions); err != nil {
			return err
		}
		cur, err := c.st.GetMachine(r.Context(), m.ID)
		if err != nil {
			return err
		}
		rev = cur.DesiredRev
	}
	protocol.WriteJSON(w, http.StatusOK, protocol.HeartbeatResponse{
		Nonce: req.Nonce, ServerTimeMs: c.nowMs(), DesiredRev: rev, ReportError: reportError, Lanes: c.lanes.list(m.ID),
	})
	return nil
}

// applySnapshot applies the session snapshot of a heartbeat: each row, and then the end of every lane of the
// machine that the snapshot does not list. A row the console refuses is logged and skipped, so one bad row never
// holds back the others.
func (c *Console) applySnapshot(ctx context.Context, m store.Machine, rows []protocol.SessionRow) error {
	a := c.newApplier(m)
	a.snapshot = true
	err := c.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		for _, row := range rows {
			if row.LaneID != "" {
				a.seenLanes[string(row.LaneID)] = true
			}
			if err := row.Validate(); err != nil {
				c.log.Warn("snapshot row refused", "machine", m.Name, "reason", err.Error())
				continue
			}
			var res rowResult
			err := tx.Try(ctx, func(tx *store.Tx) error {
				var err error
				res, err = a.applyRow(ctx, tx, row, nil)
				return err
			})
			if detail, refused := refusalDetail(err); refused {
				c.log.Warn("snapshot row refused", "machine", m.Name, "reason", detail)
				continue
			}
			if err != nil {
				return err
			}
			a.record(res)
		}
		return a.endAbsent(ctx, tx, rows)
	})
	if err != nil {
		return err
	}
	a.commitLanes()
	c.lanes.retain(m.ID, a.seenLanes)
	c.hub.Poke()
	return nil
}

// upload stores a batch of the machine's events and applies them (worker-protocol.md, "Event upload").
func (c *Console) upload(w http.ResponseWriter, r *http.Request, m store.Machine) error {
	var req protocol.UploadRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	reply, err := c.ingest(r.Context(), m, req)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, reply)
	return nil
}

// ingest is the transaction of a batch. It locks the machine, so that two batches of one machine never run
// together, and takes the stored high-water mark from the locked row: an event at or below it was processed and
// is skipped, and a batch that starts after it leaves a gap, which the answer names so that the daemon resends.
// Every event after that is applied in its own savepoint, so a refused event is answered and the rest of the
// batch stands. The high-water mark moves with the batch, in the same commit.
func (c *Console) ingest(ctx context.Context, m store.Machine, req protocol.UploadRequest) (protocol.UploadReply, error) {
	var reply protocol.UploadReply
	var a *applier
	err := c.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.LockMachine(ctx, m.ID)
		if err != nil {
			return err
		}
		if cur.Epoch != req.Epoch {
			return store.ErrStaleEpoch
		}
		highWater := cur.EventsHighWater
		if req.FirstSeq() > highWater+1 {
			return protocol.SeqGap(highWater)
		}
		a = c.newApplier(cur)
		reply.Rejected = []protocol.UploadRejection{}
		for _, ev := range req.Events {
			if ev.Seq <= highWater {
				continue
			}
			rejected, err := a.applyEvent(ctx, tx, ev)
			if err != nil {
				return err
			}
			if rejected != nil {
				reply.Rejected = append(reply.Rejected, *rejected)
			}
		}
		reply.HighWater = highWater
		if last := req.LastSeq(); last > highWater {
			if reply.HighWater, err = tx.AdvanceEventsHighWater(ctx, m.ID, last); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return protocol.UploadReply{}, err
	}
	a.commitLanes()
	for _, typed := range a.typed {
		for _, l := range c.commands {
			l.CommandTyped(typed[0], typed[1])
		}
	}
	for _, w := range a.waiting {
		for _, l := range c.commands {
			l.CommandWaiting(w)
		}
	}
	reply.Lanes = c.lanes.list(m.ID)
	c.hub.Poke()
	return reply, nil
}
