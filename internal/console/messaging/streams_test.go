package messaging_test

import (
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// coordinator:<project>/<stream> reaches the project's coordinator while the stream has none of its own, and
// project:<project>/<stream> the stream's live sessions; a stream the project lacks is not_found. The directory lists
// each stream's addresses and each session's stream, and an owner broadcast selects a stream (messaging.md,
// "Addressing", "Owner broadcasts").
func TestStreamAddresses(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("shop")
	billing, err := r.st.CreateStream(r.ctx(), p.ID, store.NewStream{Name: "Billing", Paths: []string{"services/api/billing/"}}, store.OwnerActor(ownerLogin))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.CreateStream(r.ctx(), p.ID, store.NewStream{Name: "Web", Paths: []string{"services/web/"}}, store.OwnerActor(ownerLogin)); err != nil {
		t.Fatal(err)
	}
	first := r.session(alpha, seat{name: "bill-1", role: store.RoleWorker, project: p.ID, stream: billing.ID, socket: "/tmp/cc-socks/bill-1.sock"})
	second := r.session(alpha, seat{name: "bill-2", role: store.RoleWorker, project: p.ID, stream: billing.ID, socket: "/tmp/cc-socks/bill-2.sock"})
	other := r.session(alpha, seat{name: "docs", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/docs.sock"})

	if _, err := alpha.as(first.LaneID, to("coordinator:shop/billing", "done")); !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Fatalf("a stream's address with no live coordinator: %v", err)
	}
	coord := r.session(alpha, seat{name: "coord", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/coord.sock"})
	got, err := alpha.as(first.LaneID, to("coordinator:shop/billing", "done"))
	if err != nil || len(got.Messages) != 1 || got.Messages[0].LaneID != coord.LaneID {
		t.Fatalf("coordinator:shop/billing = %+v, %v", got, err)
	}
	if _, err := alpha.as(first.LaneID, to("coordinator:shop/search", "done")); !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Fatalf("a stream the project lacks: %v", err)
	}
	got, err = alpha.as(first.LaneID, to("project:shop/billing", "heads up"))
	if err != nil || len(got.Messages) != 1 || got.Messages[0].LaneID != second.LaneID {
		t.Fatalf("project:shop/billing = %+v, %v", got, err)
	}
	if _, err := alpha.as(first.LaneID, to("project:shop/web", "hi")); !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Fatalf("a stream with no live session: %v", err)
	}
	// A "/" names a stream: an empty one after it reaches nobody, never the whole project.
	for _, address := range []string{"project:shop/", "coordinator:shop/"} {
		if got, err := alpha.as(first.LaneID, to(address, "hi")); !protocol.IsCode(err, protocol.CodeNotFound) {
			t.Errorf("%s = %+v, %v; want not_found", address, got, err)
		}
	}

	dir, err := alpha.client.Directory(r.ctx(), alpha.epoch)
	if err != nil {
		t.Fatal(err)
	}
	streams := map[string]string{}
	for _, s := range dir.Sessions {
		streams[s.LaneID] = s.Stream
	}
	if streams[first.LaneID] != "billing" || streams[other.LaneID] != "" || streams[coord.LaneID] != "" {
		t.Errorf("directory session streams = %v", streams)
	}
	var listed []protocol.DirectoryStream
	for _, dp := range dir.Projects {
		if dp.Slug == "shop" {
			listed = dp.Streams
		}
	}
	if len(listed) != 2 || listed[0] != (protocol.DirectoryStream{Slug: "billing", Name: "Billing", Coordinator: "coordinator:shop/billing", Broadcast: "project:shop/billing", Live: 2}) ||
		listed[1].Slug != "web" || listed[1].Live != 0 {
		t.Errorf("directory streams = %+v", listed)
	}

	preview := r.mustPreview(protocol.BroadcastSelect{Project: "shop", Stream: "billing"})
	if preview.Count != 2 || preview.Recipients[0].LaneID != first.LaneID || preview.Recipients[1].LaneID != second.LaneID {
		t.Errorf("a stream's broadcast = %+v", preview.Recipients)
	}
	if _, got := r.preview(protocol.BroadcastSelect{Project: "shop", Stream: "search"}); got.StatusCode != http.StatusNotFound {
		t.Errorf("a stream the project lacks = %d %s", got.StatusCode, got.Body)
	}
	if _, got := r.preview(protocol.BroadcastSelect{Stream: "billing"}); got.StatusCode != http.StatusBadRequest {
		t.Errorf("a stream without its project = %d %s", got.StatusCode, got.Body)
	}
}
