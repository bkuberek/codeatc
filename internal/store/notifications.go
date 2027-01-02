package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// NotificationDestination contains only policy and encrypted transport configuration.
type NotificationDestination struct {
	ID           string `db:"id" json:"id"`
	Label        string `db:"label" json:"label"`
	Provider     string `db:"provider" json:"provider"`
	Enabled      bool   `db:"enabled" json:"enabled"`
	Primary      bool   `db:"is_primary" json:"primary"`
	Fanout       bool   `db:"fanout" json:"fanout"`
	Private      bool   `db:"private_alert" json:"private_alert"`
	Link         bool   `db:"include_link" json:"include_link"`
	AllowPrivate bool   `db:"allow_private" json:"allow_private"`
	Secret       string `db:"secret" json:"-"`
	CreatedAt    int64  `db:"created_at" json:"created_at"`
	UpdatedAt    int64  `db:"updated_at" json:"updated_at"`
	LastSentAt   int64  `db:"last_sent_at" json:"last_sent_at"`
	LastTestAt   int64  `db:"last_test_at" json:"last_test_at"`
}

const notificationDestinationCols = `id,label,provider,enabled,is_primary,fanout,private_alert,include_link,allow_private,secret,created_at,updated_at,last_sent_at,last_test_at`

// NotificationRule replaces an inherited rule, with a dedicated unprojected scope.
type NotificationRule struct {
	Kinds        []string `json:"kinds"`
	Destinations []string `json:"destinations"`
	Immediate    bool     `json:"immediate_decisions"`
	QuietStart   string   `json:"quiet_start"`
	QuietEnd     string   `json:"quiet_end"`
	Zone         string   `json:"time_zone"`
	Bypass       bool     `json:"decision_bypass"`
}

func DefaultNotificationRule() NotificationRule {
	return NotificationRule{Kinds: []string{"message", "request", "approval"}, Destinations: []string{}}
}
func (q *Queries) NotificationRules(ctx context.Context) (map[string]NotificationRule, error) {
	rows, err := q.db.Query(ctx, `SELECT scope,config FROM notification_rules`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]NotificationRule{}
	for rows.Next() {
		var scope, raw string
		if err := rows.Scan(&scope, &raw); err != nil {
			return nil, err
		}
		var rule NotificationRule
		if err := json.Unmarshal([]byte(raw), &rule); err != nil {
			return nil, err
		}
		out[scope] = rule
	}
	return out, rows.Err()
}
func (q *Queries) NotificationRule(ctx context.Context, project string) (NotificationRule, error) {
	rules, err := q.NotificationRules(ctx)
	if err != nil {
		return NotificationRule{}, err
	}
	rule := DefaultNotificationRule()
	if r, ok := rules["global"]; ok {
		rule = r
	}
	scope := project
	if scope == "" {
		scope = "unprojected"
	}
	if r, ok := rules[scope]; ok {
		rule = r
	}
	return rule, nil
}
func (q *Queries) SetNotificationRule(ctx context.Context, scope string, rule *NotificationRule, actor Actor) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if rule == nil {
			if _, err := q.db.Exec(ctx, `DELETE FROM notification_rules WHERE scope=$1`, scope); err != nil {
				return err
			}
		} else {
			b, err := json.Marshal(rule)
			if err != nil {
				return err
			}
			if _, err = q.db.Exec(ctx, `INSERT INTO notification_rules(scope,config) VALUES($1,$2) ON CONFLICT(scope) DO UPDATE SET config=excluded.config`, scope, string(b)); err != nil {
				return err
			}
		}
		return q.emit(ctx, actor, "notification.rule_changed", Subject{SubjectConsole, ConsoleSubjectID}, nil)
	})
}
func (q *Queries) NotificationDestinations(ctx context.Context) ([]NotificationDestination, error) {
	rows, err := q.db.Query(ctx, `SELECT `+notificationDestinationCols+` FROM notification_destinations ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanStruct[NotificationDestination])
}
func (q *Queries) NotificationDestination(ctx context.Context, id string) (NotificationDestination, error) {
	return queryOne[NotificationDestination](ctx, q.db, `SELECT `+notificationDestinationCols+` FROM notification_destinations WHERE id=$1`, id)
}
func (q *Queries) SaveNotificationDestination(ctx context.Context, d NotificationDestination, device bool, actor Actor) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if d.Primary {
			if _, err := q.db.Exec(ctx, `UPDATE notification_destinations SET is_primary=false WHERE is_primary=true`); err != nil {
				return err
			}
		}
		_, err := q.db.Exec(ctx, `INSERT INTO notification_destinations(id,label,provider,enabled,is_primary,fanout,private_alert,include_link,allow_private,secret,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11) ON CONFLICT(id) DO UPDATE SET label=excluded.label,enabled=excluded.enabled,is_primary=excluded.is_primary,fanout=excluded.fanout,private_alert=excluded.private_alert,include_link=excluded.include_link,allow_private=excluded.allow_private,secret=excluded.secret,updated_at=excluded.updated_at`, d.ID, d.Label, d.Provider, d.Enabled, d.Primary, d.Fanout, d.Private, d.Link, d.AllowPrivate, d.Secret, q.nowMs())
		if err != nil {
			return err
		}
		if device {
			if _, err := q.db.Exec(ctx, `INSERT INTO notification_devices(id,label,created_at) VALUES($1,$2,$3) ON CONFLICT(id) DO UPDATE SET label=excluded.label`, d.ID, d.Label, q.nowMs()); err != nil {
				return err
			}
		}
		return q.emit(ctx, actor, "notification.destination_changed", Subject{SubjectConsole, ConsoleSubjectID}, map[string]any{"id": d.ID, "provider": d.Provider})
	})
}
func (q *Queries) DeleteNotificationDestination(ctx context.Context, id string, actor Actor) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if _, err := q.db.Exec(ctx, `DELETE FROM notification_destinations WHERE id=$1`, id); err != nil {
			return err
		}
		return q.emit(ctx, actor, "notification.destination_deleted", Subject{SubjectConsole, ConsoleSubjectID}, map[string]any{"id": id})
	})
}
func (q *Queries) NotificationSecret(ctx context.Context, id string) (string, error) {
	var s string
	err := q.db.QueryRow(ctx, `SELECT secret FROM notification_secrets WHERE id=$1`, id).Scan(&s)
	return s, mapErr(err)
}
func (q *Queries) SaveNotificationSecret(ctx context.Context, id, secret string) error {
	_, err := q.exec(ctx, `INSERT INTO notification_secrets(id,secret) VALUES($1,$2) ON CONFLICT(id) DO UPDATE SET secret=excluded.secret`, id, secret)
	return err
}
func (q *Queries) HasNotificationSecrets(ctx context.Context) (bool, error) {
	var found bool
	err := q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notification_destinations UNION ALL SELECT 1 FROM notification_secrets)`).Scan(&found)
	return found, err
}

// NotificationJob keeps references, never source content or credentials.
type NotificationJob struct {
	Payload        string `db:"payload" json:"-"`
	ID             string `db:"id" json:"id"`
	DestinationID  string `db:"destination_id" json:"destination_id"`
	Kind           string `db:"kind" json:"kind"`
	SourceID       string `db:"source_id" json:"source_id"`
	Transition     string `db:"transition" json:"-"`
	ProjectID      string `db:"project_id" json:"project_id"`
	CreatedAt      int64  `db:"created_at" json:"created_at"`
	DueAt          int64  `db:"due_at" json:"due_at"`
	FirstAttemptAt int64  `db:"first_attempt_at" json:"-"`
	Attempts       int    `db:"attempts" json:"attempts"`
	BatchID        string `db:"batch_id" json:"-"`
	LeaseUntil     int64  `db:"lease_until" json:"-"`
}

const notificationJobCols = `id,destination_id,kind,source_id,transition,project_id,created_at,due_at,first_attempt_at,attempts,batch_id,lease_until,payload`

func containsNotification(values []string, v string) bool {
	for _, s := range values {
		if s == v {
			return true
		}
	}
	return false
}
func (q *Queries) enqueueNotification(ctx context.Context, kind, id, transition, project string) error {
	rule, err := q.NotificationRule(ctx, project)
	if err != nil {
		return err
	}
	if !containsNotification(rule.Kinds, kind) {
		return nil
	}
	// Notices require explicit project opt-in, never global defaults.
	if kind == "notice" {
		rules, err := q.NotificationRules(ctx)
		if err != nil {
			return err
		}
		r, ok := rules[project]
		if project == "" || !ok || !containsNotification(r.Kinds, kind) {
			return nil
		}
	}
	ds, err := q.NotificationDestinations(ctx)
	if err != nil {
		return err
	}
	now := q.nowMs()
	due := now + 15000
	if rule.Immediate && (kind == "request" || kind == "approval") {
		due = now
	}
	for _, d := range ds {
		selected := d.Primary || d.Fanout
		if len(rule.Destinations) > 0 {
			selected = containsNotification(rule.Destinations, d.ID)
		}
		if !d.Enabled || !selected {
			continue
		}
		var count int
		if err := q.db.QueryRow(ctx, `SELECT count(*) FROM notification_jobs WHERE destination_id=$1`, d.ID).Scan(&count); err != nil {
			return err
		}
		if count >= 1000 {
			if err := q.writeNotificationLog(ctx, NotificationJob{ID: q.newID(), DestinationID: d.ID, Kind: kind, SourceID: id}, d.Label, "expired", 0, "queue_limit"); err != nil {
				return err
			}
			continue
		}
		if _, err := q.exec(ctx, `INSERT INTO notification_jobs(id,destination_id,kind,source_id,transition,project_id,created_at,due_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(kind,source_id,transition,destination_id) DO NOTHING`, q.newID(), d.ID, kind, id, transition, project, now, due); err != nil {
			return err
		}
	}
	return nil
}

// enqueueOwnerMessage excludes the inbox copies belonging to decisions.
func (q *Queries) enqueueOwnerMessage(ctx context.Context, m Message) error {
	if m.FromKind == FromSystem || m.ToLaneID != nil || m.RequestID != nil || m.Address != "owner" {
		return nil
	}
	var approval bool
	if err := q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM approvals WHERE id=$1)`, m.ID).Scan(&approval); err != nil {
		return err
	}
	if approval {
		return nil
	}
	project := ""
	if m.FromKind == FromSession {
		var p *string
		if err := q.db.QueryRow(ctx, `SELECT project_id FROM sessions WHERE lane_id=$1`, m.FromID).Scan(&p); err == nil && p != nil {
			project = *p
		}
	}
	return q.enqueueNotification(ctx, "message", m.ID, "created", project)
}
func (q *Queries) AcknowledgeNotification(ctx context.Context, kind, id string, actor Actor) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if kind != "request" && kind != "approval" {
			return invalid("unknown attention kind")
		}
		var exists bool
		table := "owner_requests"
		if kind == "approval" {
			table = "approvals"
		}
		if err := q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM `+table+` WHERE id=$1)`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		res, err := q.db.Exec(ctx, `INSERT INTO notification_attention(kind,source_id,seen_at) VALUES($1,$2,$3) ON CONFLICT(kind,source_id) DO NOTHING`, kind, id, q.nowMs())
		if err != nil {
			return err
		}
		if res.RowsAffected() == 0 {
			return nil
		}
		return q.emit(ctx, actor, "notification.seen", Subject{SubjectConsole, ConsoleSubjectID}, map[string]string{"kind": kind, "id": id})
	})
}

// approvalNotificationText names only launch metadata, never the prompt or other request content.
func (q *Queries) approvalNotificationText(ctx context.Context, a Approval) (string, error) {
	var launch struct {
		Name        string `json:"name"`
		Role        string `json:"role"`
		Handle      string `json:"handle"`
		MachineName string `json:"machine_name"`
	}
	if err := json.Unmarshal(a.Request, &launch); err != nil {
		return "", err
	}
	project, err := q.GetProject(ctx, a.ProjectID)
	if err != nil {
		return "", err
	}
	worker := launch.Name
	if a.Kind == ApprovalKindRelaunch {
		worker = launch.Handle
	}
	if worker == "" {
		worker = launch.Role
	}
	if worker == "" {
		worker = "worker"
	}
	machine := launch.MachineName
	if machine == "" {
		machine = "the selected machine"
	}
	verb := "Launch"
	if a.Kind == ApprovalKindRelaunch {
		verb = "Relaunch"
	}
	return fmt.Sprintf("%s %s for %s on %s is waiting for approval", verb, worker, project.Slug, machine), nil
}

// NotificationSource reads current attention and actionability immediately before every attempt.
func (q *Queries) NotificationSource(ctx context.Context, j NotificationJob) (text, sender string, active bool, err error) {
	var seen bool
	if err = q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notification_attention WHERE kind=$1 AND source_id=$2)`, j.Kind, j.SourceID).Scan(&seen); err != nil || seen {
		return
	}
	switch j.Kind {
	case "message":
		var m Message
		m, err = q.GetMessage(ctx, j.SourceID)
		if err == nil {
			text, sender, active = m.Body, m.FromKind, m.ReadAt == nil && m.State == MsgAdmitted
			if m.FromKind == FromSession {
				var role string
				if e := q.db.QueryRow(ctx, `SELECT role FROM sessions WHERE lane_id=$1`, m.FromID).Scan(&role); e == nil && role != "" {
					sender = role
				}
			}
		}
	case "request":
		var r Request
		r, err = q.GetRequest(ctx, j.SourceID)
		if err == nil {
			text, sender, active = r.Question, "session", r.State == RequestAtOwner && r.ExpiresAt > q.nowMs()
		}
	case "approval":
		var a Approval
		a, err = q.GetApproval(ctx, j.SourceID)
		if err == nil {
			text, err = q.approvalNotificationText(ctx, a)
			sender, active = "coordinator", a.State == ApprovalPending && a.ExpiresAt > q.nowMs()
		}
	case "notice":
		if fixed, ok := messageNotices[j.Transition]; ok {
			var m Message
			m, err = q.GetMessage(ctx, j.SourceID)
			if err == nil {
				text, sender, active = fixed, "console", m.ReadAt == nil && m.State == MsgAdmitted
			}
		} else if fixed, ok := guardNotices[j.Transition]; ok {
			// A budget guard notice has no source row: it stays active until sent.
			text, sender, active = fixed, "console", true
		} else {
			var exists bool
			err = q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE id=$1)`, j.SourceID).Scan(&exists)
			text = "A session failed"
			if j.Transition == "launch.dequeued" {
				text = "A queued launch expired"
			}
			sender, active = "console", exists
		}
	}
	if err == nil && active && (j.Kind == "request" || j.Kind == "approval") {
		// Reading the inbox message of an approval or a request ends its push. With approvals_in_inbox off the request
		// has no such message (owner_message_id is empty), and the push stays until it is decided. A hidden copy
		// clears the inbox badge without recording owner attention; its automatic read must not suppress the push.
		messageID := j.SourceID
		if j.Kind == "request" {
			r, e := q.GetRequest(ctx, j.SourceID)
			if e != nil {
				return "", "", false, e
			}
			messageID = ""
			if r.OwnerMessageID != nil {
				messageID = *r.OwnerMessageID
			}
		}
		if messageID != "" {
			message, e := q.GetMessage(ctx, messageID)
			hidden := message.State == MsgReplied && message.Reply != nil && *message.Reply == approvalCopyReply
			if e == nil && message.ReadAt != nil && !hidden {
				active = false
			} else if e != nil && !errors.Is(e, ErrNotFound) {
				err = e
			}
		}
	}
	if errors.Is(err, ErrNotFound) {
		err = nil
	}
	return
}
func (q *Queries) DueNotificationJobs(ctx context.Context, now int64) ([]NotificationJob, error) {
	rows, err := q.db.Query(ctx, `SELECT `+notificationJobCols+` FROM notification_jobs WHERE due_at<=$1 AND lease_until<=$1 ORDER BY due_at,id LIMIT 1000`, now)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanStruct[NotificationJob])
}
func (q *Queries) NextNotificationDue(ctx context.Context) (int64, error) {
	var due *int64
	err := q.db.QueryRow(ctx, `SELECT MIN(CASE WHEN lease_until>due_at THEN lease_until ELSE due_at END) FROM notification_jobs`).Scan(&due)
	if due == nil {
		return 0, err
	}
	return *due, err
}
func (q *Queries) ClaimNotificationJobs(ctx context.Context, jobs []NotificationJob, batch string, now int64) ([]NotificationJob, error) {
	var out []NotificationJob
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		for _, j := range jobs {
			rows, err := q.db.Query(ctx, `UPDATE notification_jobs SET lease_until=$2,batch_id=$3 WHERE id=$1 AND lease_until<=$4 RETURNING `+notificationJobCols, j.ID, now+60000, batch, now)
			if err != nil {
				return err
			}
			got, err := collect(rows, scanStruct[NotificationJob])
			if err != nil {
				return err
			}
			out = append(out, got...)
		}
		return nil
	})
	return out, err
}
func (q *Queries) HoldNotificationJob(ctx context.Context, j NotificationJob, label string, due int64) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		_, err := q.db.Exec(ctx, `UPDATE notification_jobs SET due_at=$2,lease_until=0 WHERE id=$1`, j.ID, due)
		if err != nil {
			return err
		}
		return q.writeNotificationLog(ctx, j, label, "held", 0, "")
	})
}
func (q *Queries) FinishNotificationJob(ctx context.Context, j NotificationJob, label, status string, httpStatus int, code string, retryAt int64) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if retryAt > 0 {
			first := j.FirstAttemptAt
			if first == 0 {
				first = q.nowMs()
			}
			if _, err := q.db.Exec(ctx, `UPDATE notification_jobs SET due_at=$2,lease_until=0,attempts=$3,first_attempt_at=$4 WHERE id=$1`, j.ID, retryAt, j.Attempts, first); err != nil {
				return err
			}
		} else {
			if _, err := q.db.Exec(ctx, `DELETE FROM notification_jobs WHERE id=$1`, j.ID); err != nil {
				return err
			}
		}
		return q.writeNotificationLog(ctx, j, label, status, httpStatus, code)
	})
}
func (q *Queries) writeNotificationLog(ctx context.Context, j NotificationJob, label, status string, httpStatus int, code string) error {
	batch := j.BatchID
	if batch == "" {
		batch = j.ID
	}
	_, err := q.exec(ctx, `INSERT INTO notification_log(id,delivery_id,destination_id,destination_label,kind,source_id,time,attempts,status,http_status,error_code) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, q.newID(), batch, j.DestinationID, label, j.Kind, j.SourceID, q.nowMs(), j.Attempts, status, httpStatus, code)
	return err
}
func (q *Queries) NotificationPace(ctx context.Context, id string, now int64, test bool) (bool, error) {
	col := "last_sent_at"
	if test {
		col = "last_test_at"
	}
	res, err := q.exec(ctx, `UPDATE notification_destinations SET `+col+`=$2 WHERE id=$1 AND (`+col+`=0 OR `+col+`<=$3)`, id, now, now-60000)
	return res.RowsAffected() > 0, err
}

type NotificationLogEntry struct {
	ID            string `db:"id" json:"id"`
	DeliveryID    string `db:"delivery_id" json:"delivery_id"`
	DestinationID string `db:"destination_id" json:"destination_id"`
	Label         string `db:"destination_label" json:"destination_label"`
	Kind          string `db:"kind" json:"kind"`
	SourceID      string `db:"source_id" json:"source_id"`
	Time          int64  `db:"time" json:"time"`
	Attempts      int    `db:"attempts" json:"attempts"`
	Status        string `db:"status" json:"status"`
	HTTPStatus    int    `db:"http_status" json:"http_status"`
	Code          string `db:"error_code" json:"error_code"`
}

func (q *Queries) NotificationLog(ctx context.Context, status, kind, destination string) ([]NotificationLogEntry, error) {
	rows, err := q.db.Query(ctx, `SELECT id,delivery_id,destination_id,destination_label,kind,source_id,time,attempts,status,http_status,error_code FROM notification_log WHERE ($1='' OR status=$1) AND ($2='' OR kind=$2) AND ($3='' OR destination_id=$3) ORDER BY time DESC,id DESC LIMIT 200`, status, kind, destination)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanStruct[NotificationLogEntry])
}
func (q *Queries) PruneNotificationLog(ctx context.Context) error {
	_, err := q.exec(ctx, `DELETE FROM notification_log WHERE time<$1`, q.nowMs()-30*24*time.Hour.Milliseconds())
	return err
}
func (q *Queries) NotificationCounts(ctx context.Context) (pending, failed int, err error) {
	err = q.db.QueryRow(ctx, `SELECT count(*) FROM notification_jobs`).Scan(&pending)
	if err == nil {
		err = q.db.QueryRow(ctx, `SELECT count(*) FROM notification_log WHERE status='failed'`).Scan(&failed)
	}
	return
}
func (q *Queries) NotificationEncryptedRecords(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	for _, table := range []string{"notification_destinations", "notification_secrets"} {
		rows, err := q.db.Query(ctx, `SELECT id,secret FROM `+table)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, secret string
			if err := rows.Scan(&id, &secret); err != nil {
				rows.Close()
				return nil, err
			}
			out[table+"/"+id] = secret
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
func (q *Queries) ReplaceNotificationCiphertext(ctx context.Context, table, id, secret string) error {
	if table != "notification_destinations" && table != "notification_secrets" {
		return fmt.Errorf("invalid encrypted table")
	}
	_, err := q.exec(ctx, `UPDATE `+table+` SET secret=$2 WHERE id=$1`, id, secret)
	return err
}

// messageNotices are the operational notices whose source is the console's inbox message to the owner, with the fixed
// text a notification shows for each: a notice's own text names lanes and machines, and never leaves the console.
var messageNotices = map[string]string{
	"restart_exhausted": "A standing role exhausted its restart budget",
	"worker_ended":      "A worker ended without a stop request",
	"worker_dialog":     "A worker waits on a dialog before its first prompt",
}

// AboutInbox reports whether the job's source is a message of the owner's inbox: a message, or a notice whose source
// is the console's inbox message. Requests, approvals and the event notices (a failed session, an expired launch) stay
// active whatever the inbox's read state.
func (j NotificationJob) AboutInbox() bool {
	if j.Kind == "message" {
		return true
	}
	_, ok := messageNotices[j.Transition]
	return j.Kind == "notice" && ok
}

// OperationalNotification puts only explicitly selected system notices in the project alert stream.
func (q *Queries) OperationalNotification(ctx context.Context, project, source, transition string) error {
	return q.enqueueNotification(ctx, "notice", source, transition, project)
}

// PrepareNotificationPayload freezes an encrypted, bounded batch until its source membership changes.
func (q *Queries) PrepareNotificationPayload(ctx context.Context, jobs []NotificationJob, payload string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		for _, j := range jobs {
			if _, err := q.db.Exec(ctx, `UPDATE notification_jobs SET payload=$2 WHERE id=$1`, j.ID, payload); err != nil {
				return err
			}
		}
		return nil
	})
}

// PreparedNotificationJobs are the bounded encrypted payloads rotation must preserve.
func (q *Queries) PreparedNotificationJobs(ctx context.Context) ([]NotificationJob, error) {
	rows, err := q.db.Query(ctx, `SELECT `+notificationJobCols+` FROM notification_jobs WHERE payload<>''`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanStruct[NotificationJob])
}
func (q *Queries) ReplaceNotificationPayload(ctx context.Context, id, payload string) error {
	_, err := q.exec(ctx, `UPDATE notification_jobs SET payload=$2 WHERE id=$1`, id, payload)
	return err
}

// BeginNotificationAttempt records an attempt before the network call, so a crash cannot reset the attempt budget.
func (q *Queries) BeginNotificationAttempt(ctx context.Context, jobs []NotificationJob, now int64) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		for _, j := range jobs {
			if _, err := q.db.Exec(ctx, `UPDATE notification_jobs SET attempts=attempts+1,first_attempt_at=CASE WHEN first_attempt_at=0 THEN $2 ELSE first_attempt_at END WHERE id=$1`, j.ID, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// NotificationLastResult is metadata only; the destination index bounds the lookup.
func (q *Queries) NotificationLastResult(ctx context.Context, id string) (NotificationLogEntry, error) {
	return queryOne[NotificationLogEntry](ctx, q.db, `SELECT id,delivery_id,destination_id,destination_label,kind,source_id,time,attempts,status,http_status,error_code FROM notification_log WHERE destination_id=$1 ORDER BY time DESC,id DESC LIMIT 1`, id)
}

// ResetNotificationCredentials discards encrypted configuration, cascading devices and jobs.
// Metadata and attention acknowledgements remain, but stale destination selections do not.
func (q *Queries) ResetNotificationCredentials(ctx context.Context, actor Actor) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		for _, table := range []string{"notification_destinations", "notification_secrets", "notification_rules"} {
			if _, err := q.db.Exec(ctx, "DELETE FROM "+table); err != nil {
				return err
			}
		}
		return q.emit(ctx, actor, "notification.reset", Subject{SubjectConsole, ConsoleSubjectID}, nil)
	})
}
