package store

import (
	"encoding/json"
	"reflect"
	"testing"
)

// A text array reads from Postgres's text form, with quotes, escapes and NULL, and from a JSON array, which is the
// SQLite form.
func TestAStringArrayReadsBothForms(t *testing.T) {
	cases := []struct {
		src  any
		want []string
	}{
		{nil, nil},
		{"{}", []string{}},
		{"{a}", []string{"a"}},
		{`{a,"b c","\"x\"","back\\slash",NULL,"NULL",""}`, []string{"a", "b c", `"x"`, `back\slash`, "", "NULL", ""}},
		{[]byte("{01ABC,01DEF}"), []string{"01ABC", "01DEF"}},
		{`["a","b c"]`, []string{"a", "b c"}},
		{"[]", []string{}},
	}
	for _, c := range cases {
		var got []string
		if err := (&stringArray{&got}).Scan(c.src); err != nil {
			t.Fatalf("%q: %v", c.src, err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %#v, want %#v", c.src, got, c.want)
		}
	}
	for _, bad := range []any{"a,b", `{"a}`, `{"a"b}`, 7} {
		var got []string
		if err := (&stringArray{&got}).Scan(bad); err == nil {
			t.Errorf("%v: read as %#v, want an error", bad, got)
		}
	}
}

// A JSON column reads into a copy, so the driver can reuse its buffer for the next row.
func TestRawJSONCopiesTheDriversBytes(t *testing.T) {
	buf := []byte(`{"a":1}`)
	var got json.RawMessage
	if err := (&rawJSON{&got}).Scan(buf); err != nil {
		t.Fatal(err)
	}
	copy(buf, `{"b":2}`)
	if string(got) != `{"a":1}` {
		t.Fatalf("got %s after the buffer changed", got)
	}
	if err := (&rawJSON{&got}).Scan(nil); err != nil || got != nil {
		t.Fatalf("NULL read as %q, %v", got, err)
	}
}

// Columns map to fields by db tag, by lower-cased name, and through embedded structs; a tag of "-" leaves a field out.
func TestColumnFields(t *testing.T) {
	type inner struct {
		B string `db:"b_col"`
	}
	type outer struct {
		inner
		A       string `db:"a"`
		Name    string
		Skipped string `db:"-"`
		hidden  string //nolint:unused // an unexported field is never a column
	}
	got := columnFields(reflect.TypeFor[outer]())
	want := map[string][]int{"b_col": {0, 0}, "a": {1}, "name": {2}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
