package protocol

import (
	"strings"
	"testing"
	"time"
)

func validAsk() RequestAsk {
	return RequestAsk{ID: "01JH2ZZZZZZZZZZZZZZZZZZZZZ", Question: "Which store?", Options: []string{"Postgres", "SQLite"}, Kind: RequestDecision}
}

func TestCheckRequest(t *testing.T) {
	cases := []struct {
		name string
		edit func(*RequestAsk)
		code string
	}{
		{"valid", func(*RequestAsk) {}, ""},
		{"no id", func(a *RequestAsk) { a.ID = "" }, CodeInvalid},
		{"empty question", func(a *RequestAsk) { a.Question = "  " }, CodeInvalid},
		{"question at 500", func(a *RequestAsk) { a.Question = strings.Repeat("q", 500) }, ""},
		{"question at 501", func(a *RequestAsk) { a.Question = strings.Repeat("q", 501) }, CodeTooLarge},
		{"question on two lines", func(a *RequestAsk) { a.Question = "a\nb" }, CodeInvalid},
		{"question with a tab", func(a *RequestAsk) { a.Question = "a\tb" }, CodeInvalid},
		{"question not UTF-8", func(a *RequestAsk) { a.Question = "\xff" }, CodeInvalid},
		{"one option", func(a *RequestAsk) { a.Options = []string{"Yes"} }, CodeInvalid},
		{"six options", func(a *RequestAsk) { a.Options = []string{"a", "b", "c", "d", "e", "f"} }, ""},
		{"seven options", func(a *RequestAsk) { a.Options = []string{"a", "b", "c", "d", "e", "f", "g"} }, CodeInvalid},
		{"option at 64", func(a *RequestAsk) { a.Options[0] = strings.Repeat("o", 64) }, ""},
		{"option at 65", func(a *RequestAsk) { a.Options[0] = strings.Repeat("o", 65) }, CodeTooLarge},
		{"empty option", func(a *RequestAsk) { a.Options[0] = "" }, CodeInvalid},
		{"padded option", func(a *RequestAsk) { a.Options[0] = " Postgres" }, CodeInvalid},
		{"option with a control", func(a *RequestAsk) { a.Options[0] = "Post\x07gres" }, CodeInvalid},
		{"options equal ignoring case", func(a *RequestAsk) { a.Options = []string{"Yes", "YES"} }, CodeInvalid},
		{"detail at 6000", func(a *RequestAsk) { a.Detail = strings.Repeat("d", 6000) }, ""},
		{"detail at 6001", func(a *RequestAsk) { a.Detail = strings.Repeat("d", 6001) }, CodeTooLarge},
		{"detail with lines and tabs", func(a *RequestAsk) { a.Detail = "a\n\tb\n" }, ""},
		{"detail with a carriage return", func(a *RequestAsk) { a.Detail = "a\r\nb" }, CodeInvalid},
		{"kind approval", func(a *RequestAsk) { a.Kind = RequestApproval }, ""},
		{"kind check", func(a *RequestAsk) { a.Kind = RequestCheck }, ""},
		{"unknown kind", func(a *RequestAsk) { a.Kind = "vote" }, CodeInvalid},
		{"expiry at 1 minute", func(a *RequestAsk) { a.ExpiresInMs = time.Minute.Milliseconds() }, ""},
		{"expiry below 1 minute", func(a *RequestAsk) { a.ExpiresInMs = time.Minute.Milliseconds() - 1 }, CodeInvalid},
		{"expiry at 7 days", func(a *RequestAsk) { a.ExpiresInMs = (168 * time.Hour).Milliseconds() }, ""},
		{"expiry past 7 days", func(a *RequestAsk) { a.ExpiresInMs = (168 * time.Hour).Milliseconds() + 1 }, CodeInvalid},
		{"an item", func(a *RequestAsk) { a.Item = "Print budget" }, ""},
		{"an item of 200 bytes", func(a *RequestAsk) { a.Item = strings.Repeat("x", MaxRequestItem) }, ""},
		{"an item past 200 bytes", func(a *RequestAsk) { a.Item = strings.Repeat("x", MaxRequestItem+1) }, CodeTooLarge},
		{"a blank item", func(a *RequestAsk) { a.Item = "  " }, CodeInvalid},
		{"an item on two lines", func(a *RequestAsk) { a.Item = "K1\nK2" }, CodeInvalid},
		{"six files", func(a *RequestAsk) {
			a.Attachments = []string{"01JH2ZZZZZZZZZZZZZZZZZZZZ1", "01JH2ZZZZZZZZZZZZZZZZZZZZ2", "01JH2ZZZZZZZZZZZZZZZZZZZZ3",
				"01JH2ZZZZZZZZZZZZZZZZZZZZ4", "01JH2ZZZZZZZZZZZZZZZZZZZZ5", "01JH2ZZZZZZZZZZZZZZZZZZZZ6"}
		}, CodeInvalid},
		{"a file named twice", func(a *RequestAsk) {
			a.Attachments = []string{"01JH2ZZZZZZZZZZZZZZZZZZZZ1", "01JH2ZZZZZZZZZZZZZZZZZZZZ1"}
		}, CodeInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := validAsk()
			c.edit(&a)
			err := CheckRequest(a)
			switch {
			case c.code == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case c.code != "" && (err == nil || err.Detail.Code != c.code):
				t.Fatalf("got %v, want %s", err, c.code)
			}
		})
	}
}

func TestCheckNoteAndComment(t *testing.T) {
	if CheckNote(strings.Repeat("n", 800)) != nil || CheckNote(strings.Repeat("n", 801)).Detail.Code != CodeTooLarge {
		t.Fatal("the note's size")
	}
	if CheckComment(strings.Repeat("c", 2000)) != nil || CheckComment(strings.Repeat("c", 2001)).Detail.Code != CodeTooLarge {
		t.Fatal("the comment's size")
	}
	if CheckComment("a\nb\tc") != nil || CheckComment("a\x00b") == nil || CheckNote("a\x1bb") == nil {
		t.Fatal("control characters")
	}
	if (RequestAnswerBody{Option: " "}).Check() == nil || (RequestAnswerBody{Option: "Yes"}).Check() != nil {
		t.Fatal("the answer's option")
	}
}

func TestMatchOption(t *testing.T) {
	options := []string{"SQLite", "sqlite3", "Postgres"}
	for _, c := range []struct {
		in    string
		index int
		ok    bool
	}{{"SQLite", 0, true}, {"sqlite", 0, true}, {"POSTGRES", 2, true}, {"sqlite3", 1, true}, {"mysql", 0, false}} {
		i, ok := MatchOption(options, c.in)
		if i != c.index || ok != c.ok {
			t.Errorf("MatchOption(%q) = %d, %v", c.in, i, ok)
		}
	}
	if !strings.Contains(NoSuchOption(options, "mysql").Detail.Message, `"Postgres"`) {
		t.Error("the refusal lists the labels")
	}
}

func TestRequestBodies(t *testing.T) {
	id := "01JH2ZZZZZZZZZZZZZZZZZZZZZ"
	expires := time.Date(2026, 12, 22, 14, 0, 30, 0, time.UTC).UnixMilli()
	got := RequestBody(RequestText{
		ID: id, Kind: RequestDecision, ExpiresAt: expires, Question: "Which store should the cache use?",
		Options: []string{"Postgres", "SQLite"}, Detail: "Some detail.\n", ForCoordinator: true,
	})
	want := "[request " + id + " · decision · expires 2026-12-22T14:00Z]\nWhich store should the cache use?\n\nOptions:\n1. Postgres\n2. SQLite\n\n" +
		"Detail:\nSome detail.\n\nAnswer with atc_answer_request (request_id " + id +
		", option: one of the labels above), or pass it to the owner with atc_escalate. A reply with atc send does not answer it.\n"
	if got != want {
		t.Fatalf("coordinator's copy:\n%q\nwant\n%q", got, want)
	}
	owner := RequestBody(RequestText{ID: id, Kind: RequestCheck, ExpiresAt: expires, Question: "Is it on?", Options: []string{"Yes", "No"},
		Escalated: SystemEscalatedLine(EscalatedCoordinatorEnded)})
	if !strings.HasSuffix(owner, "2. No\n\nEscalated by the console: the coordinator ended before answering.\n") {
		t.Fatalf("owner's copy = %q", owner)
	}
	if got := AnswerBody(id, "SQLite", "the owner", ""); got != "[answer "+id+"] SQLite\nAnswered by the owner.\n" {
		t.Fatalf("answer = %q", got)
	}
	if got := ExpiredBody(id, expires); got != "[expired "+id+"]\nNo answer came before 2026-12-22T14:00Z.\n" {
		t.Fatalf("expired = %q", got)
	}
	for _, body := range []string{got, AnswerBody(id, "Two words", "the owner", "x"), CanceledBody(id, CanceledByAsker), EscalatedBody(id, false), owner} {
		word, gotID, _, ok := RequestFirstLine(body)
		if !ok || gotID != id || word == "" {
			t.Fatalf("first line of %q: %s %s %v", body, word, gotID, ok)
		}
	}
	if _, _, rest, _ := RequestFirstLine(AnswerBody(id, "Two words", "the owner", "")); rest != "Two words" {
		t.Fatalf("the answer's option = %q", rest)
	}
}

func TestMediaTypeOf(t *testing.T) {
	text := []byte("# Notes\n\nplain words\n")
	html := []byte("<!DOCTYPE html><html><body><script>x()</script></body></html>")
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	for _, c := range []struct {
		head []byte
		name string
		want string
		ok   bool
	}{
		{text, "notes.md", MediaMarkdown, true},
		{text, "notes.MARKDOWN", MediaMarkdown, true},
		{text, "page.html", MediaHTML, true},
		{text, "page.htm", MediaHTML, true},
		{text, "notes.txt", MediaPlainText, true},
		{html, "notes.txt", MediaHTML, true},
		{html, "image.png", MediaHTML, true},
		{png, "page.html", MediaPNG, true},
		{[]byte{0, 1, 2, 3, 0xff}, "x.md", "", false},
	} {
		got, ok := MediaTypeOf(c.head, c.name)
		if got != c.want || ok != c.ok {
			t.Errorf("MediaTypeOf(%q) = %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}
