package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
)

// dbtx is what the pool, a transaction and a migration's connection offer: the store's statements, rewritten by the
// dialect and scanned into the store's types.
type dbtx interface {
	Exec(ctx context.Context, query string, args ...any) (execResult, error)
	Query(ctx context.Context, query string, args ...any) (*rows, error)
	QueryRow(ctx context.Context, query string, args ...any) row
}

// sqlRunner is what *sql.DB, *sql.Tx and *sql.Conn have in common.
type sqlRunner interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// QueryHook sees every statement the store sends, before it runs, with its arguments. Transactions show as "begin",
// "commit" and "rollback". Tests use it to count what a feature reads.
type QueryHook func(ctx context.Context, query string, args []any)

// conn runs the store's statements on a runner of database/sql.
type conn struct {
	r    sqlRunner
	d    *dialect
	hook QueryHook
}

func (c conn) trace(ctx context.Context, query string, args []any) {
	if c.hook != nil {
		c.hook(ctx, query, args)
	}
}

// prepare runs what the dialect needs ahead of query.
func (c conn) prepare(ctx context.Context, query string) error {
	if step := c.d.before(query); step != "" {
		if _, err := c.r.ExecContext(ctx, step); err != nil {
			return err
		}
	}
	return nil
}

func (c conn) Exec(ctx context.Context, query string, args ...any) (execResult, error) {
	c.trace(ctx, query, args)
	if err := c.prepare(ctx, query); err != nil {
		return execResult{}, err
	}
	res, err := c.r.ExecContext(ctx, c.d.sql(query), c.d.params(args)...)
	if err != nil {
		return execResult{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return execResult{}, err
	}
	return execResult{n: n}, nil
}

func (c conn) Query(ctx context.Context, query string, args ...any) (*rows, error) {
	c.trace(ctx, query, args)
	if err := c.prepare(ctx, query); err != nil {
		return nil, err
	}
	rs, err := c.r.QueryContext(ctx, c.d.sql(query), c.d.params(args)...)
	if err != nil {
		return nil, err
	}
	return &rows{Rows: rs}, nil
}

func (c conn) QueryRow(ctx context.Context, query string, args ...any) row {
	rs, err := c.Query(ctx, query, args...)
	return row{rs: rs, err: err}
}

// execResult is what a statement changed.
type execResult struct{ n int64 }

// RowsAffected is the number of rows the statement inserted, updated or deleted.
func (r execResult) RowsAffected() int64 { return r.n }

// rows is the result of a query. Its Scan takes the store's types: a []string reads an array column, and a
// json.RawMessage a JSON column.
type rows struct{ *sql.Rows }

// Scan copies the current row into dest.
func (r *rows) Scan(dest ...any) error { return r.Rows.Scan(scanTargets(dest)...) }

// Close ends the result. A failure shows in Err, as it does for a result read to its end.
func (r *rows) Close() { _ = r.Rows.Close() }

// row is the first row of a query, as *sql.Row is: Scan reports sql.ErrNoRows when there is none.
type row struct {
	rs  *rows
	err error
}

// Scan copies the first row into dest and closes the result.
func (r row) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	defer r.rs.Close()
	if !r.rs.Next() {
		if err := r.rs.Err(); err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	if err := r.rs.Scan(dest...); err != nil {
		return err
	}
	return r.rs.Rows.Close()
}

// scanTargets wraps the destinations database/sql cannot fill by itself.
func scanTargets(dest []any) []any {
	var out []any
	for i, d := range dest {
		var w any
		switch p := d.(type) {
		case *[]string:
			w = &stringArray{p}
		case *json.RawMessage:
			w = &rawJSON{p}
		default:
			continue
		}
		if out == nil {
			out = append([]any(nil), dest...)
		}
		out[i] = w
	}
	if out == nil {
		return dest
	}
	return out
}

// rawJSON reads a JSON column into a json.RawMessage of its own: database/sql would otherwise keep the driver's
// buffer, which the next row overwrites.
type rawJSON struct{ p *json.RawMessage }

func (j *rawJSON) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*j.p = nil
	case []byte:
		*j.p = append(json.RawMessage(nil), v...)
	case string:
		*j.p = json.RawMessage(v)
	default:
		return fmt.Errorf("store: cannot read %T as JSON", src)
	}
	return nil
}

// stringArray reads an array of text: Postgres's text form, such as {a,"b c",NULL}, or a JSON array of strings.
// NULL reads as nil; a NULL element as "".
type stringArray struct{ p *[]string }

func (a *stringArray) Scan(src any) error {
	var s string
	switch v := src.(type) {
	case nil:
		*a.p = nil
		return nil
	case []byte:
		s = string(v)
	case string:
		s = v
	default:
		return fmt.Errorf("store: cannot read %T as a text array", src)
	}
	if strings.HasPrefix(s, "[") {
		var out []string
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			return fmt.Errorf("store: read a text array: %w", err)
		}
		*a.p = out
		return nil
	}
	out, err := parsePGTextArray(s)
	if err != nil {
		return err
	}
	*a.p = out
	return nil
}

// parsePGTextArray parses the text form of a one-dimensional Postgres array.
func parsePGTextArray(s string) ([]string, error) {
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, fmt.Errorf("store: %q is not a text array", s)
	}
	body := s[1 : len(s)-1]
	out := []string{}
	if body == "" {
		return out, nil
	}
	for i := 0; i <= len(body); {
		var b strings.Builder
		quoted := i < len(body) && body[i] == '"'
		if quoted {
			i++
			for ; i < len(body) && body[i] != '"'; i++ {
				if body[i] == '\\' && i+1 < len(body) {
					i++
				}
				b.WriteByte(body[i])
			}
			if i >= len(body) {
				return nil, fmt.Errorf("store: %q is not a text array", s)
			}
			i++ // the closing quote
		} else {
			for ; i < len(body) && body[i] != ','; i++ {
				b.WriteByte(body[i])
			}
		}
		v := b.String()
		if !quoted && v == "NULL" {
			v = ""
		}
		out = append(out, v)
		if i < len(body) && body[i] != ',' {
			return nil, fmt.Errorf("store: %q is not a text array", s)
		}
		i++ // the comma, or past the end
	}
	return out, nil
}

// fieldIndexes maps a struct type's column names to its field indexes: a field's db tag, or else its name in lower
// case, and the fields of an embedded struct as the struct's own. A db tag of "-" leaves a field out.
var fieldIndexes sync.Map // reflect.Type to map[string][]int

func columnFields(t reflect.Type) map[string][]int {
	if v, ok := fieldIndexes.Load(t); ok {
		return v.(map[string][]int)
	}
	m := map[string][]int{}
	var walk func(t reflect.Type, prefix []int)
	walk = func(t reflect.Type, prefix []int) {
		for i := range t.NumField() {
			f := t.Field(i)
			idx := append(append([]int(nil), prefix...), i)
			tag, hasTag := f.Tag.Lookup("db")
			if tag == "-" {
				continue
			}
			if f.Anonymous && !hasTag && f.Type.Kind() == reflect.Struct {
				walk(f.Type, idx)
				continue
			}
			if !f.IsExported() {
				continue
			}
			name := tag
			if !hasTag {
				name = strings.ToLower(f.Name)
			}
			m[name] = idx
		}
	}
	walk(t, nil)
	fieldIndexes.Store(t, m)
	return m
}

// scanStruct copies the current row into a T, column by column by name. Every column must have a field and every
// field a column.
func scanStruct[T any](rs *rows) (T, error) {
	var v T
	rv := reflect.ValueOf(&v).Elem()
	if rv.Kind() != reflect.Struct {
		return v, fmt.Errorf("store: cannot scan a row into %T", v)
	}
	cols, err := rs.Columns()
	if err != nil {
		return v, err
	}
	fields := columnFields(rv.Type())
	if len(cols) != len(fields) {
		return v, fmt.Errorf("store: %T has %d fields for %d columns %v", v, len(fields), len(cols), cols)
	}
	dest := make([]any, len(cols))
	for i, c := range cols {
		idx, ok := fields[c]
		if !ok {
			return v, fmt.Errorf("store: %T has no field for column %q", v, c)
		}
		dest[i] = rv.FieldByIndex(idx).Addr().Interface()
	}
	return v, rs.Scan(dest...)
}

// collect reads every row of rs with scan and closes it.
func collect[T any](rs *rows, scan func(*rows) (T, error)) ([]T, error) {
	defer rs.Close()
	out := []T{}
	for rs.Next() {
		v, err := scan(rs)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	return out, rs.Rows.Close()
}

// scanValue reads a row of one column.
func scanValue[T any](rs *rows) (T, error) {
	var v T
	err := rs.Scan(&v)
	return v, err
}

func queryOne[T any](ctx context.Context, db dbtx, query string, args ...any) (T, error) {
	var zero T
	rs, err := db.Query(ctx, query, args...)
	if err != nil {
		return zero, mapErr(err)
	}
	defer rs.Close()
	if !rs.Next() {
		if err := rs.Err(); err != nil {
			return zero, mapErr(err)
		}
		return zero, mapErr(sql.ErrNoRows)
	}
	v, err := scanStruct[T](rs)
	if err != nil {
		return zero, mapErr(err)
	}
	return v, mapErr(rs.Rows.Close())
}

func queryAll[T any](ctx context.Context, db dbtx, query string, args ...any) ([]T, error) {
	rs, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	v, err := collect(rs, scanStruct[T])
	return v, mapErr(err)
}

// writeOne scans a standalone mutation before releasing SQLite writer admission.
func writeOne[T any](ctx context.Context, q *Queries, query string, args ...any) (out T, err error) {
	err = q.serialized(ctx, func() error {
		out, err = queryOne[T](ctx, q.db, query, args...)
		return err
	})
	return out, err
}

// writeAll drains a mutation's returned rows while it owns writer admission.
func writeAll[T any](ctx context.Context, q *Queries, query string, args ...any) (out []T, err error) {
	err = q.serialized(ctx, func() error {
		out, err = queryAll[T](ctx, q.db, query, args...)
		return err
	})
	return out, err
}
