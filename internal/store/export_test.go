package store

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration is exported for tests that apply their own migration files.
type Migration = migration

// Name is the migration's name part.
func (m migration) Name() string { return m.name }

// Version is the migration's number.
func (m migration) Version() int { return m.version }

// Checksum is the SHA-256 of the migration's file, in hex, as schema_migrations records it.
func (m migration) Checksum() string { return m.checksum }

// LoadMigrations exposes loadMigrations.
func LoadMigrations(fsys fs.FS, dir string) ([]Migration, error) { return loadMigrations(fsys, dir, 1) }

// EmbeddedMigrations loads the files compiled into the binary.
func EmbeddedMigrations() ([]Migration, error) {
	return loadMigrations(migrationFiles, postgresMigrations, 1)
}

// EmbeddedSQLiteMigrations loads the SQLite files compiled into the binary.
func EmbeddedSQLiteMigrations() ([]Migration, error) {
	return loadMigrations(migrationFiles, sqliteMigrations, sqliteBaseline)
}

// MigrateWith applies the given migrations instead of the embedded ones.
func (s *Store) MigrateWith(ctx context.Context, migs []Migration) error { return s.migrate(ctx, migs) }

// DatabaseURL is the connection string the store was opened with.
func (s *Store) DatabaseURL() string { return s.url }

// MessageRowVersion is the xmin and xmax of a message's row. Every update of the row changes xmin, also one that
// writes the values the row already holds, and a row lock changes xmax: a test that it is the same before and after
// a call proves the call neither wrote nor locked the row.
func (q *Queries) MessageRowVersion(ctx context.Context, id string) (string, error) {
	return q.RowVersion(ctx, "messages", id)
}

// RowVersion is the xmin and xmax of a row of project_work or sessions by its key, as MessageRowVersion.
// On SQLite, which keeps no row versions and takes no row locks, it is the number of updates of the row since the
// first call, which a trigger of the test counts.
func (q *Queries) RowVersion(ctx context.Context, table, key string) (string, error) {
	col := map[string]string{"messages": "id", "project_work": "project_id", "sessions": "lane_id"}[table]
	var v string
	if q.dialect.name == "sqlite" {
		if _, err := q.db.Exec(ctx, "CREATE TABLE IF NOT EXISTS test_row_writes (tbl TEXT, key TEXT)"); err != nil {
			return "", err
		}
		if _, err := q.db.Exec(ctx, "CREATE TRIGGER IF NOT EXISTS test_row_writes_"+table+" AFTER UPDATE ON "+table+
			" BEGIN INSERT INTO test_row_writes VALUES ('"+table+"', NEW."+col+"); END"); err != nil {
			return "", err
		}
		err := q.db.QueryRow(ctx, "SELECT count(*) FROM test_row_writes WHERE tbl = $1 AND key = $2", table, key).Scan(&v)
		return v, err
	}
	err := q.db.QueryRow(ctx, "SELECT xmin::text || ':' || xmax::text FROM "+table+" WHERE "+col+" = $1", key).Scan(&v)
	return v, err
}

// RawCount counts the rows of a table that match where (all of them when it is empty).
func (q *Queries) RawCount(ctx context.Context, table, where string) (int, error) {
	query := "SELECT count(*) FROM " + table
	if where != "" {
		query += " WHERE " + where
	}
	var n int
	err := q.db.QueryRow(ctx, query).Scan(&n)
	return n, err
}

// EmbeddedVersions lists the versions of the store's backend compiled into the binary.
func (s *Store) EmbeddedVersions() ([]int, error) {
	migs, err := s.embeddedMigrations()
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(migs))
	for _, m := range migs {
		out = append(out, m.version)
	}
	return out, nil
}

// UsageMinuteCutoff exposes usageMinuteCutoff.
var UsageMinuteCutoff = usageMinuteCutoff

// PublicTables lists the tables of the public schema by name.
func (q *Queries) PublicTables(ctx context.Context) ([]string, error) {
	query := "SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY 1"
	if q.dialect.name == "sqlite" {
		// desired_rev_seq is the sequence's stand-in, and sqlite_sequence SQLite's own.
		query = "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'desired_rev_seq' ORDER BY 1"
	}
	rows, err := q.db.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanValue[string])
}

// AppliedMigrationVersions lists the versions in schema_migrations.
func (q *Queries) AppliedMigrationVersions(ctx context.Context) ([]int, error) {
	rows, err := q.db.Query(ctx, "SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		return nil, err
	}
	return collect(rows, scanValue[int])
}

// MigrationAppliedAt returns when a version was applied.
func (q *Queries) MigrationAppliedAt(ctx context.Context, version int) (int64, error) {
	var at int64
	if err := q.db.QueryRow(ctx, "SELECT applied_at FROM schema_migrations WHERE version = $1", version).Scan(&at); err != nil {
		return 0, fmt.Errorf("applied_at of %d: %w", version, err)
	}
	return at, nil
}

// StatsSQL is every query of the stats panels by its name in metrics.md, for the plan checks.
var StatsSQL = map[string]string{
	"U1 machine": statsMachineMinutesSQL, "U1 project": statsProjectMinutesSQL,
	"U2": statsMachineDaysSQL, "U3": statsProjectDaysSQL,
	"S1 machine": statsMachineEndedSQL, "S1 project": statsProjectEndedSQL,
	"S2 machine": statsMachineRecentSQL, "S2 project": statsProjectRecentSQL,
	"L1 machine": statsMachineLaunchesSQL, "L1 project": statsProjectLaunchesSQL,
	"L2 machine": statsMachineFailuresSQL, "L2 project": statsProjectFailuresSQL,
	"R2": connectedSinceSQL, "A1": statsApprovalsSQL, "Q1": statsRequestsSQL,
	"H1": statsSchedulesSQL, "H2": statsScheduleRunsSQL, "RolledThrough": rolledThroughSQL,
}

// PoolSettings is what Open gives database/sql for a Postgres URL: the open and idle limits and the lifetimes.
func PoolSettings(url string, maxConns int32) (maxOpen, maxIdle int, lifetime, idleTime time.Duration, runtime map[string]string, err error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return 0, 0, 0, 0, nil, err
	}
	ps, err := poolSettingsOf(url, cfg, maxConns)
	return ps.maxOpen, ps.maxIdle, ps.maxLifetime, ps.maxIdleTime, cfg.ConnConfig.RuntimeParams, err
}

// SchemaFacts describes the schema as sorted lines that do not depend on the backend (data-model.md, Tests): every
// column with its type class and nullability, every primary key, unique key and index with its columns and whether
// it is partial, and every foreign key with its ON DELETE. Constraint and index names are left out, because
// SQLite names the indexes of its unique constraints itself.
func (s *Store) SchemaFacts(ctx context.Context) ([]string, error) {
	if s.dialect.name == "sqlite" {
		return s.sqliteFacts(ctx)
	}
	return s.postgresFacts(ctx)
}

// skippedTables are bookkeeping, or a backend's own: they are not part of the comparison.
var skippedTables = map[string]bool{"schema_migrations": true, "desired_rev_seq": true, "sqlite_sequence": true}

func typeClass(t string) string {
	switch strings.ToLower(t) {
	case "text", "jsonb", "array", "date":
		return "text"
	case "bigint", "integer", "smallint":
		return "integer"
	case "boolean":
		return "boolean"
	case "numeric", "real":
		return "real"
	}
	return "unknown:" + t
}

func onDelete(action string) string {
	switch action {
	case "c", "CASCADE":
		return "cascade"
	case "n", "SET NULL":
		return "set null"
	case "r", "RESTRICT":
		return "restrict"
	case "d", "SET DEFAULT":
		return "set default"
	}
	return "no action"
}

func (s *Store) postgresFacts(ctx context.Context) ([]string, error) {
	var out []string
	add := func(query string, line func(r *rows) (string, error)) error {
		rs, err := s.db.Query(ctx, query)
		if err != nil {
			return err
		}
		lines, err := collect(rs, line)
		out = append(out, lines...)
		return err
	}
	cols := func(rel, keys string) string {
		return `array_to_string(ARRAY(SELECT a.attname FROM unnest(` + keys + `) WITH ORDINALITY k(n, o)
  JOIN pg_attribute a ON a.attrelid = ` + rel + ` AND a.attnum = k.n ORDER BY k.o), ',')`
	}
	err := add(`SELECT table_name, column_name, data_type, is_nullable FROM information_schema.columns
WHERE table_schema = 'public'`, func(r *rows) (string, error) {
		var table, col, typ, nullable string
		if err := r.Scan(&table, &col, &typ, &nullable); err != nil || skippedTables[table] {
			return "", err
		}
		null := "null"
		if nullable == "NO" {
			null = "not null"
		}
		return "column " + table + "." + col + " " + typeClass(typ) + " " + null, nil
	})
	if err == nil {
		err = add(`SELECT t.relname, ix.indisprimary, ix.indisunique, ix.indpred IS NOT NULL, `+cols("t.oid", "ix.indkey")+`
FROM pg_index ix JOIN pg_class t ON t.oid = ix.indrelid JOIN pg_namespace n ON n.oid = t.relnamespace
WHERE n.nspname = 'public'`, func(r *rows) (string, error) {
			var table, columns string
			var primary, unique, partial bool
			if err := r.Scan(&table, &primary, &unique, &partial, &columns); err != nil || skippedTables[table] {
				return "", err
			}
			return indexFact(table, columns, primary, unique, partial), nil
		})
	}
	if err == nil {
		err = add(`SELECT cl.relname, `+cols("c.conrelid", "c.conkey")+`, rf.relname, `+cols("c.confrelid", "c.confkey")+`,
  c.confdeltype::text
FROM pg_constraint c JOIN pg_class cl ON cl.oid = c.conrelid JOIN pg_class rf ON rf.oid = c.confrelid
WHERE c.contype = 'f'`, func(r *rows) (string, error) {
			var table, from, ref, to, del string
			if err := r.Scan(&table, &from, &ref, &to, &del); err != nil {
				return "", err
			}
			return "fk " + table + " (" + from + ") -> " + ref + " (" + to + ") on delete " + onDelete(del), nil
		})
	}
	return tidy(out), err
}

func indexFact(table, columns string, primary, unique, partial bool) string {
	kind := "index"
	switch {
	case primary:
		kind = "primary key"
	case unique:
		kind = "unique"
	}
	fact := kind + " " + table + " (" + columns + ")"
	if partial {
		fact += " partial"
	}
	return fact
}

func (s *Store) sqliteFacts(ctx context.Context) ([]string, error) {
	tables, err := queryAllValues[string](ctx, s.db, "SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY 1")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, table := range tables {
		if skippedTables[table] {
			continue
		}
		type column struct {
			Name    string `db:"name"`
			Type    string `db:"type"`
			NotNull bool   `db:"notnull"`
			PK      int    `db:"pk"`
		}
		columns, err := queryAll[column](ctx, s.db, `SELECT name, type, "notnull", pk FROM pragma_table_info($1)`, table)
		if err != nil {
			return nil, err
		}
		pk := map[int]string{}
		for _, c := range columns {
			null := "null"
			if c.NotNull || c.PK > 0 {
				null = "not null"
			}
			out = append(out, "column "+table+"."+c.Name+" "+typeClass(c.Type)+" "+null)
			if c.PK > 0 {
				pk[c.PK] = c.Name
			}
		}
		keys := make([]string, 0, len(pk))
		for i := 1; i <= len(pk); i++ {
			keys = append(keys, pk[i])
		}
		if len(keys) > 0 {
			out = append(out, indexFact(table, strings.Join(keys, ","), true, true, false))
		}
		type index struct {
			Name    string `db:"name"`
			Unique  bool   `db:"unique"`
			Origin  string `db:"origin"`
			Partial bool   `db:"partial"`
		}
		indexes, err := queryAll[index](ctx, s.db, `SELECT name, "unique", origin, partial FROM pragma_index_list($1)`, table)
		if err != nil {
			return nil, err
		}
		for _, ix := range indexes {
			if ix.Origin == "pk" {
				continue
			}
			cols, err := queryAllValues[string](ctx, s.db, "SELECT name FROM pragma_index_info($1) ORDER BY seqno", ix.Name)
			if err != nil {
				return nil, err
			}
			out = append(out, indexFact(table, strings.Join(cols, ","), false, ix.Unique, ix.Partial))
		}
		type fk struct {
			ID       int    `db:"id"`
			Seq      int    `db:"seq"`
			Ref      string `db:"table"`
			From     string `db:"from"`
			To       string `db:"to"`
			OnDelete string `db:"on_delete"`
		}
		fks, err := queryAll[fk](ctx, s.db, `SELECT id, seq, "table", "from", "to", on_delete FROM pragma_foreign_key_list($1)
ORDER BY id, seq`, table)
		if err != nil {
			return nil, err
		}
		for i := 0; i < len(fks); {
			j, from, to := i, []string{}, []string{}
			for ; j < len(fks) && fks[j].ID == fks[i].ID; j++ {
				from, to = append(from, fks[j].From), append(to, fks[j].To)
			}
			out = append(out, "fk "+table+" ("+strings.Join(from, ",")+") -> "+fks[i].Ref+" ("+strings.Join(to, ",")+") on delete "+
				onDelete(fks[i].OnDelete))
			i = j
		}
	}
	return tidy(out), nil
}

func queryAllValues[T any](ctx context.Context, db dbtx, query string, args ...any) ([]T, error) {
	rs, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return collect(rs, scanValue[T])
}

// tidy drops empty lines and sorts the rest.
func tidy(lines []string) []string {
	out := lines[:0]
	for _, l := range lines {
		if l != "" {
			out = append(out, l)
		}
	}
	slices.Sort(out)
	return out
}

// CopyOrder is the order db copy writes the tables in.
var CopyOrder = copyOrder

// OwnerRefreshAdmission observes SQLite writer admission or the Postgres guarded
// update after the initial read. The initial read uses the underlying context so
// database/sql cannot signal admission early.
func (s *Store) OwnerRefreshAdmission(ctx context.Context) (context.Context, <-chan struct{}) {
	c := &ownerAdmissionContext{Context: ctx, entered: make(chan struct{})}
	s.db = ownerAdmissionDB{dbtx: s.db}
	return c, c.entered
}

type ownerAdmissionContext struct {
	context.Context
	once    sync.Once
	entered chan struct{}
}

func (c *ownerAdmissionContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.entered) })
	return c.Context.Done()
}

type ownerAdmissionDB struct{ dbtx }

func (d ownerAdmissionDB) Query(ctx context.Context, query string, args ...any) (*rows, error) {
	if c, ok := ctx.(*ownerAdmissionContext); ok {
		if strings.Contains(query, "UPDATE owner_sessions SET last_seen_at") {
			c.once.Do(func() { close(c.entered) })
		}
		ctx = c.Context
	}
	return d.dbtx.Query(ctx, query, args...)
}

// DisableSQLiteBusyWait configures the unoccupied pooled connection while a
// test holds writer admission on another connection. It changes no table data.
func (s *Store) DisableSQLiteBusyWait(ctx context.Context) error {
	_, err := s.db.Exec(ctx, "PRAGMA busy_timeout=0")
	return err
}

// QueryPlan is SQLite's EXPLAIN QUERY PLAN of a statement the store sent, one step's detail per line.
func (q *Queries) QueryPlan(ctx context.Context, query string, args ...any) ([]string, error) {
	rs, err := q.db.Query(ctx, "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var plan []string
	for rs.Next() {
		var id, parent, unused int
		var detail string
		if err := rs.Scan(&id, &parent, &unused, &detail); err != nil {
			return nil, err
		}
		plan = append(plan, detail)
	}
	return plan, rs.Err()
}

// SetFlushHook runs fn in every digest flush after it read what is held, in the flush's transaction, until the
// returned function resets it.
func SetFlushHook(fn func(ctx context.Context, q *Queries) error) func() {
	flushHook = fn
	return func() { flushHook = nil }
}

// AttachHeldElsewhere makes a lane's held messages ride the message carrierID, as a carrier stored in another
// transaction would: the race a flush must survive.
func (q *Queries) AttachHeldElsewhere(ctx context.Context, laneID, carrierID string) error {
	_, err := q.exec(ctx, "UPDATE messages SET digest_id = $2 WHERE to_lane_id = $1 AND "+heldCond("messages"), laneID, carrierID)
	return err
}

// SetMessageStateRaw writes a message's state without its moves, events or riders: the state a carrier is left in
// when it moved without its riders.
func (q *Queries) SetMessageStateRaw(ctx context.Context, id, state string) error {
	_, err := q.exec(ctx, "UPDATE messages SET state = $2 WHERE id = $1", id, state)
	return err
}

// ProjectWaitingPlan explains the production grouped query on either backend.
func (s *Store) ProjectWaitingPlan(ctx context.Context) ([]string, error) {
	if s.Backend() == "sqlite" {
		return s.QueryPlan(ctx, projectWaitingCountsSQL)
	}
	rs, err := s.db.Query(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+projectWaitingCountsSQL)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var plan []string
	for rs.Next() {
		var detail string
		if err := rs.Scan(&detail); err != nil {
			return nil, err
		}
		plan = append(plan, detail)
	}
	return plan, rs.Err()
}
