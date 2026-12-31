// Package store is the console's database access layer, on database/sql (data-model.md, Storage): embedded migrations,
// typed repository functions for every table in docs/specs/data-model.md, and
// the retention and rollup jobs the console schedules.
//
// Every function that changes state appends its event in the same transaction
// (data-model.md, Conventions). Functions that apply a fact uploaded by atcd do
// not append it again: the console stores the uploaded event first with
// AppendUploadedEvent, then applies it.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	// The time_zone setting may name any zone, and it loads on hosts without a
	// system zoneinfo.
	_ "time/tzdata"
)

// MaxConns is the pool size data-model.md sets.
const MaxConns = 10

// StatementTimeout and IdleInTxTimeout bound every connection of the pool. When the database's disk stalls, a
// query fails after StatementTimeout instead of holding its connection until the host recovers, so the pool does
// not fill with hung backends. Migrations lift the statement timeout on their own connection.
const (
	StatementTimeout = 15 * time.Second
	IdleInTxTimeout  = 30 * time.Second
)

// Option configures a Store.
type Option func(*options)

type options struct {
	now        func() time.Time
	newID      func() string
	maxConns   int32
	hook       QueryHook
	noFileLock bool
}

// WithClock replaces the wall clock. The console's clock writes every *_at
// column except occurred_at.
func WithClock(now func() time.Time) Option { return func(o *options) { o.now = now } }

// WithIDGenerator replaces the ULID generator.
func WithIDGenerator(newID func() string) Option { return func(o *options) { o.newID = newID } }

// WithQueryHook shows every statement of the store to hook, for tests that count what a feature reads.
func WithQueryHook(hook QueryHook) Option { return func(o *options) { o.hook = hook } }

// WithoutFileLock opens a SQLite file without its lock (data-model.md, SQLite file), for tests that reach a file
// another store of the same process holds, and for setup, which reads a machine's reachability through it while the
// console runs and writes nothing. The console never uses it.
func WithoutFileLock() Option { return func(o *options) { o.noFileLock = true } }

// WithMaxConns overrides the pool size, which defaults to MaxConns.
func WithMaxConns(n int32) Option { return func(o *options) { o.maxConns = n } }

// Store owns the connection pool. Its repository methods come from Queries and
// each runs atomically on its own.
type Store struct {
	*Queries
	pool *sql.DB
	lock *os.File // the SQLite file's lock, nil on Postgres
	// sqlitePath is the SQLite file, "" on Postgres.
	sqlitePath string
	url        string
	// Serialize sweeps with heartbeat decisions through commit. Readers never wait on database I/O here.
	beatMu  sync.Mutex
	started int64
	seeded  bool
}

// Tx is a transaction scope. It offers the same repository methods as Store,
// all inside one transaction, so a caller can combine several writes.
type Tx struct {
	*Queries
}

// Queries holds the repository methods. A Queries from a Store runs every
// multi-statement method in its own transaction; one from a Tx joins the Tx.
type Queries struct {
	beats *sync.Map // machine ID to immutable heartbeatState, shared with transactions
	// pinned holds "<machine ID>/<repository ID>" for each pair known to have a row of its own, so a report that says
	// a checkout is ready costs no read once its pair is pinned (checkouts.go, PinReadyCheckouts).
	pinned *sync.Map
	// settings is the memory copy of the runtime settings, shared with transactions (settings.go).
	settings *settingsCache
	// stats holds RolledThrough and the resource ring, in memory and shared with transactions (stats.go, ring.go).
	stats   *statsState
	db      dbtx
	begin   *txStarter // nil inside a transaction
	dialect *dialect
	now     func() time.Time
	newID   func() string
	evLock  *bool // set once the transaction holds the events advisory lock
	inScope bool
	depth   int // the savepoints of Try around this scope
}

// txStarter begins the store's transactions on the pool.
type txStarter struct {
	db   *sql.DB
	d    *dialect
	hook QueryHook
	// writer is held for the whole of each transaction where the dialect runs writes one at a time (SQLite).
	writer chan struct{}
}

// ErrOuterWrite reports a write through the outer Store made with the context one of its own transaction callbacks
// received, while that transaction is open (data-model.md, Storage). On SQLite the callback holds the store's writer
// admission, so the write would wait for it forever; on Postgres it would wait for the events lock the callback holds,
// or commit outside the transaction. The store refuses it at once on both. The callback writes through its transaction.
var ErrOuterWrite = errors.New("store: write through the outer store inside its own transaction callback; use the callback's transaction")

// admission marks the context a transaction callback receives while its transaction is open.
type admission struct {
	b    *txStarter
	done atomic.Bool // set when the transaction ends, so a context kept past it marks nothing
}

type admissionKey struct{}

// holds reports whether ctx is a callback's context whose transaction of b is still open.
func (b *txStarter) holds(ctx context.Context) bool {
	a, ok := ctx.Value(admissionKey{}).(*admission)
	return ok && a.b == b && !a.done.Load()
}

// run runs fn in one transaction and commits when fn returns nil; otherwise, or when fn panics, it rolls back. fn
// receives ctx marked with its transaction: a write of the same store made with that context outside the transaction
// fails fast with ErrOuterWrite instead of waiting for what fn holds (SQLite's admission, Postgres's events lock).
func (b *txStarter) run(ctx context.Context, fn func(ctx context.Context, tx conn) error) (err error) {
	if b.holds(ctx) {
		return ErrOuterWrite
	}
	if b.writer != nil {
		select {
		case b.writer <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		defer func() { <-b.writer }()
	}
	// Deferred after the slot's release, so it runs first: the mark ends before another writer can enter.
	a := &admission{b: b}
	defer a.done.Store(true)
	ctx = context.WithValue(ctx, admissionKey{}, a)
	c := conn{d: b.d, hook: b.hook}
	c.trace(ctx, "begin", nil)
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	c.r = tx
	done := false
	defer func() {
		if !done {
			c.trace(ctx, "rollback", nil)
			_ = tx.Rollback()
		}
	}()
	if err := fn(ctx, c); err != nil {
		return err
	}
	done = true
	c.trace(ctx, "commit", nil)
	return tx.Commit()
}

// Open opens the database that url names: SQLite for sqlite:///absolute/path, Postgres for anything else, such as a
// postgres:// URL (data-model.md, Storage). It does not migrate; call Migrate.
func Open(ctx context.Context, url string, opts ...Option) (*Store, error) {
	o := options{now: time.Now, maxConns: MaxConns}
	for _, opt := range opts {
		opt(&o)
	}
	if o.newID == nil {
		now := o.now
		o.newID = func() string { return NewULID(now()) }
	}
	var (
		pool       *sql.DB
		held       *os.File
		sqliteFile string
		d          *dialect
		err        error
	)
	if IsSQLiteURL(url) {
		path, ok := sqlitePath(url)
		if !ok {
			return nil, fmt.Errorf("store: %w", ErrBadConnString)
		}
		if pool, held, err = openSQLite(ctx, path, int(o.maxConns), !o.noFileLock); err != nil {
			return nil, err
		}
		d = sqliteDialect()
		sqliteFile = path
	} else {
		if pool, err = openPostgres(ctx, url, o.maxConns); err != nil {
			return nil, err
		}
		d = postgresDialect()
	}
	begin := &txStarter{db: pool, d: d, hook: o.hook}
	if d.serialWrites {
		begin.writer = make(chan struct{}, 1)
	}
	return &Store{
		pool:       pool,
		lock:       held,
		sqlitePath: sqliteFile,
		url:        url,
		started:    o.now().UnixMilli(),
		Queries: &Queries{
			beats: new(sync.Map), pinned: new(sync.Map), settings: new(settingsCache), stats: newStatsState(),
			db: conn{r: pool, d: d, hook: o.hook}, begin: begin, dialect: d,
			now: o.now, newID: o.newID,
		},
	}, nil
}

// openPostgres connects to Postgres with the pool of data-model.md, Conventions.
func openPostgres(ctx context.Context, url string, maxConns int32) (*sql.DB, error) {
	// pgxpool's parser takes the pool_* parameters out of the URL, so they never reach the server as settings.
	pcfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// pgx's parse error can echo the password, so it is not wrapped.
		return nil, fmt.Errorf("store: %w", ErrBadConnString)
	}
	cfg := pcfg.ConnConfig
	cfg.RuntimeParams["statement_timeout"] = strconv.FormatInt(StatementTimeout.Milliseconds(), 10)
	cfg.RuntimeParams["idle_in_transaction_session_timeout"] = strconv.FormatInt(IdleInTxTimeout.Milliseconds(), 10)
	ps, err := poolSettingsOf(url, pcfg, maxConns)
	if err != nil {
		return nil, err
	}
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(ps.maxOpen)
	pool.SetMaxIdleConns(ps.maxIdle)
	pool.SetConnMaxLifetime(ps.maxLifetime)
	pool.SetConnMaxIdleTime(ps.maxIdleTime)
	if err := pool.PingContext(ctx); err != nil {
		_ = pool.Close()
		return nil, fmt.Errorf("store: ping database: %w", err)
	}
	return pool, nil
}

// Row is one row of RawQueryRow.
type Row interface {
	Scan(dest ...any) error
}

// RawExec runs a statement written for Postgres, as the store runs its own: the dialect rewrites it for SQLite. It is
// for tests and for tools that work on every table, such as db copy, not for the console's features.
func (q *Queries) RawExec(ctx context.Context, query string, args ...any) error {
	_, err := q.exec(ctx, query, args...)
	return err
}

// RawQueryRow reads one row as RawExec writes; Scan reports sql.ErrNoRows when there is none.
func (q *Queries) RawQueryRow(ctx context.Context, query string, args ...any) Row {
	return q.db.QueryRow(ctx, query, args...)
}

// Backend is the store's backend: "postgres" or "sqlite".
func (s *Store) Backend() string { return s.dialect.name }

// poolSettings are the database/sql limits of the pool.
type poolSettings struct {
	maxOpen, maxIdle         int
	maxLifetime, maxIdleTime time.Duration
}

// poolSettingsOf maps a Postgres URL's pool parameters onto database/sql. The pool holds at most maxConns
// connections (data-model.md, Conventions), and fewer when the URL's pool_max_conns says so. database/sql opens
// connections on demand, so pool_min_conns cannot open them ahead; the pool keeps every connection it opened idle,
// which holds at least that many once they were used. pool_max_conn_lifetime and pool_max_conn_idle_time apply as
// given, and pgxpool's defaults (1 hour, 30 minutes) when the URL sets neither.
func poolSettingsOf(url string, cfg *pgxpool.Config, maxConns int32) (poolSettings, error) {
	// pgxpool's parser drops the pool parameters from the settings it returns; pgx's keeps them, which tells an
	// explicit pool_max_conns from pgxpool's default (the greater of 4 and the number of CPUs).
	raw, err := pgx.ParseConfig(url)
	if err != nil {
		return poolSettings{}, fmt.Errorf("store: %w", ErrBadConnString)
	}
	n := maxConns
	if _, set := raw.RuntimeParams["pool_max_conns"]; set && cfg.MaxConns < n {
		n = cfg.MaxConns
	}
	return poolSettings{maxOpen: int(n), maxIdle: int(n), maxLifetime: cfg.MaxConnLifetime, maxIdleTime: cfg.MaxConnIdleTime}, nil
}

// Close releases the pool, and then the SQLite file's lock.
func (s *Store) Close() {
	_ = s.pool.Close()
	if s.lock != nil {
		_ = s.lock.Close()
	}
}

// Ping checks the database connection.
func (s *Store) Ping(ctx context.Context) error { return s.pool.PingContext(ctx) }

// InTx runs fn in one transaction and commits when fn returns nil. Like every
// write transaction of the store it takes the events lock first (see atomic).
// The callback must write only through tx, with the context it receives. On
// SQLite the transaction holds the writer admission, so a write through the
// outer Store with that context fails fast with ErrOuterWrite.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context, tx *Tx) error) error {
	return s.begin.run(ctx, func(ctx context.Context, t conn) error {
		q := s.txQueries(t, nil, 0)
		if err := q.lockEvents(ctx); err != nil {
			return err
		}
		return fn(ctx, &Tx{Queries: q})
	})
}

// Try runs fn in a savepoint inside the transaction. When fn returns an error,
// its writes are rolled back, the transaction stays usable and Try returns the
// error; otherwise they stay with the transaction. A statement the server
// refuses (a unique violation, say) aborts a transaction, so a caller that
// applies many independent changes in one transaction and must go on after a
// refusal wraps each in Try.
//
// Try takes the events lock before the savepoint: a lock acquired after a
// savepoint is released when it is rolled back, and the transaction would go
// on appending events without it.
func (t *Tx) Try(ctx context.Context, fn func(tx *Tx) error) (err error) {
	if !t.inScope {
		return errors.New("store: Try needs a transaction")
	}
	if err := t.lockEvents(ctx); err != nil {
		return err
	}
	c, ok := t.db.(conn)
	if !ok {
		return errors.New("store: Try needs a transaction")
	}
	name := "try_" + strconv.Itoa(t.depth+1)
	if _, err := c.Exec(ctx, "SAVEPOINT "+name); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			// The rollback ends what fn did; the release that follows drops the savepoint itself.
			_, _ = c.Exec(ctx, "ROLLBACK TO SAVEPOINT "+name)
			_, _ = c.Exec(ctx, "RELEASE SAVEPOINT "+name)
		}
	}()
	if err := fn(&Tx{Queries: t.txQueries(c, t.evLock, t.depth+1)}); err != nil {
		return err
	}
	done = true
	_, err = c.Exec(ctx, "RELEASE SAVEPOINT "+name)
	return err
}

func (q *Queries) txQueries(t conn, evLock *bool, depth int) *Queries {
	if evLock == nil {
		evLock = new(bool)
	}
	return &Queries{
		beats: q.beats, pinned: q.pinned, settings: q.settings, stats: q.stats, db: t, dialect: q.dialect, now: q.now, newID: q.newID,
		evLock: evLock, inScope: true, depth: depth,
	}
}

// atomic runs fn inside a transaction: the caller's, or a new one.
// The callback must write only through its q handle, with the context it
// receives. On SQLite the transaction holds the writer admission, so a write
// through the outer Store with that context fails fast with ErrOuterWrite.
//
// A new transaction takes the events lock before anything else, as data-model.md
// says of every transaction that appends an event. The lock is what orders
// events by rev, and taking it first also gives every write transaction one
// place in one queue, so that two of them never wait for each other's rows: a
// transaction that locked a session and then waited for the events lock could
// otherwise deadlock with one that held the events lock and wanted that session.
func (q *Queries) atomic(ctx context.Context, fn func(ctx context.Context, q *Queries) error) error {
	if q.inScope {
		return fn(ctx, q)
	}
	return q.begin.run(ctx, func(ctx context.Context, t conn) error {
		tq := q.txQueries(t, nil, 0)
		if err := tq.lockEvents(ctx); err != nil {
			return err
		}
		return fn(ctx, tq)
	})
}

// serialized holds SQLite's writer slot without opening a transaction. A
// transaction scope already owns the slot; Postgres needs no admission here.
// Transaction callbacks must write only through their transaction handle: a
// write through the outer Store with a callback's context fails fast with
// ErrOuterWrite instead of waiting for the admission the callback holds.
func (q *Queries) serialized(ctx context.Context, fn func() error) error {
	if !q.inScope && q.begin.holds(ctx) {
		return ErrOuterWrite
	}
	if !q.inScope && q.begin.writer != nil {
		select {
		case q.begin.writer <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		defer func() { <-q.begin.writer }()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

// nowMs is the console clock in UTC epoch milliseconds.
func (q *Queries) nowMs() int64 { return q.now().UnixMilli() }

// Now is the store's clock, for callers that must agree with it.
func (q *Queries) Now() time.Time { return q.now() }

// NewID returns a fresh 26-character ULID.
func (q *Queries) NewID() string { return q.newID() }

// exec admits a standalone mutation to SQLite's writer queue. Transaction
// scopes already hold admission; Postgres executes the statement directly.
func (q *Queries) exec(ctx context.Context, query string, args ...any) (result execResult, err error) {
	err = q.serialized(ctx, func() error {
		result, err = q.db.Exec(ctx, query, args...)
		return err
	})
	return result, err
}
