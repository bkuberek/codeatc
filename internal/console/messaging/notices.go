package messaging

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// noticeQuoteMax is how much of a notice's text the owner's reply to it quotes, in bytes: notices are short, and the
// owner's own text needs the rest of the body.
const noticeQuoteMax = 2048

// noticeRoute is where a reply to a notice of the console goes, and the body it carries there.
type noticeRoute struct {
	address, body string
	target        target
}

// routeNoticeReply decides where a reply to a notice of the console goes (messaging.md, "Replies to notices of the
// console"). A session answers the console when it names no address, or names owner on an explicitly marked
// acknowledgement notice.
// Other replies addressed to owner remain escalations to the inbox. The owner's reply to a notice of the inbox goes
// to the session the console names for the notice (noticeRecipient), quoting the notice above the owner's text; the
// console chooses that recipient, so the reply names no address of its own. routed is false for a reply that goes as
// any other: a session's reply that names another address.
func routeNoticeReply(ctx context.Context, q *store.Queries, from sender, notice store.Message, address, body string, projects map[string]store.Project) (noticeRoute, bool, error) {
	if from.kind == protocol.FromSession {
		if address != "" && (address != protocol.AddressOwner || notice.NoticeKind != store.NoticeAcknowledgement) {
			return noticeRoute{}, false, nil
		}
		return noticeRoute{address: protocol.AddressConsole, body: body, target: target{console: true}}, true, nil
	}
	if address != "" {
		return noticeRoute{}, false, protocol.Invalid("a reply to a notice of the console goes to the session the console names for it: leave out to")
	}
	recipient, err := noticeRecipient(notice, func(lane string) (*store.Session, error) {
		s, err := q.GetSession(ctx, lane)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		return &s, err
	}, projects)
	if err != nil {
		return noticeRoute{}, false, err
	}
	body = quoteNotice(notice, body)
	if len(body) > protocol.MaxMessageBody {
		return noticeRoute{}, false, protocol.NewError(protocol.CodeTooLarge,
			"with the quoted notice, the body is %d bytes, and at most %d fit", len(body), protocol.MaxMessageBody)
	}
	return noticeRoute{address: protocol.AddressLane + recipient.session.LaneID, body: body, target: target{sessions: []store.Session{recipient.session}}}, true, nil
}

// ownerNoticeOf says whether a message is a notice of the console in the owner's inbox.
func ownerNoticeOf(m store.Message) bool {
	return m.FromKind == store.FromSystem && m.ToLaneID == nil && m.Address == protocol.AddressOwner
}

// noticeDestination carries the recipient and the explanation shown before the owner sends.
type noticeDestination struct {
	session store.Session
	note    string
}

// noticeRecipient uses launch lineage first, falling back only from a gone or ended launching coordinator to the
// project's current live coordinator in the same project. The send and inbox share this decision.
func noticeRecipient(notice store.Message, session func(string) (*store.Session, error), projects map[string]store.Project) (noticeDestination, error) {
	if !ownerNoticeOf(notice) {
		return noticeDestination{}, protocol.Invalid("only a notice of the console to the owner names a session for a reply")
	}
	if notice.AboutLaneID == nil {
		return noticeDestination{}, protocol.Invalid("no session is linked to this notice, so a reply has nowhere to go")
	}
	about, err := session(*notice.AboutLaneID)
	if err != nil {
		return noticeDestination{}, err
	}
	if about == nil {
		return noticeDestination{}, protocol.NewError(protocol.CodeNotFound, "the session this notice is about is gone")
	}
	recipient := about
	label := "the session " + console.SessionRef(*about)
	note := ""
	if about.Role != store.RoleCoordinator && about.CoordinatorLaneID != nil && *about.CoordinatorLaneID != about.LaneID {
		recipient, err = session(*about.CoordinatorLaneID)
		if err != nil {
			return noticeDestination{}, err
		}
		if recipient == nil || recipient.State == store.StateEnded {
			reason := "its launching coordinator is gone"
			if recipient != nil {
				reason = "its launching coordinator " + console.SessionRef(*recipient) + " has ended"
			}
			var fallback *store.Session
			if about.ProjectID != nil {
				p, ok := projects[*about.ProjectID]
				if ok && p.CoordinatorLaneID != nil && *p.CoordinatorLaneID != *about.CoordinatorLaneID {
					fallback, err = session(*p.CoordinatorLaneID)
					if err != nil {
						return noticeDestination{}, err
					}
					if fallback != nil && (fallback.ProjectID == nil || *fallback.ProjectID != *about.ProjectID || fallback.Role != store.RoleCoordinator || fallback.State == store.StateEnded) {
						fallback = nil
					}
				}
			}
			if fallback == nil {
				return noticeDestination{}, protocol.NewError(protocol.CodeLaneEnded, "%s; the project has no live coordinator to receive a reply", reason)
			}
			recipient = fallback
			note = upperFirst(reason) + "; this goes to the project's coordinator " + console.SessionRef(*recipient) + "."
		}
		label = "the coordinator of " + console.SessionRef(*about) + ", " + console.SessionRef(*recipient) + ","
	}
	if recipient.State == store.StateEnded {
		return noticeDestination{}, protocol.NewError(protocol.CodeLaneEnded, "%s has ended, so it cannot get a reply", label)
	}
	if r := receivingOf(*recipient); !r.OK {
		return noticeDestination{}, protocol.NewError(protocol.CodeUndeliverable, "%s cannot receive messages: %s", label, r.Why)
	}
	if notice.NoticeKind == store.NoticeInputWaiting {
		if note != "" {
			note += " "
		}
		note += "The session's input holds unsent text; clear it in the terminal first. A reply to that session waits behind the same text."
	}
	return noticeDestination{session: *recipient, note: note}, nil
}

// quoteNotice is the body of the owner's reply to a notice of the console: a line that names the notice, the notice's
// text with each line quoted, at most noticeQuoteMax bytes of it, then a blank line and the owner's text. The session
// that gets the reply never saw the notice, which went to the owner.
func quoteNotice(notice store.Message, text string) string {
	quoted := notice.Body
	if len(quoted) > noticeQuoteMax {
		cut := noticeQuoteMax
		for cut > 0 && !utf8.RuneStart(quoted[cut]) {
			cut--
		}
		quoted = quoted[:cut] + "…"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Re: the console's notice %s to the owner\n", notice.ID)
	for _, line := range strings.Split(strings.TrimRight(quoted, "\n"), "\n") {
		b.WriteString("> " + line + "\n")
	}
	b.WriteString("\n" + text)
	return b.String()
}
