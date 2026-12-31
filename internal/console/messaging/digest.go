package messaging

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// carried is one message that rides along with another (messaging.md, "Digest"): its ID, who sent it, its kind and
// its body.
type carried struct {
	id, from, kind, body string
}

// withCarried is the body desired state offers for a message that carries held messages: its own body, then each
// carried message, oldest first, under one line that says how many ride along. The whole stays within the body limit
// of desired state, which every atcd checks: a carried message that does not fit whole is named by its ID, sender and
// kind in a last line, and the console's thread shows its body.
func withCarried(body string, riders []carried) string {
	if len(riders) == 0 {
		return body
	}
	noun := "messages ride"
	if len(riders) == 1 {
		noun = "message rides"
	}
	if len(body)+512 > protocol.MaxMessageBody { // the store attaches nothing to such a body; never overflow
		return body
	}
	var b strings.Builder
	b.WriteString(body)
	fmt.Fprintf(&b, "\n\n[atc digest: %d held %s along]", len(riders), noun)
	for i, r := range riders {
		block := "\n--- " + head(r) + "\n" + r.body
		need := len(block)
		if i < len(riders)-1 {
			need += len(byID(riders[i+1:], protocol.MaxMessageBody)) // room to name the rest, should they not fit
		}
		if b.Len()+need <= protocol.MaxMessageBody {
			b.WriteString(block)
			continue
		}
		b.WriteString(byID(riders[i:], protocol.MaxMessageBody-b.Len()))
		break
	}
	return b.String()
}

func head(r carried) string { return r.id + " from " + r.from + " · kind " + r.kind }

// byID is the line that names carried messages by their ID, sender and kind only, within room bytes: the names that
// do not fit become a count.
func byID(riders []carried, room int) string {
	line := fmt.Sprintf("\n... and %d more by ID: ", len(riders))
	for i, r := range riders {
		sep := ""
		if i > 0 {
			sep = "; "
		}
		more := fmt.Sprintf("; and %d more", len(riders)-i)
		next := sep + head(r)
		if i < len(riders)-1 && len(line)+len(next)+len(more) > room || len(line)+len(next) > room {
			if i == 0 {
				return fmt.Sprintf("\n... and %d more", len(riders))
			}
			return line + more
		}
		line += next
	}
	return line
}

// carriedFrom says who sent a carried message, as the recipient's wrapper line would.
func (b *book) carriedFrom(m store.Message) string {
	switch m.FromKind {
	case store.FromOwner:
		return "owner"
	case store.FromSystem:
		return "the console"
	}
	for _, s := range b.sessions {
		if s.LaneID == m.FromID {
			return b.senderAddress(s)
		}
	}
	return protocol.AddressLane + m.FromID
}

// flushDigests delivers every digest whose time has come (store.FlushDueDigests). Storing the digest tells its
// machine; the hub tells the browsers.
func (m *Module) flushDigests(ctx context.Context) {
	machines, err := m.st.FlushDueDigests(ctx)
	if err != nil {
		m.releaseFailed(ctx, "the coordinators' digests could not be delivered", err)
	}
	if len(machines) > 0 {
		m.hub.Poke()
	}
}

// postDeliverNow is the owner's Deliver now: the session's held messages go at once, as one digest.
func (m *Module) postDeliverNow(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	lane := r.PathValue("lane_id")
	if _, err := m.st.GetSession(r.Context(), lane); err != nil {
		return err
	}
	digest, flushed, err := m.st.FlushDigest(r.Context(), lane)
	if err != nil {
		return err
	}
	m.hub.Poke()
	out := map[string]any{"digest_id": nil, "held": 0}
	if flushed {
		out["digest_id"] = digest.ID
	}
	protocol.WriteJSON(w, http.StatusOK, out)
	return nil
}
