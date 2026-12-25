//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/coder/websocket"

	labdwork "github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// folderWorld is a console with a machine alpha whose stand-in labd answers folder relays from real directories, a
// machine gamma that is offline, and a project with three folders: a Git notes folder on alpha, a writable journal attached
// to every launch, and a data folder on gamma.
type folderWorld struct {
	*workWorld
	home  string
	gamma store.Machine
}

func newFolderWorld(t *testing.T) *folderWorld {
	t.Helper()
	w := &folderWorld{workWorld: newWorkWorld(t), home: t.TempDir()}
	ctx, st := t.Context(), w.st
	register := func(name, letter, features string) (store.Machine, string) {
		grant, err := st.CreateJoinGrant(ctx, store.JoinGrant{ID: st.NewID(), SecretDigest: "s-" + name, MachineName: name, CreatedBy: "owner",
			ExpiresAt: st.Now().Add(time.Hour).UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		credential := strings.Repeat(letter, 42) + "E"
		m, err := st.RegisterMachine(ctx, store.Registration{GrantID: grant.ID, SecretDigest: "s-" + name, MachineID: st.NewID(), Name: name,
			OS: "linux", Arch: "amd64", LabdVersion: "0.3.0", CredentialDigest: protocol.Digest(credential)})
		if err != nil {
			t.Fatal(err)
		}
		manifest := json.RawMessage(`{"hostname":"` + name + `","os":"linux","arch":"amd64","tmux":{"present":true},"providers":[],"features":[` + features + `]}`)
		if m, err = st.OpenMachineSession(ctx, m.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.3.0", Manifest: manifest}); err != nil {
			t.Fatal(err)
		}
		return m, credential
	}
	alpha, credential := register("alpha", "B", `"work","folders"`)
	report, _ := json.Marshal(protocol.ResourceReport{IntervalMs: 10000, Machine: protocol.MachineReport{Cores: 16,
		MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 40 << 30, MemoryPressure: protocol.PressureNormal},
		Volumes:     []protocol.Volume{{Path: w.home, Roles: []string{"home"}, FreeBytes: 1 << 40, TotalBytes: 2 << 40}}},
		Capacity: protocol.Capacity{Available: true, Reasons: []string{}}})
	if _, err := st.RecordHeartbeat(ctx, alpha.ID, store.Heartbeat{Epoch: alpha.Epoch, Report: report}); err != nil {
		t.Fatal(err)
	}
	w.machine = alpha
	w.gamma, _ = register("gamma", "C", `"work"`)

	// The folders on alpha are real: a Git checkout with a remote that carries a token, and a plain journal.
	notes, journal := filepath.Join(w.home, "notes"), filepath.Join(w.home, "journal")
	for path, text := range map[string]string{
		filepath.Join(notes, ".git", "HEAD"):   "ref: refs/heads/main\n",
		filepath.Join(notes, ".git", "config"): "[remote \"origin\"]\n\turl = https://ghp_secret@github.com/owner/notes.git\n",
		filepath.Join(notes, "index.md"):       "# Notes\n",
		filepath.Join(journal, "2026.md"):      "# 2026\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := st.CreateProject(ctx, store.NewProject{Slug: "lab-console", Name: "Lab Console", AllowedMachineIDs: []string{alpha.ID}, Color: "#2563eb",
		Repositories: []store.NewRepository{{Slug: "lab-console", RepoURL: "git@github.com:example/lab-console.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	w.project = p
	for _, f := range []store.NewFolder{
		{Slug: "notes", Name: "Personal notes", Purpose: "notes", Description: "The owner's notes and knowledge, kept apart from the workspace.\nRead them before asking.",
			Paths: map[string]string{alpha.ID: notes}},
		{Slug: "journal", Name: "Journal", Purpose: "context", Access: "write", Attach: "always", GitPush: true, Paths: map[string]string{alpha.ID: journal}},
		{Slug: "data", Name: "Data", Purpose: "data", Description: "Exports of the analytics jobs.", Paths: map[string]string{w.gamma.ID: "/srv/data"}},
	} {
		if _, err := st.CreateFolder(ctx, p.ID, f, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	client, err := link.New(link.ServerLink{URL: w.base})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	w.client = client.WithIdentity(alpha.ID, credential)
	return w
}

// folderLabd answers every folder relay of alpha's desired state as labd does, from the real directories.
func (w *folderWorld) folderLabd(ctx context.Context) {
	served := map[string]bool{}
	go func() {
		for ctx.Err() == nil {
			d, err := w.client.Desired(ctx, w.machine.Epoch, 0)
			if err == nil {
				for _, item := range d.Relays {
					if item.Kind != protocol.RelayFolder || served[item.RelayID] {
						continue
					}
					served[item.RelayID] = true
					conn, err := w.client.DialRelay(ctx, w.machine.Epoch, item.RelayID)
					if err != nil {
						continue
					}
					for _, frame := range []protocol.Frame{labdwork.CheckFolder(item.Folder.Path, w.home, runtime.GOOS), protocol.NewExit(protocol.ExitDetached, "one read")} {
						data, _ := protocol.EncodeFrame(frame)
						_ = conn.Write(ctx, websocket.MessageText, data)
					}
					_ = conn.Close(websocket.StatusNormalClosure, "")
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(150 * time.Millisecond):
			}
		}
	}()
}

// The Folders panel at a desk's and a phone's size: the cards with their paths and machine states, Check with a Git
// checkout whose token never reaches the page, adding, editing and removing a folder through the dialog, and the
// launch form's folder fields.
func TestTheFoldersPanelInABrowser(t *testing.T) {
	path := chromium(t)
	w := newFolderWorld(t)
	labdCtx, stopLabd := context.WithCancel(context.Background())
	defer stopLabd()
	w.folderLabd(labdCtx)
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cookie := w.signIn()
	for _, size := range []struct {
		name          string
		width, height int64
		mobile        bool
	}{{"desk", 1440, 1000, false}, {"phone", 390, 844, true}} {
		t.Run(size.name, func(t *testing.T) {
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox,
				chromedp.WindowSize(int(size.width), int(size.height)))
			alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer cancelAlloc()
			ctx, cancel := chromedp.NewContext(alloc)
			defer cancel()
			var mu sync.Mutex
			var errs []string
			if err := chromedp.Listen(ctx, func(ev any) {
				if e, ok := ev.(*cdpruntime.EventExceptionThrown); ok {
					mu.Lock()
					d := e.ExceptionDetails
					text := d.Text
					if d.Exception != nil {
						text += " " + d.Exception.Description
					}
					errs = append(errs, fmt.Sprintf("%s:%d %s", d.URL, d.LineNumber, text))
					mu.Unlock()
				}
			}); err != nil {
				t.Fatal(err)
			}
			httpOnly := true
			emulate := chromedp.EmulateViewport(size.width, size.height)
			if size.mobile {
				emulate = chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
			}
			if err := chromedp.Do(ctx, emulate, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
				_, err := cdp.Call(ctx, t, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
					Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			})); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := func(sel string) {
				t.Helper()
				wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				if err := chromedp.Do(wctx, chromedp.WaitVisible(chromedp.CSS(sel))); err != nil {
					text, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector('main') || document.body).innerText.slice(0, 3000)`))
					mu.Lock()
					t.Fatalf("waiting for %s: %v\npage: %s\nerrors: %q", sel, err, text, errs)
				}
			}
			gone := func(sel string) {
				t.Helper()
				wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				if err := chromedp.Do(wctx, chromedp.WaitNotPresent(chromedp.CSS(sel))); err != nil {
					t.Fatalf("waiting for %s to go: %v", sel, err)
				}
			}
			settle := func() {
				t.Helper()
				for range 60 {
					n, err := chromedp.Run(ctx, chromedp.Evaluate[int](`document.getAnimations().filter(function (a) { return a.playState === 'running'; }).length`))
					if err != nil {
						t.Fatal(err)
					}
					if n == 0 {
						return
					}
					_ = chromedp.Do(ctx, chromedp.Sleep(50*time.Millisecond))
				}
				t.Fatal("animations kept running")
			}
			shot := func(name string, full bool) {
				t.Helper()
				if shots == "" {
					return
				}
				settle()
				capture := chromedp.CaptureScreenshot()
				if full {
					capture = chromedp.FullScreenshot(90)
				}
				png, err := chromedp.Run(ctx, capture)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "folders-"+size.name+"-"+name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			scrollTo := func(sel string) {
				// Below the sticky top bar, so the panel's head shows.
				eval(`(function(){ var n = document.querySelector(` + jsString(sel) + `); n.scrollIntoView({block: 'start'}); var bar = document.querySelector('header'); window.scrollBy(0, -((bar ? bar.getBoundingClientRect().bottom : 0) + 12)); })()`)
				_ = chromedp.Do(ctx, chromedp.Sleep(200*time.Millisecond))
			}

			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=folders")); err != nil {
				t.Fatal(err)
			}
			wait(`.folder-card[data-folder="notes"]`)
			type panel struct {
				Cards    []string `json:"cards"`
				Paths    []string `json:"paths"`
				Badges   []string `json:"badges"`
				Sideways bool     `json:"sideways"`
				Narrow   bool     `json:"narrow"`
			}
			read := func() panel {
				t.Helper()
				got, err := chromedp.Run(ctx, chromedp.Evaluate[panel](`(function(){
					function texts(sel) { return [].map.call(document.querySelectorAll(sel), function (n) { return n.textContent.trim().replace(/\s+/g, ' '); }); }
					var se = document.scrollingElement;
					var cards = document.querySelectorAll('.folder-card');
					var narrow = [].every.call(cards, function (c) { return c.getBoundingClientRect().right <= window.innerWidth + 1; });
					return { cards: texts('.folder-card .folder-title'), paths: texts('.folder-paths li'), badges: texts('.folder-card .folder-badges .badge'),
						sideways: se.scrollWidth > se.clientWidth + 1, narrow: narrow };
				})()`))
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			got := read()
			if !slices.Equal(got.Cards, []string{"Data data", "Journal journal", "Personal notes notes"}) || got.Sideways || !got.Narrow {
				t.Fatalf("panel = %+v", got)
			}
			// Each path ends in Browse, which opens it in the Files tab (files.md, "Links").
			if !slices.Contains(got.Paths, "gamma offline/srv/data") || !slices.Contains(got.Paths, "alpha online"+filepath.Join(w.home, "notes")) {
				t.Errorf("paths = %q", got.Paths)
			}
			if !slices.Contains(got.Badges, "attached to every launch") || !slices.Contains(got.Badges, "write") {
				t.Errorf("badges = %q", got.Badges)
			}
			scrollTo(".folders-panel")
			shot("panel", false)

			// Check: the notes folder is a Git checkout on main, and its remote's token stays on the machine.
			eval(`[].filter.call(document.querySelectorAll('.folder-card[data-folder="notes"] button'), function (b) { return (b.getAttribute('aria-label') || b.textContent) === 'Check'; })[0].click()`)
			wait(`.folder-card[data-folder="notes"] .folder-check`)
			check, err := chromedp.Run(ctx, chromedp.Evaluate[string](`document.querySelector('.folder-card[data-folder="notes"] .folder-checks').textContent`))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(check, "a Git checkout on main, remote https://github.com/owner/notes.git") || strings.Contains(check, "ghp_secret") {
				t.Errorf("check = %q", check)
			}
			scrollTo(`.folder-card[data-folder="notes"]`)
			shot("check", false)

			// Resource dialogs preserve an unsaved General field.
			eval(`var draft = document.querySelector('.project-settings-form [name="name"]'); window.originalProjectName = draft.value; draft.value = 'Example draft'; draft.dispatchEvent(new Event('input', {bubbles:true}));`)
			// Add a folder through the dialog.
			slug := "kb-" + size.name
			kb := filepath.Join(w.home, slug)
			if err := os.MkdirAll(kb, 0o755); err != nil {
				t.Fatal(err)
			}
			eval(`[].filter.call(document.querySelectorAll('.panel-head button'), function (b) { return (b.getAttribute('aria-label') || b.textContent) === 'Add folder'; })[0].click()`)
			wait("dialog.modal form")
			eval(`(function(){
				var d = document.querySelector('dialog.modal');
				function set(name, value) { var n = d.querySelector('[name="' + name + '"]'); n.value = value; n.dispatchEvent(new Event('input', {bubbles: true})); }
				set('slug', ` + jsString(slug) + `); set('name', 'Knowledge'); set('purpose', 'knowledge');
				set('description', 'Shared knowledge for the coordinators.');
				set('path:` + w.machine.ID + `', ` + jsString(kb) + `);
			})()`)
			shot("dialog", false)
			eval(`document.querySelector('dialog.modal button[type="submit"]').click()`)
			wait(`.folder-card[data-folder="` + slug + `"]`)

			// Edit it: write access.
			eval(`[].filter.call(document.querySelectorAll('.folder-card[data-folder="` + slug + `"] button'), function (b) { return (b.getAttribute('aria-label') || b.textContent) === 'Edit'; })[0].click()`)
			wait("dialog.modal form")
			eval(`(function(){ var s = document.querySelector('dialog.modal [name="access"]'); s.value = 'write'; s.dispatchEvent(new Event('change', {bubbles: true})); })()`)
			eval(`document.querySelector('dialog.modal button[type="submit"]').click()`)
			gone("dialog.modal")
			wctx, cancelWait := context.WithTimeout(ctx, 10*time.Second)
			if err := chromedp.Do(wctx, chromedp.Poll[chromedp.Void](`(function(){ var c = document.querySelector('.folder-card[data-folder="`+slug+`"]'); return !!c && c.textContent.indexOf('writable') >= 0; })()`)); err != nil {
				cancelWait()
				t.Fatalf("the edit did not show: %v", err)
			}
			cancelWait()
			f, err := w.st.FindFolder(t.Context(), w.project.ID, slug)
			if err != nil || f.Access != "write" {
				t.Fatalf("stored folder = %+v, %v", f, err)
			}

			// Remove it.
			eval(`[].filter.call(document.querySelectorAll('.folder-card[data-folder="` + slug + `"] button'), function (b) { return (b.getAttribute('aria-label') || b.textContent) === 'Remove'; })[0].click()`)
			wait("dialog.modal form")
			eval(`document.querySelector('dialog.modal button[type="submit"]').click()`)
			gone(`.folder-card[data-folder="` + slug + `"]`)

			if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](`document.querySelector('.project-settings-form [name="name"]').value === 'Example draft' && !document.querySelector('.settings-save').classList.contains('hidden')`)); err != nil {
				t.Fatal(err)
			}
			eval(`document.querySelector('.settings-save button[type="button"]').click()`)
			if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](`document.querySelector('.settings-save').classList.contains('hidden')`)); err != nil {
				t.Fatal(err)
			}
			// The project overview keeps read-only summaries and Settings deep links.
			if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/projects/"+w.project.ID)); err != nil {
				t.Fatal(err)
			}
			wait(`.resource-summary`)
			if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](`!document.querySelector('.folder-card') && !!document.querySelector('a[href$="settings?section=folders"]') && !!document.querySelector('a[href$="settings?section=repositories"]')`)); err != nil {
				t.Fatal(err)
			}
			// The launch form offers the folders, with the attached one checked and fixed.
			eval(`[].filter.call(document.querySelectorAll('button'), function (b) { return (b.getAttribute('aria-label') || b.textContent) === 'Launch a worker'; })[0].click()`)
			wait("dialog.modal .folder-options")
			type launch struct {
				Folders []string `json:"folders"`
				Fixed   []bool   `json:"fixed"`
			}
			form, err := chromedp.Run(ctx, chromedp.Evaluate[launch](`(function(){
				var d = document.querySelector('dialog.modal');
				return { folders: [].map.call(d.querySelectorAll('[name="folder"] option'), function (o) { return o.value; }),
					fixed: [].map.call(d.querySelectorAll('.folder-options input'), function (b) { return b.disabled && b.checked; }) };
			})()`))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(form.Folders, []string{"", "data", "journal", "notes"}) || !slices.Equal(form.Fixed, []bool{false, true, false}) {
				t.Errorf("launch form = %+v", form)
			}
			eval(`document.querySelector('dialog.modal [name="folder"]').scrollIntoView({block: 'center'})`)
			shot("launch", false)
			eval(`document.querySelector('dialog.modal').close()`)
			gone("dialog.modal")

			mu.Lock()
			defer mu.Unlock()
			if len(errs) > 0 {
				t.Errorf("page errors: %q", errs)
			}
		})
	}
}

// jsString quotes s for a JavaScript expression.
func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
