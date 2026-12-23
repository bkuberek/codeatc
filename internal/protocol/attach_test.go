package protocol_test

import (
	"net/url"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestAttachParams(t *testing.T) {
	parse := func(raw string) (protocol.AttachParams, error) {
		values, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		return protocol.ParseAttachParams(values)
	}
	got, err := parse("cols=120&rows=40&read_only=0")
	if err != nil || got != (protocol.AttachParams{Cols: 120, Rows: 40}) {
		t.Errorf("plain attach: %+v, %v", got, err)
	}
	got, err = parse("cols=2&rows=1000&read_only=1&confirm=observed")
	if err != nil || got != (protocol.AttachParams{Cols: 2, Rows: 1000, ReadOnly: true, Confirmed: true}) {
		t.Errorf("limits attach: %+v, %v", got, err)
	}
	for _, bad := range []string{
		"", "cols=120&rows=40", "cols=1&rows=40&read_only=0", "cols=120&rows=1001&read_only=0", "cols=x&rows=40&read_only=0",
		"cols=120&rows=&read_only=0", "cols=120&rows=40&read_only=true", "cols=120&rows=40&read_only=0&confirm=yes",
	} {
		if p, err := parse(bad); protocol.CodeOf(err) != protocol.CodeInvalid {
			t.Errorf("%q parsed as %+v, %v", bad, p, err)
		}
	}
	// What a page writes is what the console reads.
	for _, p := range []protocol.AttachParams{{Cols: 80, Rows: 24}, {Cols: 80, Rows: 24, ReadOnly: true}, {Cols: 80, Rows: 24, Confirmed: true}} {
		if back, err := parse(p.Query()); err != nil || back != p {
			t.Errorf("%+v became %q and then %+v, %v", p, p.Query(), back, err)
		}
	}
	interactive := protocol.AttachParams{Cols: 80, Rows: 24}
	readOnly := protocol.AttachParams{Cols: 80, Rows: 24, ReadOnly: true}
	confirmed := protocol.AttachParams{Cols: 80, Rows: 24, Confirmed: true}
	if !interactive.NeedsConfirmation(protocol.KindObserved) || interactive.NeedsConfirmation(protocol.KindManaged) ||
		readOnly.NeedsConfirmation(protocol.KindObserved) || confirmed.NeedsConfirmation(protocol.KindObserved) {
		t.Error("the confirmation rule is not interactive attach to an observed session without confirm=observed")
	}
}
