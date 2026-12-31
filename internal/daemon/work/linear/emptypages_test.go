package linear

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

// A page that adds no issue while another page is promised fails the read at once.
func TestEmptyPagesFailFast(t *testing.T) {
	calls := 0
	r := reader(t, func(_ context.Context, _ string, _ map[string]any, out any) error {
		calls++
		return json.Unmarshal([]byte(fmt.Sprintf(`{"issues":{"nodes":[],"pageInfo":{"hasNextPage":true,"endCursor":"c%d"}}}`, calls)), out)
	}, Config{})
	_, err := r.Snapshot(t.Context())
	if err == nil || calls > 1 {
		t.Fatalf("err=%v after %d requests; want a fail-closed error on the first empty page", err, calls)
	}
}
