package store

import "testing"

// The SQLite rewrite of the store's Postgres SQL, statement by statement (data-model.md, Storage).
func TestRewriteForSQLite(t *testing.T) {
	cases := []struct{ in, want string }{
		{"SELECT * FROM t WHERE a = $1 AND b = $12", "SELECT * FROM t WHERE a = ?1 AND b = ?12"},
		{"SELECT a FROM t WHERE id = $1 FOR UPDATE", "SELECT a FROM t WHERE id = ?1"},
		{"SELECT 'it''s $1 ::text', x::text FROM t", "SELECT 'it''s $1 ::text', x FROM t"},
		{"SELECT count(*)::int, sum(a)::bigint, (b / 2)::numeric, $3::date, 0::bigint AS t, $4::text[]",
			"SELECT CAST(count(*) AS INTEGER), CAST(sum(a) AS INTEGER), CAST((b / 2) AS REAL), ?3, 0 AS t, ?4"},
		{"SELECT count(*) FILTER (WHERE x IN ('a', 'b'))::int AS failed",
			"SELECT CAST(count(*) FILTER (WHERE x IN ('a', 'b')) AS INTEGER) AS failed"},
		{"SELECT sum(x)::float8", "SELECT CAST(sum(x) AS REAL)"},
		{"WHERE id = ANY($1::text[]) AND $2 = ANY (folder_ids)",
			"WHERE id IN (SELECT value FROM json_each(?1)) AND ?2 IN (SELECT value FROM json_each(folder_ids))"},
		{"WHERE cardinality($1::text[]) = 0", "WHERE json_array_length(?1) = 0"},
		{"SET a = array_append(p.a, $1)", "SET a = json_insert(p.a, '$[#]', ?1)"},
		{"SET a = array_remove(a, $1)", "SET a = (SELECT json_group_array(value) FROM json_each(a) WHERE value <> ?1)"},
		{"SELECT to_char(day, 'YYYY-MM-DD') AS day", "SELECT day AS day"},
		{"SET h = greatest(h, $2), l = least(a, b, c)", "SET h = max(h, ?2), l = min(a, b, c)"},
		{"UPDATE schedules s SET paused = true WHERE NOT s.paused RETURNING s.id",
			"UPDATE schedules AS s SET paused = true WHERE NOT s.paused RETURNING id"},
		{"INSERT INTO t (a) VALUES ($1) ON CONFLICT (a) DO UPDATE SET a = EXCLUDED.a",
			"INSERT INTO t (a) VALUES (?1) ON CONFLICT (a) DO UPDATE SET a = EXCLUDED.a"},
		{"DELETE FROM t WHERE ctid IN (SELECT x.ctid FROM t x LIMIT 5)", "DELETE FROM t WHERE rowid IN (SELECT x.rowid FROM t x LIMIT 5)"},
		{"SET desired_rev = nextval('desired_rev_seq')", "SET desired_rev = (SELECT value FROM desired_rev_seq)"},
		{"FROM unnest($1::text[]) AS m(id)", "FROM (SELECT value AS id FROM json_each(?1)) AS m"},
	}
	for _, c := range cases {
		if got := rewriteForSQLite(c.in); got != c.want {
			t.Errorf("rewrite of\n  %s\ngot\n  %s\nwant\n  %s", c.in, got, c.want)
		}
	}
}

// SQLite stores JSON as Postgres prints JSONB: keys by length then bytes, ", " and ": ".
func TestCanonicalJSONIsJSONBText(t *testing.T) {
	cases := map[string]string{
		`{"total":2,"counts":{"todo":2},"ready":1}`: `{"ready": 1, "total": 2, "counts": {"todo": 2}}`,
		`[1, 2.50,"a<b"]`:       `[1, 2.50, "a<b"]`,
		` {"b":null,"a":true} `: `{"a": true, "b": null}`,
		`not json`:              `not json`,
	}
	for in, want := range cases {
		if got := canonicalJSON([]byte(in)); got != want {
			t.Errorf("canonicalJSON(%s) = %s, want %s", in, got, want)
		}
	}
}
