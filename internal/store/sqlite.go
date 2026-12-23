package store

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	// The SQLite driver, pure Go, as atcd's journal uses it.
	_ "modernc.org/sqlite"
)

// SQLite is the default backend (data-model.md, Storage): one file, written by one console.

// sqlitePath returns the file a sqlite: URL names. Only sqlite:///absolute/path is accepted.
func sqlitePath(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "sqlite" || u.Host != "" || u.Opaque != "" || !filepath.IsAbs(u.Path) {
		return "", false
	}
	return filepath.Clean(u.Path), true
}

// SQLitePath returns the file of a sqlite: URL, and false unless the URL is sqlite:///absolute/path.
func SQLitePath(raw string) (string, bool) { return sqlitePath(raw) }

// IsSQLiteURL reports whether raw selects the SQLite backend, well formed or not.
func IsSQLiteURL(raw string) bool { return strings.HasPrefix(raw, "sqlite:") }

// SQLiteURL is the URL of the SQLite file at path, an absolute path.
func SQLiteURL(path string) string { return (&url.URL{Scheme: "sqlite", Path: path}).String() }

// sqliteDSN is the driver's connection string: write-ahead logging, a full sync on every commit, foreign keys, a
// wait instead of an error while another connection writes, and transactions that take the write lock at BEGIN.
func sqliteDSN(path string) string {
	escaped := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(path)
	query := url.Values{
		"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)", "foreign_keys(1)"},
		"_txlock": {"immediate"},
	}
	return "file:" + escaped + "?" + query.Encode()
}

// lockFile takes the exclusive lock of the SQLite file at path: a flock on path.lock, held until the returned file
// is closed, which the process's end also does. Another holder is ErrDatabaseInUse.
func lockFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("store: open the lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			// Not wrapped: the errno would pass for an outage worth waiting for.
			return nil, fmt.Errorf("store: %w: another process holds %s.lock", ErrDatabaseInUse, path)
		}
		return nil, fmt.Errorf("store: lock the database: %w", err)
	}
	return f, nil
}

// openSQLite opens the file, making its directory (0700) and the file (0600) when they are missing. With lock, it
// first takes the file's lock, which the returned lock file holds.
func openSQLite(ctx context.Context, path string, maxConns int, lock bool) (*sql.DB, *os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, fmt.Errorf("store: make the database directory: %w", err)
	}
	var held *os.File
	if lock {
		var err error
		if held, err = lockFile(path); err != nil {
			return nil, nil, err
		}
	}
	db, err := openSQLiteFile(ctx, path, maxConns)
	if err != nil {
		if held != nil {
			_ = held.Close()
		}
		return nil, nil, err
	}
	return db, held, nil
}

func openSQLiteFile(ctx context.Context, path string, maxConns int) (*sql.DB, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("store: open the database file: %w", err)
	}
	_ = f.Close()
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, fmt.Errorf("store: open the database: %w", err)
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: open the database: %w", err)
	}
	return db, nil
}

// sqliteDialect is SQLite through modernc.org/sqlite. Its write transactions run one at a time, so it takes no
// advisory lock, and it rewrites the store's Postgres SQL into SQLite's.
func sqliteDialect() *dialect {
	return &dialect{name: "sqlite", rewrite: rewriteForSQLite, args: sqliteArgs, serialWrites: true}
}

// sqliteArgs turns the store's parameters into what SQLite stores: arrays as JSON text, JSON as text. A nil slice
// stays NULL, as pgx sends it.
func sqliteArgs(args []any) []any {
	var out []any
	for i, a := range args {
		var v any
		switch x := a.(type) {
		case []string:
			if x == nil {
				v = nil
				break
			}
			b, _ := json.Marshal(x)
			v = string(b)
		case []int64:
			if x == nil {
				v = nil
				break
			}
			b, _ := json.Marshal(x)
			v = string(b)
		case json.RawMessage:
			if x == nil {
				v = nil
				break
			}
			v = canonicalJSON(x)
		case []byte:
			// The store has no binary column: its bytes are JSON, which SQLite reads as text only.
			if x == nil {
				v = nil
				break
			}
			v = canonicalJSON(x)
		case driver.Valuer:
			continue
		default:
			continue
		}
		if out == nil {
			out = append([]any(nil), args...)
		}
		out[i] = v
	}
	if out == nil {
		return args
	}
	return out
}

// canonicalJSON is the text SQLite stores for a JSON value: the text Postgres gives for the same value in a JSONB
// column, with the keys of each object ordered by length and then by bytes, ", " between items and ": " after a
// key. Two spellings of one value then compare equal as text, as JSONB values do, and both backends read back the
// same text. Numbers keep their digits. Text that is not one JSON value is stored as it is.
func canonicalJSON(b []byte) string {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return string(b)
	}
	var out strings.Builder
	if err := writeJSONB(&out, v); err != nil {
		return string(b)
	}
	return out.String()
}

func writeJSONB(w *strings.Builder, v any) error {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b string) int {
			if len(a) != len(b) {
				return len(a) - len(b)
			}
			return strings.Compare(a, b)
		})
		w.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				w.WriteString(", ")
			}
			if err := writeJSONString(w, k); err != nil {
				return err
			}
			w.WriteString(": ")
			if err := writeJSONB(w, x[k]); err != nil {
				return err
			}
		}
		w.WriteByte('}')
	case []any:
		w.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				w.WriteString(", ")
			}
			if err := writeJSONB(w, e); err != nil {
				return err
			}
		}
		w.WriteByte(']')
	case string:
		return writeJSONString(w, x)
	case json.Number:
		w.WriteString(x.String())
	case bool:
		w.WriteString(strconv.FormatBool(x))
	case nil:
		w.WriteString("null")
	default:
		return fmt.Errorf("store: unexpected JSON value %T", v)
	}
	return nil
}

func writeJSONString(w *strings.Builder, s string) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return err
	}
	w.WriteString(strings.TrimSuffix(buf.String(), "\n"))
	return nil
}

// The rewrite works on the SQL with its string literals taken out, so nothing inside a literal changes.

const litMark = '\x00'

// maskLiterals replaces every '...' literal with a numbered mark and returns the literals.
func maskLiterals(q string) (string, []string) {
	var b strings.Builder
	var lits []string
	for i := 0; i < len(q); i++ {
		if q[i] != '\'' {
			b.WriteByte(q[i])
			continue
		}
		j := i + 1
		for j < len(q) {
			if q[j] == '\'' {
				if j+1 < len(q) && q[j+1] == '\'' {
					j += 2
					continue
				}
				break
			}
			j++
		}
		lits = append(lits, q[i:min(j+1, len(q))])
		b.WriteByte(litMark)
		b.WriteString(strconv.Itoa(len(lits) - 1))
		b.WriteByte(litMark)
		i = j
	}
	return b.String(), lits
}

var litRef = regexp.MustCompile("\x00(\\d+)\x00")

func unmaskLiterals(q string, lits []string) string {
	return litRef.ReplaceAllStringFunc(q, func(m string) string {
		n, _ := strconv.Atoi(m[1 : len(m)-1])
		return lits[n]
	})
}

// closeParen returns the index of the parenthesis that closes the one at open.
func closeParen(q string, open int) int {
	depth := 0
	for i := open; i < len(q); i++ {
		switch q[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// openParen returns the index of the parenthesis that the one at end closes.
func openParen(q string, end int) int {
	depth := 0
	for i := end; i >= 0; i-- {
		switch q[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func isWordByte(c byte) bool {
	return c == '_' || c == '.' || c == '$' || c == '?' || c == litMark ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// operandStart returns where the operand that ends just before end begins: a parenthesized group with the
// function name before it, a literal, or a word.
func operandStart(q string, end int) int {
	i := end - 1
	for i >= 0 && q[i] == ' ' {
		i--
	}
	if i < 0 {
		return end
	}
	if q[i] == ')' {
		o := openParen(q, i)
		if o < 0 {
			return i
		}
		j := o
		for j > 0 && isWordByte(q[j-1]) && q[j-1] != litMark {
			j--
		}
		if j < o {
			return j // a function's call
		}
		// agg(...) FILTER (WHERE ...) and agg(...) OVER (...) are one operand with the call before them.
		k := o
		for k > 0 && q[k-1] == ' ' {
			k--
		}
		w := k
		for w > 0 && isWordByte(q[w-1]) && q[w-1] != litMark {
			w--
		}
		if kw := strings.ToUpper(q[w:k]); kw == "FILTER" || kw == "OVER" {
			return operandStart(q, w)
		}
		return o
	}
	if q[i] == litMark {
		j := i - 1
		for j >= 0 && q[j] != litMark {
			j--
		}
		return max(j, 0)
	}
	j := i
	for j > 0 && isWordByte(q[j-1]) {
		j--
	}
	return j
}

var castType = regexp.MustCompile(`^::([a-z][a-z0-9]*)(\[\])?`)

// rewriteCasts turns Postgres's expr::type into SQLite's: CAST for numbers, nothing for the types SQLite stores
// as text (text, date, JSON, arrays) and for parameters and literals, whose values already have their type.
func rewriteCasts(q string) string {
	for {
		k := strings.Index(q, "::")
		if k < 0 {
			return q
		}
		m := castType.FindStringSubmatch(q[k:])
		if m == nil {
			return q
		}
		start := operandStart(q, k)
		operand := strings.TrimSpace(q[start:k])
		var repl string
		bare := operand != "" && (operand[0] == '$' || operand[0] == litMark || (operand[0] >= '0' && operand[0] <= '9'))
		switch {
		case m[2] != "", m[1] == "text", m[1] == "date", m[1] == "jsonb", m[1] == "json", bare:
			repl = operand
		case m[1] == "bigint", m[1] == "int", m[1] == "integer", m[1] == "smallint":
			repl = "CAST(" + operand + " AS INTEGER)"
		case m[1] == "numeric", m[1] == "float8", m[1] == "float4", m[1] == "real", m[1] == "double":
			repl = "CAST(" + operand + " AS REAL)"
		default:
			repl = operand
		}
		q = q[:start] + repl + q[k+len(m[0]):]
	}
}

// rewriteCalls replaces each call of name(...) with what fn makes of its top-level arguments.
func rewriteCalls(q, name string, fn func(args []string) string) string {
	re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(name) + `\s*\(`)
	from := 0
	for {
		loc := re.FindStringIndex(q[from:])
		if loc == nil {
			return q
		}
		s, open := from+loc[0], from+loc[1]-1
		c := closeParen(q, open)
		if c < 0 {
			return q
		}
		repl := fn(splitArgs(q[open+1 : c]))
		q = q[:s] + repl + q[c+1:]
		from = s + len(repl)
	}
}

// splitArgs splits a call's arguments at its top-level commas.
func splitArgs(s string) []string {
	var out []string
	depth, last := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[last:i]))
				last = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[last:]))
}

var (
	anyCall     = regexp.MustCompile(`(?i)=\s*ANY\s*\(`)
	forUpdate   = regexp.MustCompile(`(?i)\s+FOR\s+(NO\s+KEY\s+)?UPDATE(\s+OF\s+[\w, ]+?)?(\s+(SKIP\s+LOCKED|NOWAIT))?\b`)
	placeholder = regexp.MustCompile(`\$(\d+)`)
	ctidWord    = regexp.MustCompile(`\bctid\b`)
	unnestAs    = regexp.MustCompile(`(?i)\bunnest\(([^()]+)\)\s+AS\s+(\w+)\((\w+)\)`)
	// Postgres takes UPDATE t x and DELETE FROM t x; SQLite wants the AS.
	tableAlias = regexp.MustCompile(`(?i)\b(UPDATE|DELETE\s+FROM)\s+(\w+)\s+(\w+)\b`)
)

var returning = regexp.MustCompile(`(?i)\bRETURNING\b`)

// aliasTables writes the AS of an aliased UPDATE or DELETE, and takes the alias off the columns of its RETURNING,
// which SQLite reads only unqualified.
func aliasTables(q string) string {
	var aliases []string
	q = tableAlias.ReplaceAllStringFunc(q, func(m string) string {
		p := tableAlias.FindStringSubmatch(m)
		switch strings.ToUpper(p[2]) {
		case "SET", "ON", "OF", "OR":
			return m // DO UPDATE SET, a trigger's UPDATE ON or UPDATE OF, UPDATE OR ...
		}
		switch strings.ToUpper(p[3]) {
		case "SET", "WHERE", "AS", "RETURNING", "USING":
			return m
		}
		aliases = append(aliases, p[3])
		return p[1] + " " + p[2] + " AS " + p[3]
	})
	if len(aliases) == 0 {
		return q
	}
	locs := returning.FindAllStringIndex(q, -1)
	if locs == nil {
		return q
	}
	at := locs[len(locs)-1][1]
	tail := q[at:]
	for _, a := range aliases {
		tail = regexp.MustCompile(`\b`+regexp.QuoteMeta(a)+`\.`).ReplaceAllString(tail, "")
	}
	return q[:at] + tail
}

// rewriteForSQLite turns the store's Postgres SQL into SQLite's (data-model.md, Storage).
func rewriteForSQLite(query string) string {
	q, lits := maskLiterals(query)
	q = forUpdate.ReplaceAllString(q, "")
	q = aliasTables(q)
	q = rewriteCasts(q)
	// x = ANY(array) matches the elements of a JSON array.
	for {
		loc := anyCall.FindStringIndex(q)
		if loc == nil {
			break
		}
		open := loc[1] - 1
		c := closeParen(q, open)
		if c < 0 {
			break
		}
		q = q[:loc[0]] + "IN (SELECT value FROM json_each(" + strings.TrimSpace(q[open+1:c]) + "))" + q[c+1:]
	}
	// unnest(array) AS t(col) reads the elements of a JSON array as a table.
	q = unnestAs.ReplaceAllString(q, "(SELECT value AS $3 FROM json_each($1)) AS $2")
	q = rewriteCalls(q, "cardinality", func(a []string) string { return "json_array_length(" + a[0] + ")" })
	q = rewriteCalls(q, "array_append", func(a []string) string {
		return "json_insert(" + a[0] + ", '$[#]', " + a[1] + ")"
	})
	q = rewriteCalls(q, "array_remove", func(a []string) string {
		return "(SELECT json_group_array(value) FROM json_each(" + a[0] + ") WHERE value <> " + a[1] + ")"
	})
	q = rewriteCalls(q, "to_char", func(a []string) string { return a[0] })
	q = rewriteCalls(q, "greatest", func(a []string) string { return "max(" + strings.Join(a, ", ") + ")" })
	q = rewriteCalls(q, "least", func(a []string) string { return "min(" + strings.Join(a, ", ") + ")" })
	q = ctidWord.ReplaceAllString(q, "rowid")
	q = placeholder.ReplaceAllString(q, "?$1")
	q = unmaskLiterals(q, lits)
	return strings.ReplaceAll(q, sqliteNextval, "(SELECT value FROM desired_rev_seq)")
}

// sqliteNextval is how the store's SQL takes the next desired revision.
const sqliteNextval = "nextval('desired_rev_seq')"

// sqliteNextvalStep is what the store runs before a statement that takes the next desired revision on SQLite: the
// statement then reads the counter, which this step has advanced in the same transaction.
const sqliteNextvalStep = "UPDATE desired_rev_seq SET value = value + 1"
