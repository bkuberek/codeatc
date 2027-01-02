//go:build browser

package browser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// inboxWorld is a console whose inbox holds the conversations of proposal 0016's Inbox: a worker's thread with two
// versions of a screenshot and the owner's reply between them, a worker's finding with a screenshot, a coordinator's
// question, a worker's progress already read, and five notices of the console.
type inboxWorld struct {
	*filesWorld
	combobox, quill, harbor   store.Session
	comboThread, harborThread string
	// send stores a message as the world's own were: from, address, lane, the message it answers, kind, body, age.
	send func(fromKind, from, address, toLane, replyTo, kind, body string, ago time.Duration, files ...[]byte) store.Message
}

// shot draws an invented screenshot: a card with a field in the accent colour and placeholder rows.
func shot(t *testing.T, accent color.RGBA, rows int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	fill := func(r image.Rectangle, c color.Color) {
		draw.Draw(img, r, &image.Uniform{C: c}, image.Point{}, draw.Src)
	}
	fill(img.Bounds(), color.RGBA{0xf3, 0xf5, 0xf9, 0xff})
	fill(image.Rect(40, 32, 600, 368), color.White)
	fill(image.Rect(64, 56, 214, 66), color.RGBA{0x1f, 0x29, 0x37, 0xff})
	fill(image.Rect(64, 96, 576, 128), accent)
	fill(image.Rect(66, 98, 574, 126), color.White)
	for i := range rows {
		y := 146 + i*40
		fill(image.Rect(64, y, 86, y+22), color.RGBA{0xe6, 0xea, 0xf2, 0xff})
		fill(image.Rect(100, y+3, 100+180+i*29%140, y+11), color.RGBA{0xd5, 0xdb, 0xe6, 0xff})
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func newInboxWorld(t *testing.T) *inboxWorld {
	t.Helper()
	w := &inboxWorld{filesWorld: newFilesWorld(t)}
	w.seed()
	ctx := t.Context()
	// The seed's owner request is Approvals' (approvals_in_inbox is off by default): its message leaves the inbox.
	if err := w.st.RawExec(ctx, "DELETE FROM messages WHERE address = 'owner'"); err != nil {
		t.Fatal(err)
	}
	project := func(slug, name, colour string) store.Project {
		t.Helper()
		p, err := w.st.CreateProject(ctx, store.NewProject{Slug: slug, Name: name,
			Repositories: []store.NewRepository{{Slug: slug, RepoURL: "https://github.com/example/" + slug}}}, "owner")
		if err != nil {
			t.Fatal(err)
		}
		if err := w.st.RawExec(ctx, "UPDATE projects SET color = $2 WHERE id = $1", p.ID, colour); err != nil {
			t.Fatal(err)
		}
		return p
	}
	lumen, quill, harbor := project("lumen", "Lumen", "#a855f7"), project("quill", "Quill", "#f59e0b"), project("harbor", "Harbor", "#3b82f6")
	tide := project("tidewater", "Tidewater", "#14b8a6")
	pid := 6100
	session := func(p store.Project, role, handle, issue string) store.Session {
		t.Helper()
		pid++
		n, started := pid, w.st.Now().UnixMilli()
		s, _, err := w.st.DiscoverSession(ctx, store.Discovered{MachineID: w.machine.ID, ProjectID: p.ID, Provider: store.ProviderClaude,
			Role: role, Title: handle, State: store.StateIdle, StateSource: store.StateSourceRegistry, PID: &n, ProcessStartedAt: &started,
			CWD: w.checkout, ProviderSessionID: "psid-" + handle,
			Messaging: json.RawMessage(fmt.Sprintf(`{"socket_path":"/tmp/cc-socks/%d.sock","peer_protocol":1}`, n))})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.st.RawExec(ctx, "UPDATE sessions SET handle = $2, issue_ref = NULLIF($3, '') WHERE lane_id = $1", s.LaneID, handle, issue); err != nil {
			t.Fatal(err)
		}
		s.Handle = handle
		return s
	}
	w.combobox = session(lumen, store.RoleWorker, "combobox-with-async-options", "LUM-021")
	w.quill = session(quill, store.RoleWorker, "why-the-sync-queue-stalls", "QL-7")
	w.harbor = session(harbor, store.RoleCoordinator, "harbor-coordinator-1", "")
	tideCoord := session(tide, store.RoleCoordinator, "tidewater-coordinator-1", "")
	now := w.st.Now()
	dir := filepath.Join(w.dataDir, "attachments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	send := func(fromKind, from, address, toLane, replyTo, kind, body string, ago time.Duration, files ...[]byte) store.Message {
		t.Helper()
		var msg store.Message
		if err := w.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
			seq, err := tx.NextSenderSeq(ctx, fromKind, from)
			if err != nil {
				return err
			}
			msg, _, err = tx.CreateMessage(ctx, store.NewMessage{Address: address, ToLaneID: toLane, FromKind: fromKind, FromID: from,
				SenderSeq: seq, Kind: kind, Body: body, ReplyTo: replyTo})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		at := now.Add(-ago).UnixMilli()
		if err := w.st.RawExec(ctx, "UPDATE messages SET created_at = $2, updated_at = $2 WHERE id = $1", msg.ID, at); err != nil {
			t.Fatal(err)
		}
		for i, raw := range files {
			a, err := w.st.CreateAttachment(ctx, store.NewAttachment{Filename: "combobox-states.png", MediaType: "image/png", SizeBytes: int64(len(raw)),
				SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), UploadedByKind: fromKind, UploadedByID: from})
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 && from == w.quill.LaneID {
				_ = w.st.RawExec(ctx, "UPDATE attachments SET filename = 'retry-timeline.png' WHERE id = $1", a.ID)
			}
			if _, err := w.st.AttachToMessage(ctx, []string{a.ID}, fromKind, from, msg.ID); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, a.ID), raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return msg
	}
	w.send = send
	purple, amber := color.RGBA{0xa8, 0x55, 0xf7, 0xff}, color.RGBA{0xf5, 0x9e, 0x0b, 0xff}
	first := send(store.FromSession, w.combobox.LaneID, protocol.AddressOwner, "", "", store.MsgNotice,
		"Loading state v2 for the station picker\n\nThe picker shows three skeleton rows while the stations load. v1 attached.", 3*time.Hour, shot(t, purple, 3))
	w.comboThread = first.ThreadID
	if _, err := w.st.MarkInboxRead(ctx, []string{first.ID}, false); err != nil {
		t.Fatal(err)
	}
	send(store.FromOwner, "owner", protocol.AddressLane+w.combobox.LaneID, w.combobox.LaneID, first.ID, store.MsgAnswer,
		"Good. Make the skeleton rows match the real rows: icon, name and code. And keep five rows, not three.", 2*time.Hour)
	send(store.FromSession, w.combobox.LaneID, protocol.AddressOwner, "", first.ID, store.MsgNotice,
		"Done: five rows, each with the icon, the name and the code, at the real row height. v2 attached; v1 is kept beside it to compare. Should I also show the skeleton on the map popover?", 38*time.Minute, shot(t, purple, 5))
	send(store.FromSession, w.quill.LaneID, protocol.AddressOwner, "", "", store.MsgNotice,
		"Found why the sync queue stalls\n\nFound it: the retry timer is cleared on reconnect (`clearAll()` in sync/retry.ts), and the queue waits for a timer that never fires.", 18*time.Minute, shot(t, amber, 4))
	w.harborThread = send(store.FromSession, w.harbor.LaneID, protocol.AddressOwner, "", "", protocol.MessageInstruction,
		"PR #412 is ready for your merge\n\nHB-112 passed review by harbor-reviewer-2 and CI. The load test report is attached to the pull request.", 24*time.Minute).ThreadID
	backfill := send(store.FromSession, tideCoord.LaneID, protocol.AddressOwner, "", "", store.MsgNotice,
		"Backfill: 6 of 30 hours done\n\nBackfill of the outage window is at 6 of 30 hours, 1.7 M rows an hour, no errors.", 12*time.Minute)
	if _, _, err := w.st.TransitionMessage(ctx, backfill.ID, store.MsgReplied, store.Transition{Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.MarkInboxRead(ctx, []string{backfill.ID}, false); err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{"Worker lumen-019 ended without a stop request: exited, exit status 0.", "A queued launch on kepler expired after 30 minutes.",
		"Schedule nightly-digest missed 1 run while the console was down.", "Worker tw-27 ended without a stop request: exited, exit status 1.",
		"Project quill reached its hourly message limit; new messages wait."} {
		send(store.FromSystem, store.SystemActor.ID, protocol.AddressOwner, "", "", store.MsgNotice, text, time.Duration(40+i*20)*time.Minute)
	}
	return w
}

// TestTheInboxInABrowser proves the Inbox of proposal 0016 at a desk (1440×900) and a phone (390×844), light and dark
// (messaging.md, "Owner inbox"; console-api.md, "Web UI"): on a desk, the list of conversations beside the one that
// waits, with its rows' chips, thumbnails and marks, the segments and the search, and the notices folded into the
// digest at the end of All; on a phone, the list as the page and a conversation as a page of its own between the top
// bar and the tab bar, whose composer replies in the thread. With ATC_BROWSER_SHOTS set it keeps a screenshot of the
// Inbox and of the conversation for each.
func TestTheInboxInABrowser(t *testing.T) {
	path := chromium(t)
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"/"+scheme, func(t *testing.T) {
				w := newInboxWorld(t)
				cookie := w.signIn()
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "g53-s1"
				defer func() {
					if errs := p.errs(); len(errs) > 0 {
						t.Errorf("errors in the page: %q", errs)
					}
				}()
				settled := `document.fonts.status === 'loaded' && !document.getAnimations().some(a => a.playState === 'running' && a.effect?.getComputedTiming().iterations !== Infinity)`
				capture := func(name string) {
					t.Helper()
					if p.shots == "" {
						return
					}
					p.waitFor(settled + ` && [...document.images].every(i => i.complete || !i.getClientRects().length)`)
					p.shoot(name + "-" + size + "-" + scheme)
				}
				p.navigate(w.base + "/#/inbox")
				p.waitFor(`document.querySelectorAll('.ib-row').length === 4 && !!document.querySelector('.ib-digest')`)
				// The head counts conversations; the rows keep the console's order, the one that changed last first.
				// On a desk the conversation that waits opens, and its message is read.
				lede := "3 wait for you · 3 unread"
				if size == "desk" {
					lede = "3 wait for you · 2 unread"
				}
				p.waitFor(`document.querySelector('.ib-lede').textContent === ` + jsString(lede))
				rows := p.read(`[...document.querySelectorAll('.ib-row .ib-row-who')].map(n => n.textContent).join(',')`)
				if rows != "tidewater-coordinator-1,why-the-sync-queue-stalls,harbor-coordinator-1,combobox-with-async-options" {
					t.Errorf("rows = %s", rows)
				}
				combo := `document.querySelector('.ib-row[data-thread="` + w.comboThread + `"]')`
				p.waitFor(combo + `.querySelector('.ib-row-subject').textContent === 'Loading state v2 for the station picker' && ` + combo + `.querySelector('.proj-chip')?.textContent === 'lumen' && ` +
					combo + `.querySelector('.ib-item-id, .task-chip')?.textContent.includes('LUM-021') && !!` + combo + `.querySelector('.ib-waits') && ` + combo + `.querySelector('.ib-files').textContent === '2'`)
				// The notices fold into one digest, last in All, collapsed.
				p.waitFor(`(() => { const l = document.querySelector('.ib-list'); const d = l.querySelector('.ib-digest'); return d === l.lastElementChild && !d.classList.contains('open') && d.querySelector('.ib-count').textContent === '5' && !d.querySelector('li'); })()`)
				if p.read(`String(document.documentElement.scrollWidth <= innerWidth)`) != "true" {
					t.Errorf("the Inbox scrolls sideways")
				}
				if size == "desk" {
					// The list (400 px) beside the open conversation: the first that waits, which the address leaves out until one is chosen.
					p.waitFor(`(() => { const l = document.querySelector('.ib-split-list').getBoundingClientRect(), pane = document.querySelector('.ib-split-pane').getBoundingClientRect();
						return Math.abs(l.width - 400) < 2 && pane.left >= l.right - 1 && pane.width > 600; })()`)
					p.waitFor(`document.querySelector('.ib-thread .ib-thread-title')?.textContent === 'Found why the sync queue stalls' && location.hash === '#/inbox' && !!document.querySelector('.ib-row.active .ib-row-thumbs img')`)
					// The split fills the window: its composer ends inside it.
					p.waitFor(`(() => { const c = document.querySelector('.ib-composer').getBoundingClientRect(); return c.bottom <= innerHeight && c.bottom > innerHeight - 120; })()`)
					// Open the combobox conversation: its messages oldest first, the owner's at the right, the reply target the newest.
					p.read(`__browserClick(` + combo + `), ''`)
					p.waitFor(`location.hash === '#/inbox?thread=` + w.comboThread + `' && document.querySelectorAll('.ib-thread .ib-msg').length === 3 && document.querySelectorAll('.ib-thread .ib-msg.mine').length === 1 && document.querySelector('.ib-context .sub')?.textContent.startsWith('Messages, decisions and files')`)
					p.waitFor(`(() => { const mine = document.querySelector('.ib-msg.mine').getBoundingClientRect(), theirs = document.querySelector('.ib-msg:not(.mine)').getBoundingClientRect(); return mine.right > theirs.right + 40; })()`)
					p.waitFor(`document.querySelector('.ib-thread-meta .sub').textContent === 'worker · Claude Code · on alpha' && document.querySelector('.ib-input').placeholder === 'Reply to combobox-with-async-options…'`)
					// The log is scrolled to the newest message.
					p.waitFor(`(() => { const l = document.querySelector('.ib-log'); return l.scrollHeight - l.scrollTop - l.clientHeight < 4; })()`)
					// The row now shows the owner's reply is not its latest, and its snippet is the session's last message.
					p.waitFor(combo + `.querySelector('.ib-row-snippet').textContent.startsWith('Done: five rows')`)
					capture("inbox")
					// Waiting on you and Unread leave the digest out; the open conversation stays in both, read and answered or
					// not, until another opens. The search finds by text, and the pane is always the highlighted row's.
					p.read(`__browserClick(document.querySelector('.ib-seg-btn[data-show="waiting"]')), ''`)
					p.waitFor(`document.querySelectorAll('.ib-row').length === 3 && !document.querySelector('.ib-digest') && /show=waiting/.test(location.hash)`)
					p.read(`__browserClick(document.querySelector('.ib-seg-btn[data-show="unread"]')), ''`)
					p.waitFor(`!document.querySelector('.ib-digest') && [...document.querySelectorAll('.ib-row')].every(r => r.classList.contains('unread') || r.classList.contains('active')) && document.querySelector('.ib-row.active')?.getAttribute('data-thread') === '` + w.comboThread + `'`)
					p.read(`__browserClick(document.querySelector('.ib-seg-btn[data-show="all"]')), ''`)
					p.read(`(() => { const s = document.querySelector('.ib-search input'); s.value = 'clearAll'; s.dispatchEvent(new Event('input', {bubbles: true})); return ''; })()`)
					p.waitFor(`document.querySelectorAll('.ib-row').length === 1 && document.querySelector('.ib-row .ib-row-who').textContent === 'why-the-sync-queue-stalls' && !document.querySelector('.ib-digest') && document.querySelector('.ib-row').classList.contains('active') && document.querySelector('.ib-thread .ib-thread-title')?.textContent === 'Found why the sync queue stalls' && document.querySelector('.ib-input').placeholder === 'Reply to why-the-sync-queue-stalls…'`)
					p.read(`(() => { const s = document.querySelector('.ib-search input'); s.value = ''; s.dispatchEvent(new Event('input', {bubbles: true})); return ''; })()`)
					// The digest opens in place to the notices' one-line texts, and reads them.
					p.read(`__browserClick(document.querySelector('.ib-digest-head')), ''`)
					p.waitFor(`document.querySelectorAll('.ib-digest li.ib-notice').length === 5`)
					// Opened, the harbor conversation is read too: nothing is unread, and the Inbox's badge goes.
					p.read(`__browserClick(document.querySelector('.ib-row[data-thread="` + w.harborThread + `"]')), ''`)
					p.waitFor(`document.querySelector('.ib-lede').textContent === '3 wait for you · 0 unread' && document.querySelector('.nav a[href="#/inbox"] .nav-badge').classList.contains('hidden')`)
					if n, err := w.st.CountInboxUnread(t.Context()); err != nil || n != 0 {
						t.Fatalf("unread after opening the conversations and the digest = %d, %v", n, err)
					}
					return
				}
				// A phone: the list is the page, with Broadcasts in the More sheet and "For you" for the segment.
				p.waitFor(`getComputedStyle(document.querySelector('.ib-split-pane')).display === 'none' && getComputedStyle(document.querySelector('.ib-head-tools a.btn')).display === 'none' && document.querySelector('.ib-seg-btn[data-show="waiting"] .ib-seg-short').offsetWidth > 0`)
				capture("inbox")
				p.read(`__browserClick(` + combo + `), ''`)
				p.waitFor(`location.hash === '#/inbox/` + w.comboThread + `' && document.querySelectorAll('.ib-page .ib-msg').length === 3 && document.body.classList.contains('has-up')`)
				// The conversation fills the screen between the top bar and the tab bar; its composer sits above the tab bar.
				p.waitFor(`(() => { const c = document.querySelector('.ib-composer').getBoundingClientRect(), tab = document.querySelector('.tabbar').getBoundingClientRect();
					return c.bottom <= tab.top + 1 && c.bottom > tab.top - 8 && document.documentElement.scrollWidth <= innerWidth; })()`)
				p.waitFor(`(() => { const l = document.querySelector('.ib-log'); return l.scrollHeight - l.scrollTop - l.clientHeight < 4; })()`)
				capture("conversation")
				// Send replies in the thread, to the newest message of the session.
				p.read(`(() => { const a = document.querySelector('.ib-input'); a.value = 'Yes, show it on the map popover too.'; a.dispatchEvent(new Event('input', {bubbles: true})); return ''; })()`)
				p.read(`__browserClick(document.querySelector('.ib-send')), ''`)
				p.waitFor(`[...document.querySelectorAll('.ib-page .ib-msg.mine')].some(m => m.textContent.includes('Yes, show it on the map popover too.')) && document.querySelector('.ib-input').value === ''`)
				thread, err := w.st.ListThread(t.Context(), w.comboThread)
				if err != nil {
					t.Fatal(err)
				}
				last := thread[len(thread)-1]
				if last.FromKind != store.FromOwner || last.ReplyTo == nil || *last.ReplyTo != thread[len(thread)-2].ID || last.ToLaneID == nil || *last.ToLaneID != w.combobox.LaneID {
					t.Fatalf("the reply = %+v; want the owner's reply to the newest message, to the worker", last)
				}
			})
		}
	}
}

// TestAnswerTogetherInTheInboxInABrowser sends one answer to two of a session's conversations from the Inbox's
// selection, at a desk (messaging.md, "Owner inbox"; console-api.md, "Web UI"): "Select to answer together", a press
// on each row, the bar naming the session, Answer together, the dialog quoting both, and Send store one message of the
// owner to the session that answers the newer and names both, after which neither waits and the selection is gone.
func TestAnswerTogetherInTheInboxInABrowser(t *testing.T) {
	path := chromium(t)
	w := newInboxWorld(t)
	second := w.send(store.FromSession, w.combobox.LaneID, protocol.AddressOwner, "", "", store.MsgNotice,
		"Which icon set for the station picker?\n\nThe map uses the outline set; the picker could match it or keep the filled one.", 5*time.Minute)
	cookie := w.signIn()
	p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	defer func() {
		if errs := p.errs(); len(errs) > 0 {
			t.Errorf("errors in the page: %q", errs)
		}
	}()
	p.navigate(w.base + "/#/inbox")
	rowOf := func(thread string) string { return `document.querySelector('.ib-row[data-thread="` + thread + `"]')` }
	p.waitFor(`document.querySelectorAll('.ib-row').length === 5 && !!` + rowOf(second.ThreadID) + ` && !!document.querySelector('.ib-thread')`)
	p.read(`(() => { const m = document.querySelector('.ib-filterbar .ib-menu'); m.open = true; __browserClick([...m.querySelectorAll('.ib-menu-item')].find(b => b.textContent === 'Select to answer together')); return ''; })()`)
	p.waitFor(`!document.querySelector('.select-bar').classList.contains('hidden') && !!` + rowOf(w.comboThread) + `.querySelector('input.ib-pick')`)
	p.read(`__browserClick(` + rowOf(w.comboThread) + `), ''`)
	p.waitFor(rowOf(w.comboThread) + `.classList.contains('picked')`)
	p.read(`__browserClick(` + rowOf(second.ThreadID) + `), ''`)
	p.waitFor(`document.querySelector('.select-bar .select-count').textContent === '2 selected from combobox-with-async-options' && !document.querySelector('.select-bar .btn.primary').disabled`)
	p.read(`__browserClick(document.querySelector('.select-bar .btn.primary')), ''`)
	dialog := `[...document.querySelectorAll('dialog[open]')].find(d => d.textContent.includes('Answer 2 messages'))`
	p.waitFor(`(() => { const d = ` + dialog + `; return !!d && d.querySelectorAll('blockquote.quote').length === 2 && !!d.querySelector('textarea'); })()`)
	p.read(`(() => { const a = (` + dialog + `).querySelector('textarea'); a.value = 'Five rows, and the outline icons to match the map.'; a.dispatchEvent(new Event('input', {bubbles: true})); return ''; })()`)
	p.read(`__browserClick([...(` + dialog + `).querySelectorAll('button')].find(b => b.textContent === 'Send'), true, true), ''`)
	// The dialog closes, the selection ends, and neither conversation waits.
	p.waitFor(`!(` + dialog + `) && document.querySelector('.select-bar').classList.contains('hidden') && !document.querySelector('.ib-pick') && !` +
		rowOf(w.comboThread) + `.classList.contains('waiting') && !` + rowOf(second.ThreadID) + `.classList.contains('waiting')`)
	msgs, err := w.st.ListThread(t.Context(), second.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	answer := msgs[len(msgs)-1]
	if answer.FromKind != store.FromOwner || answer.ReplyTo == nil || *answer.ReplyTo != second.ID || answer.ToLaneID == nil || *answer.ToLaneID != w.combobox.LaneID ||
		!strings.HasPrefix(answer.Body, "Answers ") || !strings.Contains(answer.Body, second.ID) || !strings.HasSuffix(answer.Body, "Five rows, and the outline icons to match the map.") {
		t.Fatalf("the answer = %+v; want the owner's one answer to the newer message, naming both, to the worker", answer)
	}
	// The answer's first line names each message it answers: the combobox conversation's that waited, and the second.
	named := strings.Split(strings.TrimPrefix(strings.SplitN(answer.Body, "\n", 2)[0], "Answers "), ", ")
	if len(named) != 2 || !slices.Contains(named, second.ID) {
		t.Fatalf("the answer names %q; want two messages, the second among them", named)
	}
	for _, thread := range []string{w.comboThread, second.ThreadID} {
		all, err := w.st.ListThread(t.Context(), thread)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range all {
			if slices.Contains(named, m.ID) && m.State != store.MsgReplied {
				t.Errorf("thread %s: message %s is %s after the answer; want replied", thread, m.ID, m.State)
			}
		}
	}
}
