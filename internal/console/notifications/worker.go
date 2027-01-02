package notifications

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func (m *Module) run(ctx context.Context) {
	nextPrune := time.Time{}
	for ctx.Err() == nil {
		wake := m.hub.Wait()
		now := m.now()
		if !now.Before(nextPrune) {
			_ = m.st.PruneNotificationLog(ctx)
			nextPrune = now.Add(time.Hour)
		}
		if err := m.dispatch(ctx); err != nil && m.logger != nil {
			m.logger.Warn("notification dispatch failed", "error_code", "dispatch_error")
		}
		// A degraded module waits for recovery rather than spinning on overdue jobs.
		var due int64
		var err error
		m.mu.Lock()
		if m.v != nil {
			due, err = m.st.NextNotificationDue(ctx)
		}
		m.mu.Unlock()
		delay := time.Minute
		if err == nil && due > 0 {
			delay = time.UnixMilli(due).Sub(m.now())
			if delay < 10*time.Millisecond {
				delay = 10 * time.Millisecond
			}
			if delay > time.Minute {
				delay = time.Minute
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}
func quietAt(t time.Time, rule store.NotificationRule) bool {
	if rule.QuietStart == "" || rule.QuietEnd == "" {
		return false
	}
	zone, err := time.LoadLocation(rule.Zone)
	if err != nil {
		return false
	}
	clock := t.In(zone).Format("15:04")
	if rule.QuietStart < rule.QuietEnd {
		return clock >= rule.QuietStart && clock < rule.QuietEnd
	}
	return clock >= rule.QuietStart || clock < rule.QuietEnd
}

// Walking actual instants handles skipped and repeated local hours at DST boundaries.
func quietUntil(now time.Time, rule store.NotificationRule) time.Time {
	if !quietAt(now, rule) {
		return now
	}
	end := now.Truncate(time.Minute).Add(time.Minute)
	for range 26 * 60 {
		if !quietAt(end, rule) {
			return end
		}
		end = end.Add(time.Minute)
	}
	return end
}
func retryDelay(attempt int) time.Duration {
	delay := 5 * time.Second * time.Duration(1<<min(attempt-1, 10))
	if delay > time.Hour {
		delay = time.Hour
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		delay += time.Duration(binary.LittleEndian.Uint64(b[:]) % uint64(delay/5+1))
	}
	if delay > time.Hour {
		delay = time.Hour
	}
	return delay
}
func (m *Module) dispatch(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.v == nil {
		return nil
	}
	now := m.now()
	jobs, err := m.st.DueNotificationJobs(ctx, now.UnixMilli())
	if err != nil {
		return err
	}
	groups := map[string][]store.NotificationJob{}
	order := []string{}
	for _, j := range jobs {
		batch := j.BatchID
		// A claim made before a hold must not fragment the eventual digest.
		// Prepared payloads and attempted batches retain their delivery identity.
		if j.Attempts == 0 && j.Payload == "" {
			batch = ""
		}
		key := j.DestinationID + "/" + j.ProjectID + "/" + j.Kind + "/" + batch
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], j)
	}
	for _, key := range order {
		if m.v == nil {
			return nil
		}
		if err := m.dispatchGroup(ctx, groups[key]); err != nil {
			return err
		}
	}
	return nil
}
func (m *Module) finish(ctx context.Context, j store.NotificationJob, d store.NotificationDestination, status, code string) error {
	return m.st.FinishNotificationJob(ctx, j, d.Label, status, 0, code, 0)
}
func (m *Module) dispatchGroup(ctx context.Context, jobs []store.NotificationJob) error {
	now := m.now()
	d, err := m.st.NotificationDestination(ctx, jobs[0].DestinationID)
	if err != nil {
		return err
	}
	rule, err := m.st.NotificationRule(ctx, jobs[0].ProjectID)
	if err != nil {
		return err
	}
	batch := jobs[0].BatchID
	if batch == "" {
		batch = m.st.NewID()
	}
	jobs, err = m.st.ClaimNotificationJobs(ctx, jobs, batch, now.UnixMilli())
	if err != nil || len(jobs) == 0 {
		return err
	}
	ready := []store.NotificationJob{}
	for _, j := range jobs {
		_, _, active, err := m.st.NotificationSource(ctx, j)
		if err != nil {
			return err
		}
		switch {
		case !d.Enabled:
			if err = m.finish(ctx, j, d, "expired", "destination_disabled"); err != nil {
				return err
			}
		case !active:
			if err = m.finish(ctx, j, d, "skipped_seen", ""); err != nil {
				return err
			}
		case now.UnixMilli()-j.CreatedAt >= 7*24*time.Hour.Milliseconds():
			if err = m.finish(ctx, j, d, "expired", "hold_limit"); err != nil {
				return err
			}
		case j.FirstAttemptAt > 0 && now.UnixMilli()-j.FirstAttemptAt >= 24*time.Hour.Milliseconds() || j.Attempts >= 8:
			if err = m.finish(ctx, j, d, "expired", "retry_limit"); err != nil {
				return err
			}
		default:
			end := quietUntil(now, rule)
			bypass := rule.Bypass && (j.Kind == "request" || j.Kind == "approval")
			if end.After(now) && !bypass {
				due := min(end.UnixMilli(), j.CreatedAt+7*24*time.Hour.Milliseconds())
				if err = m.st.HoldNotificationJob(ctx, j, d.Label, due); err != nil {
					return err
				}
			} else {
				ready = append(ready, j)
			}
		}
	}
	if len(ready) == 0 {
		return nil
	}
	paced, err := m.st.NotificationPace(ctx, d.ID, now.UnixMilli(), false)
	if err != nil {
		return err
	}
	if !paced {
		for _, j := range ready {
			if err = m.st.HoldNotificationJob(ctx, j, d.Label, max(d.LastSentAt+60000, now.Add(time.Second).UnixMilli())); err != nil {
				return err
			}
		}
		return nil
	}
	// Recheck and render after acquiring destination pacing, as close to the network call as possible.
	active := []store.NotificationJob{}
	entries := []string{}
	sender := ""
	for _, j := range ready {
		text, from, ok, err := m.st.NotificationSource(ctx, j)
		if err != nil {
			return err
		}
		if !ok {
			if err = m.finish(ctx, j, d, "skipped_seen", ""); err != nil {
				return err
			}
			continue
		}
		active = append(active, j)
		if len(entries) < 3 {
			entries = append(entries, preview(text))
		}
		sender = from
	}
	if len(active) == 0 {
		return nil
	}
	p := envelope{Version: 1, ID: batch, OccurredAt: now.UnixMilli(), Title: "CodeATC", Kind: active[0].Kind, Count: len(active), Sender: sender}
	project := ""
	if active[0].ProjectID != "" {
		if pr, err := m.st.GetProject(ctx, active[0].ProjectID); err == nil {
			project = pr.Slug
		}
	}
	p.Project = project
	parts := []string{}
	for _, part := range []string{project, sender, p.Kind, strings.Join(entries, " · ")} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	p.Body = preview(strings.Join(parts, " · "))
	if p.Count > 1 {
		p.Body = preview(fmt.Sprintf("%d items · %s", p.Count, p.Body))
	}
	if d.Link && m.base != "" {
		route := "#/inbox"
		if p.Kind == "request" || p.Kind == "approval" {
			route = "#/approvals"
		}
		p.URL = strings.TrimRight(m.base, "/") + "/" + route
	}
	if d.Private {
		p.Body = "A message is waiting in CodeATC"
		p.Kind, p.Project, p.Sender = "", "", ""
		if d.Link {
			p.URL = m.base
		}
	}
	// Freeze the encrypted payload for retries. Suppression rebuilds it with the remaining sources.
	if active[0].Payload != "" && len(active) == len(jobs) {
		raw, err := m.v.open(batch, d.Provider, active[0].Payload)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &p); err != nil {
			return errKey
		}
	} else {
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		ciphertext, err := m.v.seal(batch, d.Provider, raw)
		if err != nil {
			return err
		}
		if err = m.st.PrepareNotificationPayload(ctx, active, ciphertext); err != nil {
			return err
		}
	}
	// Privacy edits apply even when retrying a frozen payload.
	if d.Private {
		p.Body = "A message is waiting in CodeATC"
		p.Kind, p.Project, p.Sender = "", "", ""
		p.URL = ""
		if d.Link {
			p.URL = m.base
		}
	}
	if !d.Link || m.base == "" {
		p.URL = ""
	}
	// The unread count is counted for this attempt, never frozen with the payload, and so are the inbox flag and what
	// the alert's buttons answer.
	if p.Unread, err = m.unreadFor(ctx, d.Provider); err != nil {
		return err
	}
	p.Inbox = d.Provider == "webpush"
	for _, j := range active {
		p.Inbox = p.Inbox && j.AboutInbox()
	}
	if p.Answer, err = m.answerFor(ctx, d, active); err != nil {
		return err
	}
	if err = m.st.BeginNotificationAttempt(ctx, active, now.UnixMilli()); err != nil {
		return err
	}
	for i := range active {
		active[i].Attempts++
		if active[i].FirstAttemptAt == 0 {
			active[i].FirstAttemptAt = now.UnixMilli()
		}
	}
	deliver := m.prepareDelivery(ctx, d, p)
	m.mu.Unlock()
	result := deliver()
	m.mu.Lock()
	for _, j := range active {
		status := "accepted"
		due := int64(0)
		if result.Code != "" {
			status = "failed"
			first := j.FirstAttemptAt
			if first == 0 {
				first = now.UnixMilli()
			}
			delay := max(retryDelay(j.Attempts), result.Retry)
			if result.Transient && j.Attempts < 8 && now.Add(delay).UnixMilli() < first+24*time.Hour.Milliseconds() {
				status = "retrying"
				due = now.Add(delay).UnixMilli()
			}
		}
		if err = m.st.FinishNotificationJob(ctx, j, d.Label, status, result.Status, result.Code, due); err != nil {
			return err
		}
	}
	if result.Revoke {
		return m.st.DeleteNotificationDestination(ctx, d.ID, store.SystemActor)
	}
	return nil
}

// unreadFor is the inbox's unread count a payload to provider carries: Web Push alone, the count while the owner's
// unread_badge setting is on (without the console's notices while notices_in_inbox hides them) and 0 while it is
// off, which clears the badge (notifications.md, "The unread count outside the page"). For any other provider nil,
// so the field is left out.
func (m *Module) unreadFor(ctx context.Context, provider string) (*int, error) {
	if provider != "webpush" {
		return nil, nil
	}
	s, err := m.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	if !s.UnreadBadge {
		return new(int), nil
	}
	n, err := m.st.CountInboxBadge(ctx)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// answerFor is what the Approve and Deny buttons of a Web Push alert answer (notifications.md, "Answering from an
// alert"), read for this attempt: answerOf with the owner's notification_actions setting and, for a request, its row.
func (m *Module) answerFor(ctx context.Context, d store.NotificationDestination, active []store.NotificationJob) (*pushAnswer, error) {
	if d.Provider != "webpush" || d.Private || len(active) != 1 || active[0].Kind != "approval" && active[0].Kind != "request" {
		return nil, nil
	}
	s, err := m.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	var request *store.Request
	if active[0].Kind == "request" {
		r, err := m.st.GetRequest(ctx, active[0].SourceID)
		if err != nil {
			return nil, err
		}
		request = &r
	}
	return answerOf(d, active, s.NotificationActions, request), nil
}

// answerOf is what an alert's buttons answer: its one source, when it is a pending approval or an owner request of kind
// approval whose two options map to approve and deny (protocol.ApproveDenyOptions), while on (the notification_actions
// setting) holds. A batch of more than one source, a private alert, any other provider and any other source carry none.
// request is the source's row for a request, nil otherwise.
func answerOf(d store.NotificationDestination, active []store.NotificationJob, on bool, request *store.Request) *pushAnswer {
	if !on || d.Provider != "webpush" || d.Private || len(active) != 1 {
		return nil
	}
	j := active[0]
	switch j.Kind {
	case "approval":
	case "request":
		if request == nil || request.Kind != protocol.RequestApproval {
			return nil
		}
		if _, _, ok := protocol.ApproveDenyOptions(request.Options); !ok {
			return nil
		}
	default:
		return nil
	}
	return &pushAnswer{Kind: j.Kind, ID: j.SourceID}
}
