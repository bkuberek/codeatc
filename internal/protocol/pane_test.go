package protocol_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The key grammar of the pane API, as RopeShift's panekeys tests pin it.
func TestParsePaneKeys(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"Enter", []string{"Enter"}},
		{"enter", []string{"Enter"}},
		{"Shift-Tab", []string{"BTab"}},
		{"Ctrl-O", []string{"C-o"}},
		{"ctrl-x CTRL-S", []string{"C-x", "C-s"}},
		{"Alt-x", []string{"M-x"}},
		{"Ctrl-Alt-x", []string{"C-M-x"}},
		{"Ctrl--", []string{"C--"}},
		{"Shift-Up", []string{"S-Up"}},
		{"A", []string{"A"}},
		{"y Enter", []string{"y", "Enter"}},
		{"F12", []string{"F12"}},
		{"Space", []string{"Space"}},
		{"é", []string{"é"}},
	}
	for _, tt := range tests {
		got, err := protocol.ParsePaneKeys(tt.in)
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%q: %v, %v; want %v", tt.in, got, err, tt.want)
		}
	}
	bad := []string{
		"", " ", "Enter ", " Enter", "Enter  Enter", "Shift-a", "Ctrl-Ctrl-x", "Bogus", "ab", "Ctrl-", "Enter\n", "Esc\x1b",
		strings.Repeat("x ", 9)[:17], strings.Repeat("Enter ", 50), "\xff",
	}
	for _, in := range bad {
		if keys, err := protocol.ParsePaneKeys(in); err == nil {
			t.Errorf("%q parsed as %v", in, keys)
		}
	}
	if _, err := protocol.ParsePaneKeys(strings.Repeat("x ", 8)[:15]); err != nil {
		t.Errorf("eight chords are refused: %v", err)
	}
}

func TestPaneInputBecomesAnAction(t *testing.T) {
	tests := []struct {
		name string
		in   protocol.PaneInput
		want protocol.PaneAction
		ok   bool
	}{
		{"text", protocol.PaneInput{Text: "hello"}, protocol.PaneAction{Text: "hello"}, true},
		{"text and enter", protocol.PaneInput{Text: "hello", Enter: true}, protocol.PaneAction{Text: "hello", Keys: []string{"Enter"}}, true},
		{"keys", protocol.PaneInput{Key: "Ctrl-C"}, protocol.PaneAction{Keys: []string{"C-c"}}, true},
		{"nothing", protocol.PaneInput{}, protocol.PaneAction{}, false},
		{"enter alone", protocol.PaneInput{Enter: true}, protocol.PaneAction{}, false},
		{"text and keys", protocol.PaneInput{Text: "x", Key: "Enter"}, protocol.PaneAction{}, false},
		{"enter and keys", protocol.PaneInput{Enter: true, Key: "Enter"}, protocol.PaneAction{}, false},
		{"control character", protocol.PaneInput{Text: "a\x1bb"}, protocol.PaneAction{}, false},
		{"newline", protocol.PaneInput{Text: "a\nb"}, protocol.PaneAction{}, false},
		{"too long", protocol.PaneInput{Text: strings.Repeat("x", protocol.MaxPaneText+1)}, protocol.PaneAction{}, false},
		{"longest text", protocol.PaneInput{Text: strings.Repeat("x", protocol.MaxPaneText)}, protocol.PaneAction{Text: strings.Repeat("x", protocol.MaxPaneText)}, true},
	}
	for _, tt := range tests {
		got, err := tt.in.Action()
		if (err == nil) != tt.ok {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}
		if tt.ok && (got.Text != tt.want.Text || !slices.Equal(got.Keys, tt.want.Keys)) {
			t.Errorf("%s: action %+v, want %+v", tt.name, got, tt.want)
		}
	}
	frame := protocol.PaneAction{Text: "hi", Keys: []string{"Enter"}}.Frame("r1")
	if err := frame.Validate(); err != nil || frame.Type != protocol.FrameInput {
		t.Errorf("frame %+v: %v", frame, err)
	}
}

func TestScrollbackLines(t *testing.T) {
	tests := []struct {
		in   []string
		want int
		ok   bool
	}{
		{nil, protocol.DefaultPaneScrollback, true},
		{[]string{"1"}, 1, true},
		{[]string{"10000"}, 10000, true},
		{[]string{"0"}, 0, false},
		{[]string{"10001"}, 0, false},
		{[]string{"x"}, 0, false},
		{[]string{"1", "2"}, 0, false},
	}
	for _, tt := range tests {
		got, err := protocol.ScrollbackLines(tt.in)
		if (err == nil) != tt.ok || (tt.ok && got != tt.want) {
			t.Errorf("%v: %d, %v", tt.in, got, err)
		}
	}
}

func TestRelayFramesRefuseWhatTheSpecRefuses(t *testing.T) {
	console := []string{
		`{"type":"resize","cols":1,"rows":40}`,
		`{"type":"resize","cols":120,"rows":1001}`,
		`{"type":"input","req_id":"r"}`,
		`{"type":"input","text":"x"}`,
		`{"type":"input","req_id":"r","text":"a\u001bb"}`,
		`{"type":"input","req_id":"r","keys":["","Enter"]}`,
		`{"type":"scrollback","req_id":"r","lines":0}`,
		`{"type":"scrollback","req_id":"r","lines":10001}`,
		`{"type":"exit","reason":"detached"}`,
		`{"type":"nope"}`,
		`{"cols":2,"rows":2}`,
		`[]`,
		`not json`,
	}
	for _, raw := range console {
		if frame, err := protocol.DecodeConsoleFrame([]byte(raw)); err == nil {
			t.Errorf("console frame %s accepted as %#v", raw, frame)
		}
	}
	daemon := []string{
		`{"type":"exit","reason":"left"}`,
		`{"type":"screen","lane_id":"x","generation":1,"screen":""}`,
		`{"type":"lane","lane_id":"01JF2SESS10N00000000000000","generation":0,"state":"idle"}`,
		`{"type":"ack"}`,
		`{"type":"error","code":"x"}`,
		`{"type":"summary","at_ms":0}`,
		`{"type":"summary","at_ms":1,"machine":{"memory_pressure":"loud"}}`,
		`{"type":"resize","cols":2,"rows":2}`,
	}
	for _, raw := range daemon {
		if frame, err := protocol.DecodeDaemonFrame([]byte(raw)); err == nil {
			t.Errorf("daemon frame %s accepted as %#v", raw, frame)
		}
	}
	if _, err := protocol.EncodeFrame(protocol.Resize{Type: "resize", Cols: 1, Rows: 1}); err == nil {
		t.Error("an invalid frame was encoded")
	}
	if _, err := protocol.EncodeFrame(protocol.Resize{Type: "wrong", Cols: 80, Rows: 24}); err == nil {
		t.Error("a frame whose type does not match its kind was encoded")
	}
}

// An empty summary still writes its sessions as a list.
func TestSummaryWritesAnEmptyList(t *testing.T) {
	load := protocol.MachineLoad{MemoryPressure: protocol.PressureNormal}
	raw, err := protocol.EncodeFrame(protocol.NewSummary(1765690012000, load, nil))
	if err != nil || !strings.Contains(string(raw), `"sessions":[]`) {
		t.Errorf("summary %s, %v", raw, err)
	}
	var back map[string]any
	if err := json.Unmarshal(raw, &back); err != nil || back["type"] != "summary" {
		t.Errorf("summary decodes to %v, %v", back, err)
	}
}

func TestCommandPaneInputRequiresASeparateEnter(t *testing.T) {
	action, err := (protocol.PaneInput{Command: true, Text: "/compact keep the plan", Enter: true}).Action()
	if err != nil {
		t.Fatal(err)
	}
	frame := action.Frame("command")
	if !frame.Command || frame.Validate() != nil {
		t.Fatalf("command frame: %+v", frame)
	}
	for _, keys := range [][]string{nil, {"C-m"}, {"Enter", "Enter"}} {
		frame.Keys = keys
		if frame.Validate() == nil {
			t.Errorf("accepted command keys %v", keys)
		}
	}
}

// A guarded Enter names its request, the session's generation and one slash-command line, and an atcd decodes it.
func TestCommandEnterFrame(t *testing.T) {
	data, err := protocol.EncodeFrame(protocol.NewCommandEnter("r1", 2, "/compact keep the plan"))
	if err != nil {
		t.Fatal(err)
	}
	frame, err := protocol.DecodeConsoleFrame(data)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := frame.(protocol.CommandEnter); !ok || got.ReqID != "r1" || got.Generation != 2 || got.Text != "/compact keep the plan" {
		t.Fatalf("decoded %#v", frame)
	}
	for _, bad := range []protocol.CommandEnter{
		protocol.NewCommandEnter("", 1, "/compact"),
		protocol.NewCommandEnter("r1", 0, "/compact"),
		protocol.NewCommandEnter("r1", 1, "compact"),
		protocol.NewCommandEnter("r1", 1, "/compact\nrm"),
		protocol.NewCommandEnter("r1", 1, "/"+strings.Repeat("x", protocol.MaxPaneText)),
	} {
		if _, err := protocol.EncodeFrame(bad); err == nil {
			t.Errorf("%+v encoded", bad)
		}
	}
	if !slices.Contains(protocol.KnownFeatures, protocol.FeatureCommandEnter) {
		t.Fatal("command_enter is not a known feature")
	}
}
