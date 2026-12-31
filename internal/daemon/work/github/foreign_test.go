package github_test

import (
	"context"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// A detail answered with another repository's issue is not_found, not that issue.
func TestDetailRejectsForeignRepositoryResponse(t *testing.T) {
	r := reader(t, "example/repo", protocol.TrackerConfig{}, func(_ context.Context, _ string, _ map[string]any, out any) error {
		return remote.DecodeGraphQL([]byte(`{"data":{"repository":{"issue":{"__typename":"Issue","number":9,"title":"Foreign","state":"OPEN",
		  "repository":{"nameWithOwner":"example/other"},"body":"foreign body"}}}}`), nil, now, out)
	})
	item, err := r.Item(t.Context(), "#7")
	if err == nil {
		t.Fatalf("requested #7 in example/repo, got item %q with body %q", item.ID, item.Body)
	}
	if code := errorCode(t, err); code != protocol.CodeNotFound {
		t.Fatalf("error code = %q, want %q", code, protocol.CodeNotFound)
	}
}
