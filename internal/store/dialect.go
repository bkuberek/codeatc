package store

import (
	"context"
	"strings"
	"sync"
)

// dialect holds every place where the store's backends differ (data-model.md, Storage). The SQL text of the store
// is written once, with Postgres's $N placeholders, and the dialect rewrites it for its backend once per text.
type dialect struct {
	// name is the backend: "postgres" or "sqlite".
	name string
	// rewrite turns the store's SQL into the backend's. Nil leaves it as written.
	rewrite func(string) string
	// advisoryLocks reports whether the backend takes the transaction-scoped locks of lockXact. A backend whose write
	// transactions run one at a time has nothing for them to do.
	advisoryLocks bool
	// args turns the store's parameters into the driver's. Nil passes them as they are.
	args func([]any) []any
	// serialWrites runs the write transactions one at a time, in this process (SQLite).
	serialWrites bool

	cache sync.Map // SQL text to its rewritten form
}

// postgresDialect is Postgres 16 or later, through pgx's database/sql driver. It takes the SQL as written.
func postgresDialect() *dialect { return &dialect{name: "postgres", advisoryLocks: true} }

// params returns args in the driver's form.
func (d *dialect) params(args []any) []any {
	if d.args == nil {
		return args
	}
	return d.args(args)
}

// before is the statement to run ahead of query, if any: on SQLite, the step that advances desired_rev_seq.
func (d *dialect) before(query string) string {
	if d.name == "sqlite" && strings.Contains(query, sqliteNextval) {
		return sqliteNextvalStep
	}
	return ""
}

// jsonIsNumber is the condition that the field key of the JSON column col holds a number.
func (d *dialect) jsonIsNumber(col, key string) string {
	if d.name == "sqlite" {
		return "json_type(" + col + ", '$." + key + "') IN ('integer', 'real')"
	}
	return "jsonb_typeof(" + col + "->'" + key + "') = 'number'"
}

// sql returns query in the backend's form.
func (d *dialect) sql(query string) string {
	if d.rewrite == nil {
		return query
	}
	if v, ok := d.cache.Load(query); ok {
		return v.(string)
	}
	out := d.rewrite(query)
	d.cache.Store(query, out)
	return out
}

// lockXact takes a transaction-scoped advisory lock on key in the transaction of q, where the backend has them. class
// separates key spaces that share the text of a key (hashtextextended's seed on Postgres).
func (q *Queries) lockXact(ctx context.Context, key string, class int) error {
	if !q.dialect.advisoryLocks {
		return nil
	}
	_, err := q.db.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, $2))", key, class)
	return err
}
