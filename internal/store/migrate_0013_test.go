package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Migration 0013 creates terminals and widens the subject kinds of events once, for terminal, schedule and request.
func TestMigrate0013WidensTheSubjectKinds(t *testing.T) {
	storetest.RequirePostgres(t, "it checks Postgres migration 0013 on data")
	s := storetest.OpenUnmigrated(t)
	ctx := context.Background()
	migrateTo(t, s, 12, "session_handles")
	url := s.DatabaseURL()
	rawExec(t, url, `INSERT INTO events (id, type, actor_kind, actor_id, subject_kind, subject_id, recorded_at)
		VALUES ('01JE0000000000000000EVENT1', 'machine.revoked', 'owner', 'o', 'machine', 'm', 1)`)
	migrateTo(t, s, 13, "terminals")
	c := connect(t, url)
	for i, kind := range []string{"terminal", "schedule", "request", "machine", "console"} {
		if _, err := c.Exec(ctx, `INSERT INTO events (id, type, actor_kind, actor_id, subject_kind, subject_id, recorded_at)
			VALUES ($1, 'x.y', 'system', 'console', $2, 's', 1)`, protocol.EncodeULID(int64(i+1), [10]byte{9}), kind); err != nil {
			t.Errorf("subject kind %s: %v", kind, err)
		}
	}
	if _, err := c.Exec(ctx, `INSERT INTO events (id, type, actor_kind, actor_id, subject_kind, subject_id, recorded_at)
		VALUES ($1, 'x.y', 'system', 'console', 'bogus', 's', 1)`, protocol.NewULID()); err == nil {
		t.Error("an unknown subject kind was accepted")
	}
	var n int
	if err := c.QueryRow(ctx, "SELECT count(*) FROM events WHERE id = '01JE0000000000000000EVENT1'").Scan(&n); err != nil || n != 1 {
		t.Errorf("the stored event: %d, %v", n, err)
	}
	rawExec(t, url, `INSERT INTO machines (id, name, created_at, updated_at) VALUES ('01JE0000000000000000000ALF', 'alpha', 1, 1)`)
	rawExec(t, url, `INSERT INTO terminals (id, machine_id, state, requested_at, expires_at, created_at, updated_at)
		VALUES ('01JG0000000000000000000T01', '01JE0000000000000000000ALF', 'pending', 1, 2, 1, 1)`)
	if _, err := c.Exec(ctx, `UPDATE terminals SET state = 'gone'`); err == nil {
		t.Error("an unknown terminal state was accepted")
	}
}

// Migration 0014 adds the coordinator's restart resume, Resume here's link and the launch-rate index, and lets an
// approval be a relaunch.
func TestMigrate0014TakesTheRelaunchApproval(t *testing.T) {
	storetest.RequirePostgres(t, "it checks Postgres migration 0014 on data")
	s := storetest.OpenUnmigrated(t)
	ctx := context.Background()
	migrateTo(t, s, 13, "terminals")
	url := s.DatabaseURL()
	rawExec(t, url, `INSERT INTO projects (id, slug, name, created_at, updated_at) VALUES ('01JE000000000000000000000A', 'codeatc', 'CodeATC', 1, 1)`)
	rawExec(t, url, `INSERT INTO approvals (id, project_id, kind, launch_id, request, state, created_at, expires_at)
		VALUES ('01JE0000000000000000APPR01', '01JE000000000000000000000A', 'launch', '01JE0000000000000000LAUN01', '{}', 'pending', 1, 2)`)
	migrateTo(t, s, 14, "session_resume")
	c := connect(t, url)
	if _, err := c.Exec(ctx, `INSERT INTO approvals (id, project_id, kind, launch_id, request, state, created_at, expires_at)
		VALUES ('01JE0000000000000000APPR02', '01JE000000000000000000000A', 'relaunch', '01JE0000000000000000LAUN02', '{}', 'pending', 1, 2)`); err != nil {
		t.Errorf("a relaunch approval: %v", err)
	}
	if _, err := c.Exec(ctx, `UPDATE approvals SET kind = 'resume'`); err == nil {
		t.Error("an unknown approval kind was accepted")
	}
	var resume bool
	if err := c.QueryRow(ctx, "SELECT coordinator_restart_resume FROM projects").Scan(&resume); err != nil || resume {
		t.Errorf("coordinator_restart_resume = %v, %v; want false", resume, err)
	}
	var indexes int
	if err := c.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE indexname IN ('sessions_resumed_from', 'session_generations_started')`).Scan(&indexes); err != nil || indexes != 2 {
		t.Errorf("indexes = %d, %v", indexes, err)
	}
}

// Migration 0015 keeps the messages and attachments there are, and stores a markdown and an HTML attachment and an
// owner request.
func TestMigrate0015KeepsMessagesAndTakesMarkdownAndHTML(t *testing.T) {
	storetest.RequirePostgres(t, "it checks Postgres migration 0015 on data")
	s := storetest.OpenUnmigrated(t)
	ctx := context.Background()
	migrateTo(t, s, 14, "session_resume")
	url := s.DatabaseURL()
	rawExec(t, url, `INSERT INTO machines (id, name, created_at, updated_at) VALUES ('01JE0000000000000000000ALF', 'alpha', 1, 1)`)
	rawExec(t, url, `INSERT INTO sessions (lane_id, handle, handle_set_at, machine_id, provider, kind, role, state, state_at, created_at, updated_at)
		VALUES ('01JE00000000000000000LANE1', 'alpha-driven-1', 1, '01JE0000000000000000000ALF', 'claude', 'observed', 'driven', 'idle', 1, 1, 1)`)
	rawExec(t, url, `INSERT INTO messages (id, address, thread_id, from_kind, from_id, sender_seq, kind, body, created_at, stale_at, expires_at, state, updated_at)
		VALUES ('01JE0000000000000000MSG001', 'owner', '01JE0000000000000000MSG001', 'session', '01JE00000000000000000LANE1', 1, 'notice', 'hello', 1, 2, 3, 'admitted', 1)`)
	sha := strings.Repeat("a", 64)
	rawExec(t, url, `INSERT INTO attachments (id, message_id, filename, media_type, size_bytes, sha256, uploaded_by_kind, uploaded_by_id, created_at, expires_at)
		VALUES ('01JE0000000000000000ATT001', '01JE0000000000000000MSG001', 'shot.png', 'image/png', 10, $1, 'session', '01JE00000000000000000LANE1', 1, 2)`, sha)
	migrateTo(t, s, 15, "owner_requests")
	c := connect(t, url)
	var body string
	var request *string
	if err := c.QueryRow(ctx, "SELECT body, request_id FROM messages WHERE id = '01JE0000000000000000MSG001'").Scan(&body, &request); err != nil || body != "hello" || request != nil {
		t.Errorf("the message: %q %v, %v", body, request, err)
	}
	var media string
	if err := c.QueryRow(ctx, "SELECT media_type FROM attachments WHERE id = '01JE0000000000000000ATT001'").Scan(&media); err != nil || media != "image/png" {
		t.Errorf("the attachment: %q, %v", media, err)
	}
	if _, err := c.Exec(ctx, `INSERT INTO owner_requests (id, asker_lane_id, asker_generation, kind, question, options, state, created_at, expires_at, updated_at)
		VALUES ('01JE0000000000000000REQ001', '01JE00000000000000000LANE1', 1, 'decision', 'Which?', '["a","b"]', 'at_owner', 1, 2, 1)`); err != nil {
		t.Fatalf("a request: %v", err)
	}
	for i, typ := range []string{"text/markdown", "text/html"} {
		if _, err := c.Exec(ctx, `INSERT INTO attachments (id, request_id, filename, media_type, size_bytes, sha256, uploaded_by_kind, uploaded_by_id, created_at, expires_at)
			VALUES ($1, '01JE0000000000000000REQ001', 'f', $2, 10, $3, 'session', '01JE00000000000000000LANE1', 1, 2)`,
			protocol.EncodeULID(int64(i+1), [10]byte{7}), typ, sha); err != nil {
			t.Errorf("a %s attachment: %v", typ, err)
		}
	}
	if _, err := c.Exec(ctx, `INSERT INTO attachments (id, filename, media_type, size_bytes, sha256, uploaded_by_kind, uploaded_by_id, created_at, expires_at)
		VALUES ($1, 'f', 'text/x-script', 10, $2, 'session', 'x', 1, 2)`, protocol.NewULID(), sha); err == nil {
		t.Error("an unknown media type was accepted")
	}
	if _, err := c.Exec(ctx, `UPDATE messages SET request_id = '01JE0000000000000000REQ001'`); err != nil {
		t.Errorf("a message's request: %v", err)
	}
}
