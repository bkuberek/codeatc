package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMigration0035PreservesUnattributedUsageAndItsConstraints(t *testing.T) {
	s := storetest.OpenAt(t, 35)
	if err := s.RawExec(t.Context(), `INSERT INTO usage_minute(machine_id,provider,minute_at,input_tokens,detail) VALUES('alpha','claude',60000,42,'{"tool_calls":{"read":2}}')`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListUsageMinutes(t.Context(), store.UsageMinuteFilter{})
	if err != nil || len(rows) != 1 || rows[0].InputTokens != 42 || rows[0].SubscriptionID != nil || rows[0].SubscriptionBucket != "" {
		t.Fatalf("migration lost old usage: %+v %v", rows, err)
	}
	if err := s.RawExec(t.Context(), `INSERT INTO usage_minute(machine_id,provider,minute_at) VALUES('beta','other',60000)`); err == nil {
		t.Fatal("provider constraint lost")
	}
	if err := s.RawExec(t.Context(), `INSERT INTO usage_minute(machine_id,provider,minute_at) VALUES('beta','claude',60001)`); err == nil {
		t.Fatal("minute boundary constraint lost")
	}
}
