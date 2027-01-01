// Package journal is atcd's durable event queue: a SQLite file at ~/.local/state/atcd/journal.db that holds every
// event until the console confirms it (worker-protocol.md, "Event upload"; metrics.md, "Buffering when the
// console is unreachable").
//
// An event is journaled before it is uploaded, so an absent console costs disk and not progress. The journal
// numbers events with the machine's own sequence, which never goes back and never has a gap: the console
// stores a batch only when it starts right after its high-water mark, and skips what it already holds.
// Three things keep the sequence gapless when something is lost:
//
//   - rollups that wait too long for an absent console are replaced by dropped markers that keep their seq
//     and ID (EnforceRollupCap);
//   - a gap the console reports below what the journal still holds is filled with markers (FillGap);
//   - an event that can never be sent is replaced by a marker as well (Neutralize).
//
// The journal also records which desired-state items were applied, so a repeat after a restart does nothing
// (Applied, MarkApplied).
package journal

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite" // the pure Go SQLite driver, so the binaries build without cgo

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The limits of metrics.md, "Buffering when the console is unreachable", and the retention of confirmed events
// of worker-protocol.md, "Event upload".
const (
	// DefaultRollupMaxAge is how long a rollup that no console confirmed is kept.
	DefaultRollupMaxAge = 7 * 24 * time.Hour
	// DefaultRollupMaxBytes is how much payload unconfirmed rollups may hold together.
	DefaultRollupMaxBytes = 50 << 20
	// DefaultConfirmedRetention is how long a confirmed event stays before it is deleted.
	DefaultConfirmedRetention = 24 * time.Hour
)

// schemaVersion is the version this build writes in the file's user_version.
const schemaVersion = 1

const schema = `
CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value NOT NULL
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS events (
	seq          INTEGER PRIMARY KEY,
	id           TEXT NOT NULL UNIQUE,
	type         TEXT NOT NULL,
	occurred_at  INTEGER NOT NULL,
	lane_id      TEXT NOT NULL DEFAULT '',
	generation   INTEGER NOT NULL DEFAULT 0,
	data         BLOB NOT NULL,
	epoch        INTEGER NOT NULL DEFAULT 0,
	rollup       INTEGER NOT NULL DEFAULT 0,
	confirmed_at INTEGER
);
CREATE INDEX IF NOT EXISTS events_rollup ON events (seq) WHERE rollup = 1 AND confirmed_at IS NULL;
CREATE INDEX IF NOT EXISTS events_confirmed ON events (confirmed_at) WHERE confirmed_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS applied (
	key        TEXT PRIMARY KEY,
	outcome    TEXT NOT NULL,
	applied_at INTEGER NOT NULL
) WITHOUT ROWID;
`

const (
	keyLastSeq   = "last_seq"
	keyMachineID = "machine_id"
	// keyAdopted is 1 once a session has opened with this journal.
	keyAdopted = "adopted"
)

// Entry is an event as its producer describes it. The journal adds the sequence number and the ID.
type Entry struct {
	Type       string
	OccurredAt int64 // epoch milliseconds
	LaneID     string
	Generation int
	Data       json.RawMessage
	// Epoch is the session epoch the event was journaled under. It stays in the journal.
	Epoch int64
	// ID is the event's ID when its producer chose it, so that journaling the same event again is no second event:
	// a report kept on disk until it is journaled (terminal.md, "Exit reports"). Empty means a new ID.
	ID string
}

// Stats says what the journal holds.
type Stats struct {
	// LastSeq is the newest sequence number ever given.
	LastSeq int64
	// Pending is how many events the console has not confirmed.
	Pending int64
	// RollupBytes is the payload that unconfirmed rollups hold.
	RollupBytes int64
}

// Journal is atcd's event journal. It is safe for concurrent use.
type Journal struct {
	db        *sql.DB
	now       func() time.Time
	maxAge    time.Duration
	maxBytes  int64
	retention time.Duration
}

// Option adjusts a Journal.
type Option func(*Journal)

// WithClock sets the clock of the journal, for tests.
func WithClock(now func() time.Time) Option { return func(j *Journal) { j.now = now } }

// WithRollupCap sets how long and how much unconfirmed rollups are kept.
func WithRollupCap(maxAge time.Duration, maxBytes int64) Option {
	return func(j *Journal) { j.maxAge, j.maxBytes = maxAge, maxBytes }
}

// WithConfirmedRetention sets how long a confirmed event stays.
func WithConfirmedRetention(d time.Duration) Option { return func(j *Journal) { j.retention = d } }

// Open opens the journal at path, creating the file with mode 0600 when it is not there. It refuses a file
// that a newer atcd wrote.
func Open(path string, options ...Option) (*Journal, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create the journal: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("create the journal: %w", err)
	}
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, fmt.Errorf("open the journal: %w", err)
	}
	// One connection serializes every writer, which is all a journal with one process needs.
	db.SetMaxOpenConns(1)
	j := &Journal{
		db: db, now: time.Now,
		maxAge: DefaultRollupMaxAge, maxBytes: DefaultRollupMaxBytes, retention: DefaultConfirmedRetention,
	}
	for _, option := range options {
		option(j)
	}
	if err := j.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return j, nil
}

// dsn is the connection string of a journal file: write-ahead logging, a full sync on every commit (an event
// that Append returned survives a power cut), a wait for a reader of another tool instead of an error, and
// immediate transactions.
func dsn(path string) string {
	escaped := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(path)
	query := url.Values{
		"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)"},
		"_txlock": {"immediate"},
	}
	return "file:" + escaped + "?" + query.Encode()
}

func (j *Journal) migrate(ctx context.Context) error {
	var version int
	if err := j.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read the journal version: %w", err)
	}
	if version > schemaVersion {
		return fmt.Errorf("the journal was written by a newer atcd (version %d, this build reads %d)", version, schemaVersion)
	}
	if _, err := j.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("create the journal's tables: %w", err)
	}
	if _, err := j.db.ExecContext(ctx, `INSERT OR IGNORE INTO meta (key, value) VALUES (?, 0)`, keyLastSeq); err != nil {
		return fmt.Errorf("initialize the journal: %w", err)
	}
	if _, err := j.db.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
		return fmt.Errorf("record the journal version: %w", err)
	}
	return nil
}

// Close closes the journal.
func (j *Journal) Close() error { return j.db.Close() }

// tx runs fn in a transaction and commits it when fn returns nil.
func (j *Journal) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// isRollup says whether an event is a usage.minute rollup that a dropped marker can replace.
func isRollup(eventType string, data []byte) bool {
	if eventType != protocol.EventUsageMinute {
		return false
	}
	var minute struct {
		Dropped bool `json:"dropped"`
	}
	return json.Unmarshal(data, &minute) == nil && !minute.Dropped
}

// Append journals an event under the next sequence number and returns it as it will be uploaded.
func (j *Journal) Append(ctx context.Context, e Entry) (protocol.Event, error) {
	if len(e.Data) == 0 {
		return protocol.Event{}, errors.New("an event has data")
	}
	// A null character in a payload would make the whole upload batch `400 invalid` (worker-protocol.md, "Conventions").
	e.Data = protocol.ScrubNUL(e.Data)
	event := protocol.Event{
		ID: protocol.NewULIDAt(j.now()), Type: e.Type, OccurredAt: e.OccurredAt,
		LaneID: protocol.NullString(e.LaneID), Generation: e.Generation, Data: e.Data,
	}
	if e.ID != "" {
		event.ID = e.ID
	}
	rollup := isRollup(e.Type, e.Data)
	err := j.tx(ctx, func(tx *sql.Tx) error {
		if e.ID != "" {
			// An event journaled before under this ID is the same event: it keeps its number.
			var seq int64
			err := tx.QueryRowContext(ctx, `SELECT seq FROM events WHERE id = ?`, e.ID).Scan(&seq)
			if err == nil {
				event.Seq = seq
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		var last int64
		if err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, keyLastSeq).Scan(&last); err != nil {
			return err
		}
		event.Seq = last + 1
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO events (seq, id, type, occurred_at, lane_id, generation, data, epoch, rollup) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			event.Seq, event.ID, event.Type, event.OccurredAt, e.LaneID, e.Generation, []byte(e.Data), e.Epoch, rollup,
		); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE meta SET value = ? WHERE key = ?`, event.Seq, keyLastSeq)
		return err
	})
	if err != nil {
		return protocol.Event{}, fmt.Errorf("journal %s: %w", e.Type, err)
	}
	return event, nil
}

// ErrOtherMachine says the journal belongs to another machine: it was written under a machine ID that is not the
// one this atcd joined as.
var ErrOtherMachine = errors.New("the journal belongs to another machine")

// Bind ties the journal to a machine, on first use, and refuses it afterwards when another machine asks. The
// events of a machine that the owner revoked and joined again as must not reach the new one, which the console
// knows by another ID.
func (j *Journal) Bind(ctx context.Context, machineID string) error {
	var current string
	err := j.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, keyMachineID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := j.db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)`, keyMachineID, machineID); err != nil {
			return fmt.Errorf("bind the journal: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("bind the journal: %w", err)
	}
	if current != machineID {
		return ErrOtherMachine
	}
	return nil
}

// MoveAside renames a journal file, and the files SQLite keeps beside it, so that a new journal can take its place
// and the old one stays for the owner to read. It returns the new name of the journal.
func MoveAside(path, suffix string) (string, error) {
	aside := path + "." + suffix
	for _, tail := range []string{"", "-wal", "-shm"} {
		err := os.Rename(path+tail, aside+tail)
		if errors.Is(err, os.ErrNotExist) && tail != "" {
			continue // SQLite keeps these two beside the file only while it has something to say
		}
		if err != nil {
			return "", fmt.Errorf("move %s aside: %w", path+tail, err)
		}
	}
	return aside, nil
}

// Seed makes the journal's numbering follow the console's high-water mark at session open.
//
// A journal that was wiped, or restored from an older copy, would otherwise number new events below the mark, and
// the console would skip them as already processed. So the next sequence number is always above the mark. And
// when the journal has never had a session, every event in it was journaled before the first session opened (a
// discovery that starts before the link does) and none was ever sent, so Seed renumbers them above the mark too:
// the spec has such a journal start at the mark plus one.
func (j *Journal) Seed(ctx context.Context, highWater int64) error {
	err := j.tx(ctx, func(tx *sql.Tx) error {
		var adopted int64
		err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, keyAdopted).Scan(&adopted)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if adopted == 0 && highWater > 0 {
			// Two steps through negative numbers, because a primary key cannot move onto one that is taken.
			if _, err := tx.ExecContext(ctx, `UPDATE events SET seq = -(seq + ?)`, highWater); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE events SET seq = -seq WHERE seq < 0`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE meta SET value = value + ? WHERE key = ?`, highWater, keyLastSeq); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE meta SET value = ? WHERE key = ? AND value < ?`, highWater, keyLastSeq, highWater); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, 1) ON CONFLICT (key) DO UPDATE SET value = 1`, keyAdopted)
		return err
	})
	if err != nil {
		return fmt.Errorf("seed the journal: %w", err)
	}
	return nil
}

// Pending returns the events after seq `after`, in ascending order, at most limit of them and, after the
// first, no more than maxBytes of payload together, so that a batch fits a request body.
func (j *Journal) Pending(ctx context.Context, after int64, limit, maxBytes int) ([]protocol.Event, error) {
	rows, err := j.db.QueryContext(ctx,
		`SELECT seq, id, type, occurred_at, lane_id, generation, data FROM events WHERE seq > ? ORDER BY seq LIMIT ?`, after, limit)
	if err != nil {
		return nil, fmt.Errorf("read the journal: %w", err)
	}
	defer rows.Close()
	var events []protocol.Event
	size := 0
	for rows.Next() {
		var (
			e    protocol.Event
			lane string
			data []byte
		)
		if err := rows.Scan(&e.Seq, &e.ID, &e.Type, &e.OccurredAt, &lane, &e.Generation, &data); err != nil {
			return nil, fmt.Errorf("read the journal: %w", err)
		}
		if len(events) > 0 && size+len(data) > maxBytes {
			break
		}
		e.LaneID, e.Data = protocol.NullString(lane), bytes.Clone(data)
		size += len(data)
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the journal: %w", err)
	}
	return events, nil
}

// Head returns the sequence number of the newest event in the journal, 0 when it holds none.
func (j *Journal) Head(ctx context.Context) (int64, error) {
	var head sql.NullInt64
	if err := j.db.QueryRowContext(ctx, `SELECT MAX(seq) FROM events`).Scan(&head); err != nil {
		return 0, fmt.Errorf("read the journal: %w", err)
	}
	return head.Int64, nil
}

// Confirm records the console's high-water mark: every event up to it is confirmed, and none above it is. It
// also takes back a confirmation the console no longer holds, for a console restored from a backup.
func (j *Journal) Confirm(ctx context.Context, highWater int64) error {
	now := j.now().UnixMilli()
	err := j.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE events SET confirmed_at = ? WHERE seq <= ? AND confirmed_at IS NULL`, now, highWater); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE events SET confirmed_at = NULL WHERE seq > ? AND confirmed_at IS NOT NULL`, highWater)
		return err
	})
	if err != nil {
		return fmt.Errorf("confirm events: %w", err)
	}
	return nil
}

// Prune deletes the events that were confirmed longer ago than the retention, and says how many.
func (j *Journal) Prune(ctx context.Context) (int64, error) {
	cutoff := j.now().Add(-j.retention).UnixMilli()
	result, err := j.db.ExecContext(ctx, `DELETE FROM events WHERE confirmed_at IS NOT NULL AND confirmed_at < ?`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune the journal: %w", err)
	}
	return result.RowsAffected()
}

// marker returns the payload of a dropped rollup: it names only the minute the rollup covered.
func marker(minuteAt int64) json.RawMessage {
	data, _ := json.Marshal(protocol.UsageMinute{MinuteAt: minuteAt, Dropped: true})
	return data
}

// minuteOf returns the start of the UTC minute that holds an epoch millisecond time.
func minuteOf(ms int64) int64 { return ms - ms%60_000 }

// dropBatch is how many rollups one pass of EnforceRollupCap replaces.
const dropBatch = 500

// EnforceRollupCap replaces the rollups that no console confirmed within the cap with dropped markers, oldest
// first: those older than the cap's age, and then as many as it takes to bring the payload that remains under
// the cap's size. Other events are never dropped. A marker keeps its seq and ID, so the sequence stays gapless;
// the console counts it toward its high-water mark, applies nothing, and shows the gap in its charts. It says
// how many rollups it replaced.
func (j *Journal) EnforceRollupCap(ctx context.Context) (int, error) {
	dropped := 0
	cutoff := j.now().Add(-j.maxAge).UnixMilli()
	for {
		n, err := j.dropRollups(ctx, `occurred_at < ?`, cutoff)
		dropped += n
		if err != nil {
			return dropped, err
		}
		if n < dropBatch {
			break
		}
	}
	cut, err := j.sizeCutoff(ctx)
	if err != nil || cut == 0 {
		return dropped, err
	}
	for {
		n, err := j.dropRollups(ctx, `seq <= ?`, cut)
		dropped += n
		if err != nil {
			return dropped, err
		}
		if n < dropBatch {
			return dropped, nil
		}
	}
}

// sizeCutoff returns the newest seq among the oldest unconfirmed rollups that must go for the rest to fit the
// size cap, or 0 when they fit already.
func (j *Journal) sizeCutoff(ctx context.Context) (int64, error) {
	rows, err := j.db.QueryContext(ctx, `SELECT seq, length(data) FROM events WHERE rollup = 1 AND confirmed_at IS NULL ORDER BY seq`)
	if err != nil {
		return 0, fmt.Errorf("measure the rollups: %w", err)
	}
	defer rows.Close()
	type sized struct{ seq, size int64 }
	var all []sized
	var total int64
	for rows.Next() {
		var s sized
		if err := rows.Scan(&s.seq, &s.size); err != nil {
			return 0, fmt.Errorf("measure the rollups: %w", err)
		}
		all = append(all, s)
		total += s.size
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("measure the rollups: %w", err)
	}
	var cut int64
	for _, s := range all {
		if total <= j.maxBytes {
			break
		}
		total -= s.size
		cut = s.seq
	}
	return cut, nil
}

// dropRollups replaces the oldest unconfirmed rollups that match a condition with markers.
func (j *Journal) dropRollups(ctx context.Context, condition string, arg any) (int, error) {
	type victim struct {
		seq      int64
		minuteAt int64
	}
	var victims []victim
	err := j.tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT seq, occurred_at, data FROM events WHERE rollup = 1 AND confirmed_at IS NULL AND `+condition+` ORDER BY seq LIMIT ?`,
			arg, dropBatch)
		if err != nil {
			return err
		}
		for rows.Next() {
			var (
				v          victim
				occurredAt int64
				data       []byte
			)
			if err := rows.Scan(&v.seq, &occurredAt, &data); err != nil {
				_ = rows.Close()
				return err
			}
			var minute protocol.UsageMinute
			if json.Unmarshal(data, &minute) == nil && minute.MinuteAt > 0 {
				v.minuteAt = minute.MinuteAt
			} else {
				v.minuteAt = minuteOf(occurredAt)
			}
			victims = append(victims, v)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, v := range victims {
			if _, err := tx.ExecContext(ctx, `UPDATE events SET data = ?, rollup = 0 WHERE seq = ?`, []byte(marker(v.minuteAt)), v.seq); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("drop rollups: %w", err)
	}
	return len(victims), nil
}

// Neutralize replaces one event that can never be sent (it is larger than a request may be) with a dropped
// marker that keeps its seq and ID, so that the events after it can be sent. The event's content is lost.
func (j *Journal) Neutralize(ctx context.Context, seq int64) error {
	var occurredAt int64
	if err := j.db.QueryRowContext(ctx, `SELECT occurred_at FROM events WHERE seq = ?`, seq).Scan(&occurredAt); err != nil {
		return fmt.Errorf("neutralize event %d: %w", seq, err)
	}
	_, err := j.db.ExecContext(ctx,
		`UPDATE events SET type = ?, lane_id = '', generation = 0, data = ?, rollup = 0 WHERE seq = ?`,
		protocol.EventUsageMinute, []byte(marker(minuteOf(occurredAt))), seq)
	if err != nil {
		return fmt.Errorf("neutralize event %d: %w", seq, err)
	}
	return nil
}

// FillGap writes dropped markers for the sequence numbers from..to, which the journal no longer holds and the
// console has not stored, so that a console restored from a backup older than the journal's retention does not
// wait for events that are gone for good.
func (j *Journal) FillGap(ctx context.Context, from, to int64) error {
	if to < from {
		return nil
	}
	now := j.now()
	minute := marker(minuteOf(now.UnixMilli()))
	err := j.tx(ctx, func(tx *sql.Tx) error {
		for seq := from; seq <= to; seq++ {
			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO events (seq, id, type, occurred_at, data) VALUES (?, ?, ?, ?, ?)`,
				seq, protocol.NewULIDAt(now), protocol.EventUsageMinute, now.UnixMilli(), []byte(minute)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("fill the gap %d..%d: %w", from, to, err)
	}
	return nil
}

// Stats reports what the journal holds.
func (j *Journal) Stats(ctx context.Context) (Stats, error) {
	var s Stats
	queries := []struct {
		sql  string
		into *int64
	}{
		{`SELECT value FROM meta WHERE key = '` + keyLastSeq + `'`, &s.LastSeq},
		{`SELECT COUNT(*) FROM events WHERE confirmed_at IS NULL`, &s.Pending},
		{`SELECT COALESCE(SUM(length(data)), 0) FROM events WHERE rollup = 1 AND confirmed_at IS NULL`, &s.RollupBytes},
	}
	for _, q := range queries {
		if err := j.db.QueryRowContext(ctx, q.sql).Scan(q.into); err != nil {
			return Stats{}, fmt.Errorf("read the journal: %w", err)
		}
	}
	return s, nil
}

// Applied returns the outcome recorded for an applied item's key, and whether there is one.
func (j *Journal) Applied(ctx context.Context, key string) (string, bool, error) {
	var outcome string
	err := j.db.QueryRowContext(ctx, `SELECT outcome FROM applied WHERE key = ?`, key).Scan(&outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read applied items: %w", err)
	}
	return outcome, true, nil
}

// MarkApplied records the outcome of an item, keyed as desired state keys it (a launch ID, a lane ID and
// generation, a message ID or a relay ID). The first outcome stays: a second call does not replace it.
func (j *Journal) MarkApplied(ctx context.Context, key, outcome string) error {
	_, err := j.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO applied (key, outcome, applied_at) VALUES (?, ?, ?)`, key, outcome, j.now().UnixMilli())
	if err != nil {
		return fmt.Errorf("record an applied item: %w", err)
	}
	return nil
}
