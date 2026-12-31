package messaging

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestWithCarriedStaysWithinTheBodyLimit(t *testing.T) {
	if got := withCarried("hi", nil); got != "hi" {
		t.Fatalf("no riders = %q", got)
	}
	one := withCarried("hi", []carried{{id: "01A", from: "w1", kind: "notice", body: "fyi"}})
	if one != "hi\n\n[atc digest: 1 held message rides along]\n--- 01A from w1 · kind notice\nfyi" {
		t.Fatalf("one rider = %q", one)
	}
	// A body that leaves no room carries nothing in its text (the store attaches nothing to it).
	full := strings.Repeat("x", protocol.MaxMessageBody-100)
	if got := withCarried(full, []carried{{id: "01A", from: "w1", kind: "notice", body: "fyi"}}); got != full {
		t.Fatal("a full body was extended")
	}
	// Many large riders: the first fit whole, the rest are named, and some only counted.
	var riders []carried
	for range 40 {
		riders = append(riders, carried{id: strings.Repeat("0", 26), from: "codeatc-worker-12", kind: "notice", body: strings.Repeat("y", 1500)})
	}
	got := withCarried("done", riders)
	if len(got) > protocol.MaxMessageBody {
		t.Fatalf("%d bytes, over the limit", len(got))
	}
	if !strings.Contains(got, "[atc digest: 40 held messages ride along]") || !strings.Contains(got, "more by ID: ") {
		t.Fatalf("the overflow is not named: %q", got[len(got)-200:])
	}
	if strings.Count(got, "\n--- ") < 3 {
		t.Fatalf("fewer riders than fit were written whole: %d", strings.Count(got, "\n--- "))
	}
}
