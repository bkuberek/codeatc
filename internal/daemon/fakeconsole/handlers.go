package fakeconsole

import (
	"net/http"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// NewJoinString makes a join string for a machine name, as the console's owner route does.
func (c *Console) NewJoinString(machineName string) string {
	secret := protocol.NewSecret()
	grantID := protocol.NewULID()
	c.mu.Lock()
	c.grants[grantID] = &grant{machineName: machineName, digest: protocol.Digest(secret)}
	c.mu.Unlock()
	joinString, err := protocol.JoinString{ConsoleURL: c.server.URL, Token: protocol.JoinToken(grantID, secret)}.Encode()
	if err != nil {
		c.t.Fatalf("make a join string: %v", err)
	}
	return joinString
}

// RevokeJoinTokens makes every join token answer join_token_revoked.
func (c *Console) RevokeJoinTokens() {
	c.update(func() {
		for _, g := range c.grants {
			g.revoked = true
		}
	})
}

// ExpireJoinTokens makes every join token answer join_token_expired.
func (c *Console) ExpireJoinTokens() {
	c.update(func() {
		for _, g := range c.grants {
			g.expired = true
		}
	})
}

// Registered returns the machine ID and credential that a registration issued, for the machine name.
func (c *Console) Registered(name string) (machineID string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, n := range c.machines {
		if n == name {
			return id, true
		}
	}
	return "", false
}

// register is POST /v1/machines/register.
func (c *Console) register(w http.ResponseWriter, r *http.Request) {
	var req protocol.RegisterRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		protocol.WriteError(w, err)
		return
	}
	if err := req.Validate(); err != nil {
		protocol.WriteError(w, protocol.Invalid("%s", err.Error()))
		return
	}
	grantID, secret, _ := protocol.ParseJoinToken(req.JoinToken)
	c.mu.Lock()
	defer c.mu.Unlock()
	g, ok := c.grants[grantID]
	switch {
	case !ok || g.digest != protocol.Digest(secret):
		protocol.WriteError(w, protocol.NewError(protocol.CodeBadJoinToken, "the join token is not known"))
		return
	case g.revoked:
		protocol.WriteError(w, protocol.NewError(protocol.CodeJoinTokenRevoked, "the join token was revoked"))
		return
	case g.expired:
		protocol.WriteError(w, protocol.NewError(protocol.CodeJoinTokenExpired, "the join token has expired"))
		return
	case g.usedBy != "" && g.usedBy != req.MachineID:
		protocol.WriteError(w, protocol.NewError(protocol.CodeJoinTokenUsed, "the join token was used already"))
		return
	case g.machineName != req.Name:
		protocol.WriteError(w, protocol.NewError(protocol.CodeNameMismatch, "the join token is for another machine name"))
		return
	}
	for id, name := range c.machines {
		if name == req.Name && id != req.MachineID && !c.revoked[id] {
			protocol.WriteError(w, protocol.NewError(protocol.CodeNameTaken, "another machine holds the name"))
			return
		}
	}
	g.usedBy = req.MachineID
	c.machines[req.MachineID] = req.Name
	for digest, id := range c.credentials {
		if id == req.MachineID {
			delete(c.credentials, digest)
		}
	}
	credential := protocol.NewSecret()
	c.credentials[protocol.Digest(credential)] = req.MachineID
	protocol.WriteJSON(w, http.StatusOK, protocol.RegisterResponse{MachineID: req.MachineID, Credential: credential})
}

// authorize checks the bearer credential against the machine of the path. It writes the refusal and returns false
// when the call is not the machine's.
func (c *Console) authorize(w http.ResponseWriter, r *http.Request) bool {
	credential, ok := protocol.BearerCredential(r)
	c.mu.Lock()
	machineID, known := "", false
	if ok {
		machineID, known = c.machineOf(credential)
	}
	revoked := c.revoked[machineID]
	c.mu.Unlock()
	if !ok || !known || revoked || machineID != r.PathValue("id") {
		protocol.WriteError(w, protocol.NewError(protocol.CodeBadCredential, "the machine credential is refused"))
		return false
	}
	return true
}

// checkEpoch refuses a call that carries another epoch than the current one.
func (c *Console) checkEpoch(w http.ResponseWriter, epoch int64) bool {
	c.mu.Lock()
	current := c.epoch
	c.mu.Unlock()
	if epoch != current {
		protocol.WriteError(w, protocol.NewError(protocol.CodeStaleEpoch, "this epoch is not the machine's current one"))
		return false
	}
	return true
}

// openSession is POST /v1/machines/{id}/sessions.
func (c *Console) openSession(w http.ResponseWriter, r *http.Request) {
	if !c.authorize(w, r) {
		return
	}
	var req protocol.SessionRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		protocol.WriteError(w, err)
		return
	}
	if err := req.Validate(); err != nil {
		protocol.WriteError(w, protocol.Invalid("%s", err.Error()))
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	negotiated, err := protocol.Negotiate(c.serverProtocol, req.Protocol)
	if err != nil {
		protocol.WriteError(w, err)
		return
	}
	c.epoch++
	c.sessions = append(c.sessions, req)
	protocol.WriteJSON(w, http.StatusOK, protocol.SessionResponse{
		Epoch: c.epoch, Protocol: negotiated, HeartbeatMs: c.heartbeatMs, DesiredRev: c.desired.Rev,
		EventsHighWater: c.highWater, ServerTimeMs: time.Now().UnixMilli(),
		SummaryIntervalMs: protocol.DefaultSummaryIntervalMs, PaneIntervalMs: protocol.DefaultPaneIntervalMs,
	})
}

// heartbeat is POST /v1/machines/{id}/heartbeat.
func (c *Console) heartbeat(w http.ResponseWriter, r *http.Request) {
	if !c.authorize(w, r) {
		return
	}
	var req protocol.HeartbeatRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		protocol.WriteError(w, err)
		return
	}
	if err := req.Validate(); err != nil {
		protocol.WriteError(w, protocol.Invalid("%s", err.Error()))
		return
	}
	if !c.checkEpoch(w, req.Epoch) {
		return
	}
	if req.Snapshot != nil {
		c.holdSnapshot(r)
	}
	c.mu.Lock()
	c.heartbeats = append(c.heartbeats, req)
	response := protocol.HeartbeatResponse{
		Nonce: req.Nonce, ServerTimeMs: time.Now().UnixMilli(), DesiredRev: c.desired.Rev,
		ReportError: c.reportError, Lanes: append([]protocol.LaneAssignment(nil), c.lanes...),
	}
	if c.wrongNonce {
		response.Nonce = protocol.NewULID()
	}
	c.mu.Unlock()
	protocol.WriteJSON(w, http.StatusOK, response)
}

// holdSnapshot holds a heartbeat that carries a snapshot for the time HoldSnapshots set, or until an upload
// overtakes it.
func (c *Console) holdSnapshot(r *http.Request) {
	c.mu.Lock()
	hold, overtake := c.snapshotHold, c.overtake
	if hold <= 0 {
		c.mu.Unlock()
		return
	}
	c.snapshotsInFlight++
	c.mu.Unlock()
	timer := time.NewTimer(hold)
	select {
	case <-timer.C:
	case <-overtake:
	case <-r.Context().Done():
	}
	timer.Stop()
	c.mu.Lock()
	c.snapshotsInFlight--
	c.mu.Unlock()
}

// readDesired is GET /v1/machines/{id}/desired.
func (c *Console) readDesired(w http.ResponseWriter, r *http.Request) {
	if !c.authorize(w, r) {
		return
	}
	epoch, err := protocol.RequestEpoch(r)
	if err != nil {
		protocol.WriteError(w, err)
		return
	}
	if !c.checkEpoch(w, epoch) {
		return
	}
	since, err := protocol.ParseSince(r.URL.Query().Get("since"))
	if err != nil {
		protocol.WriteError(w, err)
		return
	}
	c.mu.Lock()
	desired := c.desired
	c.mu.Unlock()
	if since == desired.Rev {
		protocol.WriteJSON(w, http.StatusOK, protocol.UnchangedState(desired.Rev))
		return
	}
	protocol.WriteJSON(w, http.StatusOK, desired)
}

// watch is GET /v1/machines/{id}/watch, a stream of revision hints.
func (c *Console) watch(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.calls[RouteWatch]++
	call := c.calls[RouteWatch]
	down, fault := c.down, c.faults[RouteWatch]
	c.mu.Unlock()
	if down {
		drop(w)
		return
	}
	if fault != nil {
		if f := fault(call); f != nil {
			if f.Error != nil {
				protocol.WriteError(w, f.Error)
			} else {
				drop(w)
			}
			return
		}
	}
	if !c.authorize(w, r) {
		return
	}
	epoch, err := protocol.RequestEpoch(r)
	if err != nil {
		protocol.WriteError(w, err)
		return
	}
	if !c.checkEpoch(w, epoch) {
		return
	}
	stream := &watcher{hints: make(chan int64, 8)}
	c.mu.Lock()
	c.watchers[stream] = true
	c.watchOpens++
	c.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher := w.(http.Flusher)
	flusher.Flush()
	keepalive := time.NewTicker(20 * time.Millisecond)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case rev, ok := <-stream.hints:
			if !ok {
				return
			}
			_, _ = w.Write(protocol.WatchHint(rev))
			flusher.Flush()
		case <-keepalive.C:
			c.mu.Lock()
			silent := c.silent
			c.mu.Unlock()
			if !silent {
				_, _ = w.Write([]byte(protocol.WatchKeepaliveComment))
				flusher.Flush()
			}
		}
	}
}

// upload is POST /v1/machines/{id}/events. It stores events as the real console does: a batch that starts above the
// high-water mark plus one is a gap, an event at or below the mark was processed and is skipped, an event the
// console cannot apply is rejected and counted, and the answer carries the new mark.
func (c *Console) upload(w http.ResponseWriter, r *http.Request) {
	if !c.authorize(w, r) {
		return
	}
	var req protocol.UploadRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		protocol.WriteError(w, err)
		return
	}
	if err := req.Validate(); err != nil {
		protocol.WriteError(w, protocol.Invalid("%s", err.Error()))
		return
	}
	if !c.checkEpoch(w, req.Epoch) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snapshotsInFlight > 0 {
		c.overtaken++
		select {
		case c.overtake <- struct{}{}:
		default:
		}
	}
	if c.maxBatch > 0 && len(req.Events) > c.maxBatch {
		protocol.WriteError(w, protocol.NewError(protocol.CodeTooLarge, "the batch is larger than this console takes"))
		return
	}
	if c.maxEventBytes > 0 {
		for _, event := range req.Events {
			if len(event.Data) > c.maxEventBytes {
				protocol.WriteError(w, protocol.NewError(protocol.CodeTooLarge, "an event is larger than this console takes"))
				return
			}
		}
	}
	if req.FirstSeq() > c.highWater+1 {
		protocol.WriteError(w, protocol.SeqGap(c.highWater))
		return
	}
	seqs := make([]int64, 0, len(req.Events))
	reply := protocol.UploadReply{Lanes: append([]protocol.LaneAssignment(nil), c.lanes...)}
	for _, event := range req.Events {
		seqs = append(seqs, event.Seq)
		if event.Seq <= c.highWater {
			c.duplicates++
			continue
		}
		if err := event.ValidateUpload(); err != nil {
			rejection := protocol.UploadRejection{Seq: event.Seq, Status: protocol.UploadInvalid, Detail: err.Error()}
			reply.Rejected = append(reply.Rejected, rejection)
			c.rejected = append(c.rejected, rejection)
		}
		if !c.byID[event.ID] {
			c.byID[event.ID] = true
			c.events = append(c.events, event)
		}
		c.highWater = event.Seq
	}
	c.uploads = append(c.uploads, seqs)
	reply.HighWater = c.highWater
	protocol.WriteJSON(w, http.StatusOK, reply)
}
