package messaging

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A missing launching coordinator still falls back, even when no session can be read for its retained lane ID.
func TestAMissingNoticeCoordinatorFallsBack(t *testing.T) {
	project, old, worker, current := "project", "old", "worker", "current"
	sessions := map[string]*store.Session{
		worker:  {LaneID: worker, ProjectID: &project, CoordinatorLaneID: &old, Role: store.RoleWorker},
		current: {LaneID: current, ProjectID: &project, Role: store.RoleCoordinator, State: store.StateIdle, Provider: store.ProviderClaude, Messaging: []byte(`{"socket_path":"/tmp/cc-socks/current.sock","peer_protocol":1}`)},
	}
	got, err := noticeRecipient(store.Message{FromKind: store.FromSystem, Address: protocol.AddressOwner, AboutLaneID: &worker}, func(lane string) (*store.Session, error) { return sessions[lane], nil }, map[string]store.Project{project: {ID: project, CoordinatorLaneID: &current}})
	if err != nil || got.session.LaneID != current || !strings.Contains(got.note, "is gone") {
		t.Fatalf("destination = %+v, %v", got, err)
	}
}
