package protocol_test

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestLaunchQueueTTL(t *testing.T) {
	for _, test := range []struct {
		queue bool
		ttl   string
		want  time.Duration
		valid bool
	}{
		{false, "", 0, true}, {true, "", 30 * time.Minute, true}, {true, "1m", time.Minute, true}, {true, "24h", 24 * time.Hour, true},
		{false, "30m", 0, false}, {true, "59s", 0, false}, {true, "24h1s", 0, false}, {true, "nonsense", 0, false}, {true, "-1m", 0, false},
	} {
		got, err := protocol.QueueTTL(test.queue, test.ttl)
		if (err == nil) != test.valid || err == nil && got != test.want {
			t.Errorf("queue=%v ttl=%q: %v %v", test.queue, test.ttl, got, err)
		}
	}
	for _, in := range []protocol.LabLaunch{
		{Machine: "any", Provider: "claude", Queue: true}, {Machine: "alpha", Provider: "claude", Queue: true, Override: true},
	} {
		if in.Validate() == nil {
			t.Errorf("invalid input accepted: %+v", in)
		}
	}
}
