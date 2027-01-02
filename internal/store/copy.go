package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// copyOrder is every table of the schema but schema_migrations, parents before children (data-model.md, Moving
// between backends). A test checks that it names every table.
var copyOrder = []string{
	"machines", "join_grants", "projects", "repositories", "repository_checkouts", "console_settings", "owner_sessions",
	"subscriptions", "subscription_keys", "machine_subscriptions", "subscription_secrets", "usage_subscription_daily",
	"schedules", "sessions", "session_generations", "session_usage", "approvals", "owner_requests", "messages",
	"idle_worker_watches", "terminals", "file_deliveries", "attachments", "annotations", "pending_commands", "self_commands", "schedule_runs", "project_roles", "folders", "folder_paths", "workstreams",
	"project_work", "events", "usage_minute", "usage_session", "usage_slot", "usage_slot_cutover", "usage_legacy_day", "usage_daily", "usage_daily_project", "provider_windows",
	"handle_counters", "launch_queue",
	"notification_destinations", "notification_devices", "notification_rules", "notification_secrets", "notification_attention", "notification_jobs", "notification_log",
}

// copyLater are the foreign keys no table order satisfies: a table's reference to a later table or to itself. The copy
// writes them NULL and sets them once every row is in. Each is nullable. The key is the table, then its primary key.
var copyLater = map[string]struct {
	key  string
	cols []string
}{
	"projects": {"id", []string{"home_repository_id"}},
	"sessions": {"lane_id", []string{"coordinator_lane_id", "resumed_from_lane_id", "parent_lane_id", "stream_id"}},
	"messages": {"id", []string{"reply_to"}},
}

// arrayColumns are the TEXT[] columns of Postgres, JSON arrays on SQLite.
var arrayColumns = map[string]bool{
	"projects.allowed_machine_ids": true, "sessions.warnings": true, "usage_session.models": true,
	"project_roles.folder_ids": true, "workstreams.paths": true, "projects.stream_skip": true,
}

// ErrNotEmpty is a copy's destination that holds rows.
var ErrNotEmpty = errors.New("the destination database is not empty")

// ErrVersionMismatch is a copy's source whose migrations are not this binary's.
var ErrVersionMismatch = errors.New("the source database is not at this binary's migrations")

// Copy copies every table of src into dst (data-model.md, Moving between backends): it migrates dst, refuses a src
// whose applied migrations are not exactly the binary's and a dst with any row, then copies in one transaction on
// dst, reading src in one transaction, and moves dst's counters past the values copied. It returns the rows copied
// per table. Both stores must be the only users of their databases.
func Copy(ctx context.Context, src, dst *Store) (map[string]int64, error) {
	if err := src.checkVersions(ctx); err != nil {
		return nil, err
	}
	if err := dst.Migrate(ctx); err != nil {
		return nil, fmt.Errorf("store: copy: migrate the destination: %w", err)
	}
	for _, table := range copyOrder {
		var held bool
		if err := dst.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+table+")").Scan(&held); err != nil {
			return nil, fmt.Errorf("store: copy: %s: %w", table, err)
		}
		if held {
			return nil, fmt.Errorf("store: copy: %w: %s has rows", ErrNotEmpty, table)
		}
	}
	opts := &sql.TxOptions{ReadOnly: true}
	if src.dialect.name == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	srcTx, err := src.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("store: copy: read the source: %w", err)
	}
	defer func() { _ = srcTx.Rollback() }()
	from := conn{r: srcTx, d: src.dialect}
	counts := map[string]int64{}
	err = dst.begin.run(ctx, func(ctx context.Context, to conn) error {
		later := map[string][][]any{} // table to (key, values...) rows to set at the end
		for _, table := range copyOrder {
			n, rest, err := copyTable(ctx, from, to, table)
			if err != nil {
				return fmt.Errorf("store: copy: %s: %w", table, err)
			}
			counts[table], later[table] = n, rest
		}
		for table, rows := range later {
			l := copyLater[table]
			for _, r := range rows {
				var set []string
				for i, c := range l.cols {
					set = append(set, c+" = $"+strconv.Itoa(i+2))
				}
				if _, err := to.Exec(ctx, "UPDATE "+table+" SET "+strings.Join(set, ", ")+" WHERE "+l.key+" = $1", r...); err != nil {
					return fmt.Errorf("store: copy: %s: %w", table, err)
				}
			}
		}
		return moveCounters(ctx, from, to)
	})
	if err != nil {
		return nil, err
	}
	return counts, nil
}

// checkVersions refuses a database whose applied migrations are not exactly the binary's.
func (s *Store) checkVersions(ctx context.Context) error {
	want, err := s.embeddedMigrations()
	if err != nil {
		return err
	}
	applied, err := appliedMigrations(ctx, s.db)
	if err != nil {
		return err
	}
	if len(applied) != len(want) {
		return fmt.Errorf("store: copy: %w: it has %d, the binary %d; start a console of this release on it first",
			ErrVersionMismatch, len(applied), len(want))
	}
	for _, m := range want {
		if a, ok := applied[m.version]; !ok || a.checksum != m.checksum {
			return fmt.Errorf("store: copy: %w: %04d_%s differs", ErrVersionMismatch, m.version, m.name)
		}
	}
	return nil
}

// copyTable copies one table in batches and returns its rows and the deferred references of copyLater.
func copyTable(ctx context.Context, from, to conn, table string) (int64, [][]any, error) {
	rs, err := from.Query(ctx, "SELECT * FROM "+table)
	if err != nil {
		return 0, nil, err
	}
	defer rs.Close()
	cols, err := rs.Columns()
	if err != nil {
		return 0, nil, err
	}
	types, err := rs.ColumnTypes()
	if err != nil {
		return 0, nil, err
	}
	l, deferred := copyLater[table]
	insert := "INSERT INTO " + table + " (" + strings.Join(cols, ", ") + ")"
	if table == "events" && to.d.name == "postgres" {
		insert += " OVERRIDING SYSTEM VALUE"
	}
	batch := max(1, 500/len(cols))
	var n int64
	var pending [][]any
	var later [][]any
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		var b strings.Builder
		var args []any
		for i, row := range pending {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString("(")
			for j := range row {
				if j > 0 {
					b.WriteString(", ")
				}
				b.WriteString("$" + strconv.Itoa(len(args)+1))
				args = append(args, row[j])
			}
			b.WriteString(")")
		}
		_, err := to.Exec(ctx, insert+" VALUES "+b.String(), args...)
		pending = pending[:0]
		return err
	}
	for rs.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Rows.Scan(ptrs...); err != nil {
			return 0, nil, err
		}
		for i, c := range cols {
			if vals[i], err = convertValue(vals[i], table+"."+c, types[i].DatabaseTypeName(), to.d.name); err != nil {
				return 0, nil, fmt.Errorf("%s: %w", c, err)
			}
		}
		if deferred {
			ref := []any{vals[slices.Index(cols, l.key)]}
			for _, c := range l.cols {
				i := slices.Index(cols, c)
				ref = append(ref, vals[i])
				vals[i] = nil
			}
			later = append(later, ref)
		}
		pending = append(pending, vals)
		n++
		if len(pending) >= batch {
			if err := flush(); err != nil {
				return 0, nil, err
			}
		}
	}
	if err := rs.Err(); err != nil {
		return 0, nil, err
	}
	return n, later, flush()
}

// convertValue turns a value read from one backend into what the other one stores (data-model.md, Storage).
func convertValue(v any, column, srcType, dst string) (any, error) {
	if v == nil {
		return nil, nil
	}
	if arrayColumns[column] {
		var list []string
		if err := (&stringArray{&list}).Scan(v); err != nil {
			return nil, err
		}
		if dst == "sqlite" {
			b, err := json.Marshal(list)
			return string(b), err
		}
		return list, nil
	}
	switch x := v.(type) {
	case time.Time: // a Postgres DATE
		return x.Format(time.DateOnly), nil
	case []byte: // a Postgres JSONB
		if dst == "sqlite" {
			return canonicalJSON(x), nil
		}
		return string(x), nil
	case int64:
		if strings.EqualFold(srcType, "BOOLEAN") { // a SQLite BOOLEAN
			return x != 0, nil
		}
	}
	return v, nil
}

// moveCounters moves dst's desired_rev_seq past the source's and past every desired_rev copied, and, on Postgres,
// the identity of events.rev past the revisions copied (SQLite's AUTOINCREMENT follows them by itself).
func moveCounters(ctx context.Context, from, to conn) error {
	var srcSeq int64
	q := "SELECT last_value FROM desired_rev_seq"
	if from.d.name == "sqlite" {
		q = "SELECT value FROM desired_rev_seq"
	}
	if err := from.QueryRow(ctx, q).Scan(&srcSeq); err != nil {
		return fmt.Errorf("store: copy: read desired_rev_seq: %w", err)
	}
	var maxRev, maxEvent int64
	if err := to.QueryRow(ctx, "SELECT coalesce(max(desired_rev), 0) FROM machines").Scan(&maxRev); err != nil {
		return err
	}
	seq := max(srcSeq, maxRev)
	if to.d.name == "sqlite" {
		_, err := to.Exec(ctx, "UPDATE desired_rev_seq SET value = $1", seq)
		return err
	}
	if seq > 0 {
		if _, err := to.Exec(ctx, "SELECT setval('desired_rev_seq', $1)", seq); err != nil {
			return err
		}
	}
	if err := to.QueryRow(ctx, "SELECT coalesce(max(rev), 0) FROM events").Scan(&maxEvent); err != nil {
		return err
	}
	if maxEvent > 0 {
		if _, err := to.Exec(ctx, "SELECT setval(pg_get_serial_sequence('events', 'rev'), $1)", maxEvent); err != nil {
			return err
		}
	}
	return nil
}
