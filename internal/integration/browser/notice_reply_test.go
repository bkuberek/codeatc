//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// noticeWorld is a console whose inbox holds two notices of the console: one about a worker a coordinator launched,
// which a reply reaches through that coordinator, and one about a project, which takes no reply.
type noticeWorld struct {
	*world
	coordinator, worker store.Session
	ended, limit        store.Message
}

func newNoticeWorld(t *testing.T) *noticeWorld {
	t.Helper()
	w := &noticeWorld{world: newWorld(t)}
	ctx := t.Context()
	machines, err := w.st.ListMachines(ctx, false)
	if err != nil || len(machines) != 1 {
		t.Fatalf("machines = %+v, %v", machines, err)
	}
	p, err := w.st.CreateProject(ctx, store.NewProject{Slug: "demo", Name: "Demo",
		Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	session := func(pid int, role, title, socket string) store.Session {
		t.Helper()
		started := w.st.Now().UnixMilli()
		s, _, err := w.st.DiscoverSession(ctx, store.Discovered{MachineID: machines[0].ID, ProjectID: p.ID, Provider: store.ProviderClaude,
			Role: role, Title: title, State: store.StateIdle, StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &started,
			CWD: "/home/user/development/repo", ProviderSessionID: "psid-" + title,
			Messaging: json.RawMessage(`{"socket_path":"` + socket + `","peer_protocol":1}`)})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	w.coordinator = session(5101, store.RoleCoordinator, "coordinator", "/tmp/cc-socks/5101.sock")
	w.worker = session(5102, store.RoleWorker, "issue-12", "/tmp/cc-socks/5102.sock")
	if err := w.st.RawExec(ctx, "UPDATE sessions SET coordinator_lane_id = $2 WHERE lane_id = $1", w.worker.LaneID, w.coordinator.LaneID); err != nil {
		t.Fatal(err)
	}
	notice := func(about, body string) store.Message {
		t.Helper()
		var msg store.Message
		if err := w.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
			seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
			if err != nil {
				return err
			}
			msg, _, err = tx.CreateMessage(ctx, store.NewMessage{Address: protocol.AddressOwner, FromKind: store.FromSystem,
				FromID: store.SystemActor.ID, SenderSeq: seq, Kind: store.MsgNotice, Body: body, AboutLaneID: about})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return msg
	}
	w.limit = notice("", "Project demo has had 301 messages in the last hour, and the limit is 300. New messages wait, queued, until the hour has room.")
	w.ended = notice(w.worker.LaneID, "Worker "+w.worker.Handle+" (lane:"+w.worker.LaneID+") on alpha ended without a stop request: exited, exit status 1. "+
		"Its worktree /home/user/development/.worktrees/demo/repo/"+w.worker.LaneID+" was kept (uncommitted changes are waiting in it). Branch: lab/issue-12.")
	return w
}

// TestANoticeOfTheConsoleTakesAReplyInTheInbox proves, at a desk's and a phone's size in both schemes, that a notice of
// the console about a worker has an enabled Reply that names the worker's coordinator, whose dialog quotes the notice
// and whose send reaches the coordinator with the notice quoted, and that a notice about no session shows Reply off
// with its reason in view (messaging.md, "Replies to notices of the console"). With ATC_BROWSER_SHOTS set it keeps a
// screenshot of the inbox and of the dialog for each.
func TestANoticeOfTheConsoleTakesAReplyInTheInbox(t *testing.T) {
	path := chromium(t)
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		for _, scheme := range []string{"light", "dark"} {
			for _, fallback := range []bool{false, true} {
				mode := "lineage"
				if fallback {
					mode = "fallback"
				}
				t.Run(size.name+"-"+scheme+"-"+mode, func(t *testing.T) {
					w := newNoticeWorld(t)
					label := "coordinator @alpha"
					note := ""
					if fallback {
						old := w.coordinator
						if _, _, err := w.st.EndSession(t.Context(), old.LaneID, store.EndParams{Reason: protocol.EndExited, Actor: store.SystemActor}); err != nil {
							t.Fatal(err)
						}
						pid, started := 5103, w.st.Now().UnixMilli()
						current, _, err := w.st.DiscoverSession(t.Context(), store.Discovered{MachineID: old.MachineID, ProjectID: *old.ProjectID, Provider: store.ProviderClaude, Role: store.RoleCoordinator, Title: "replacement", State: store.StateIdle, StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &started, CWD: "/home/user/development/repo", ProviderSessionID: "psid-replacement", Messaging: json.RawMessage(`{"socket_path":"/tmp/cc-socks/5103.sock","peer_protocol":1}`)})
						if err != nil {
							t.Fatal(err)
						}
						if err := w.st.SetCoordinatorLane(t.Context(), *old.ProjectID, current.LaneID); err != nil {
							t.Fatal(err)
						}
						w.coordinator = current
						label = "replacement @alpha"
						note = "Its launching coordinator " + old.Handle + " has ended; this goes to the project's coordinator " + current.Handle + ". "
					}
					cookie := w.signIn()
					opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
					alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
					defer cancelAlloc()
					browser, cancelBrowser := chromedp.NewContext(alloc)
					defer cancelBrowser()
					ctx, cancel := context.WithTimeout(browser, 60*time.Second)
					defer cancel()
					httpOnly := true
					if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
						if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
							Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}}}); err != nil {
							return err
						}
						_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
							Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
						return err
					}), chromedp.Navigate(w.base+"/#/inbox")); err != nil {
						t.Fatal(err)
					}
					wait := bindPoll(ctx, t)
					eval := func(js string) {
						t.Helper()
						if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
							t.Fatalf("%s: %v", js, err)
						}
					}
					shot := func(name string) {
						t.Helper()
						if shots == "" {
							return
						}
						wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
						png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(shots, "notice-reply-"+name+"-"+size.name+"-"+scheme+"-"+mode+".png"), png, 0o644); err != nil {
							t.Fatal(err)
						}
					}
					// The notices fold into the digest at the end of the Inbox's list, which opens in place.
					wait(`!!document.querySelector('.ib-digest-head')`)
					if err := chromedp.Do(ctx, clickButton(`.ib-digest-head`)); err != nil {
						t.Fatal(err)
					}
					card := func(id string) string {
						return `document.querySelector('li.ib-notice[data-message="` + id + `"]')`
					}
					ended, limit := card(w.ended.ID), card(w.limit.ID)
					wait(ended + `?.querySelector('button[aria-label="Reply"]:not([disabled])') && ` + limit + `?.querySelector('button[aria-label="Reply"][disabled]')`)
					title := "Reply to " + label
					if note != "" {
						title += ". " + strings.TrimSpace(note)
					}
					wait(ended + `.querySelector('button[aria-label="Reply"]').title === ` + jsQuoted(title))
					// The reason of a notice that takes no reply is text in view, not only a title a phone cannot show.
					wait(`(()=>{const c=` + limit + `, why=c.querySelector('.no-reply'); if(!why) return false; c.scrollIntoView({block:'center',behavior:'instant'});
					const r=why.getBoundingClientRect(); return why.textContent==='No session is linked to this notice, so a reply has nowhere to go.' &&
					r.height>0 && r.left>=0 && r.right<=innerWidth && getComputedStyle(why).visibility==='visible' &&
					c.querySelector('button[aria-label="Reply"]').getAttribute('aria-describedby')===why.id && document.documentElement.scrollWidth<=innerWidth})()`)
					// Render the same notice in a thread beside the inbox: each disabled Reply has its own description ID.
					eval(`window.extraNotice=document.createElement('div'); document.body.appendChild(window.extraNotice); window.stopExtraNotice=LabMessages.threadView(window.extraNotice,{id:'` + w.limit.ThreadID + `'})`)
					wait(`(()=>{const reasons=[...document.querySelectorAll('.no-reply')];return reasons.length===2 && new Set(reasons.map(n=>n.id)).size===2 && reasons.every(n=>n.parentElement.querySelector('button[aria-label="Reply"]').getAttribute('aria-describedby')===n.id)})()`)
					eval(`window.stopExtraNotice(); window.extraNotice.remove()`)
					eval(ended + `.scrollIntoView({block:'center',behavior:'instant'})`)
					shot("inbox")

					if err := chromedp.Do(ctx, clickButton(`li.ib-notice[data-message="`+w.ended.ID+`"] button[aria-label="Reply"]`)); err != nil {
						t.Fatal(err)
					}
					wait(`(()=>{const d=document.querySelector('dialog.modal[open]'); return !!d && d.querySelector('h2').textContent===` + jsQuoted("Reply to "+label) + ` &&
					d.querySelector('blockquote.quote').textContent.startsWith('Worker ` + w.worker.Handle + ` (lane:` + w.worker.LaneID + `) on alpha ended without a stop request') &&
					d.querySelector('p.note').textContent===` + jsQuoted(note+"This goes to "+label+" as a message from you, with the notice quoted above your text.") + ` &&
					d.getBoundingClientRect().right<=innerWidth && d.querySelector('blockquote.quote').scrollWidth<=d.querySelector('blockquote.quote').clientWidth})()`)
					shot("dialog")
					eval(`(()=>{const d=document.querySelector('dialog.modal[open]'), area=d.querySelector('textarea'); area.value='Pick up its worktree and finish the branch.';
					area.dispatchEvent(new Event('input',{bubbles:true}));})()`)
					if err := chromedp.Do(ctx, clickButton(`dialog.modal[open] button[type="submit"]`)); err != nil {
						t.Fatal(err)
					}
					wait(`!document.querySelector('dialog.modal[open]') && [...document.querySelectorAll('.toast')].some(n=>n.textContent===` + jsQuoted("Reply sent to "+label+".") + `)`)
					// The replied notice shows the owner's text, not the quote of itself, and still takes a reply.
					wait(ended + `?.querySelector('.help')?.textContent==='Reply: Pick up its worktree and finish the branch.' && !!` + ended + `.querySelector('button[aria-label="Reply"]:not([disabled])')`)

					thread, err := w.st.ListThread(t.Context(), w.ended.ThreadID)
					if err != nil || len(thread) != 2 {
						t.Fatalf("the notice's thread = %+v, %v; want the notice and the reply", thread, err)
					}
					reply := thread[1]
					want := "Re: the console's notice " + w.ended.ID + " to the owner\n> " + w.ended.Body + "\n\nPick up its worktree and finish the branch."
					if reply.ToLaneID == nil || *reply.ToLaneID != w.coordinator.LaneID || reply.FromKind != store.FromOwner || reply.Body != want {
						t.Fatalf("the reply = to %v from %s %q\nwant to %s with %q", reply.ToLaneID, reply.FromKind, reply.Body, w.coordinator.LaneID, want)
					}
					if inbox, err := w.st.ListInbox(t.Context(), 100); err != nil || slices.ContainsFunc(inbox, func(m store.Message) bool { return m.ID == reply.ID }) {
						t.Fatalf("the reply is in the owner's inbox: %v", err)
					}
					if strings.Contains(reply.Body, "Project demo") {
						t.Error("the reply quotes the other notice")
					}
				})
			}
		}
	}
}

func jsQuoted(text string) string {
	raw, _ := json.Marshal(text)
	return string(raw)
}
