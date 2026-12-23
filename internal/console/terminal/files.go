package terminal

import (
	"errors"
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The owner's file deliveries from the terminal page (terminal.md, "Files from the browser"): the files the owner
// uploaded go to the pane's machine, whose atcd types their paths at the prompt.

func (m *Module) registerFiles(r *console.Routes) {
	r.Owner(protocol.PatternSessionFiles, m.postFiles)
	r.Owner(protocol.PatternTerminalFiles, m.postFiles)
	r.Owner(protocol.PatternFileDelivery, m.getFileDelivery)
}

// filesRequest is the body of the delivery routes.
type filesRequest struct {
	ID          string   `json:"id"`
	Attachments []string `json:"attachments"`
	Confirm     string   `json:"confirm"`
}

// deliveryView is a delivery as the owner's routes answer it: the row, and whether it waits past its time.
type deliveryView struct {
	store.FileDelivery
	Expired bool `json:"expired"`
}

func (m *Module) viewDelivery(d store.FileDelivery) deliveryView {
	expired := d.State == protocol.DeliveryPending && m.routes.Store().Now().UnixMilli() >= d.ExpiresAt
	return deliveryView{FileDelivery: d, Expired: expired}
}

// postFiles asks for a delivery to a session's or a terminal's pane. The checks run in the order of terminal.md;
// a repeat of a stored delivery's ID is answered from its row, whatever became of the pane since.
func (m *Module) postFiles(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var body filesRequest
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		return err
	}
	if !protocol.ValidULID(body.ID) {
		return protocol.Invalid("id is a ULID the browser makes for the delivery")
	}
	if len(body.Attachments) < 1 || len(body.Attachments) > protocol.MaxAttachments {
		return protocol.Invalid("a delivery carries 1 to %d files", protocol.MaxAttachments)
	}
	laneID, terminalID := r.PathValue("lane_id"), r.PathValue("terminal_id")
	st := m.routes.Store()
	n := store.NewFileDelivery{ID: body.ID, LaneID: laneID, TerminalID: terminalID, Attachments: body.Attachments, RequestedBy: owner.Login}
	if old, err := st.GetFileDelivery(r.Context(), body.ID); err == nil {
		n.MachineID, n.Generation = old.MachineID, deref(old.Generation)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	} else {
		target, machine, err := m.viewable(r.Context(), laneID, terminalID)
		if err != nil {
			return err
		}
		if target.Kind == store.KindObserved && body.Confirm != protocol.ConfirmObserved {
			return protocol.NewError(protocol.CodeObservedConfirmationRequired,
				"typing into a session the console did not launch needs \"confirm\": %q", protocol.ConfirmObserved)
		}
		if !protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureTerminalFiles) {
			return protocol.NewError(protocol.CodeTerminalFilesUnsupported, "%s's atcd cannot take files from the terminal page: upgrade it", machine.Name)
		}
		n.MachineID, n.Generation = machine.ID, target.Generation
	}
	d, created, err := st.CreateFileDelivery(r.Context(), n)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
		m.routes.Hub().Poke()
	}
	protocol.WriteJSON(w, status, map[string]any{"delivery": m.viewDelivery(d)})
	return nil
}

func (m *Module) getFileDelivery(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	d, err := m.routes.Store().GetFileDelivery(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"delivery": m.viewDelivery(d)})
	return nil
}
