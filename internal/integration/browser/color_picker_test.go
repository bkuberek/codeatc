//go:build browser

package browser

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/store"
)

// TestTheColourPickerInProjectSettings picks a colour with the native picker and saves it, then chooses None: the
// picker shows the slug's hue as a hex, and the project still saves with no colour.
func TestTheColourPickerInProjectSettings(t *testing.T) {
	path := chromium(t)
	shots := os.Getenv(EnvShots)
	for _, scheme := range []string{"light", "dark"} {
		t.Run(scheme, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			cookie := w.signIn()
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
			alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer stopAlloc()
			browser, stopBrowser := chromedp.NewContext(alloc)
			defer stopBrowser()
			ctx, cancel := context.WithTimeout(browser, 60*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(1200, 900), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				if _, err := cdp.Call(ctx, target, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}}}); err != nil {
					return err
				}
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=general")); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := bindPoll(ctx, t)
			picker := `document.querySelector('.color-field input[type="color"][aria-label="Pick a colour"]')`
			hex := `document.querySelector('[aria-label="Colour as #rrggbb"]')`
			pressed := `[...document.querySelectorAll('.swatches .swatch')].filter(b => b.getAttribute('aria-pressed') === 'true').map(b => b.getAttribute('aria-label')).join()`
			wait(picker + ` && ` + picker + `.value === '#2563eb' && ` + hex + `.value === '#2563eb' && ` + pressed + ` === 'Blue'`)

			// Picking a colour (input, then change, as the browser's picker fires them) fills the box in lowercase and
			// clears the swatches' pressed state.
			eval(`var p = ` + picker + `; p.value = '#ff8800'; p.dispatchEvent(new Event('input', {bubbles: true})); p.dispatchEvent(new Event('change', {bubbles: true}))`)
			wait(hex + `.value === '#ff8800' && ` + pressed + ` === '' && ` + hex + `.getAttribute('aria-invalid') === 'false' && document.querySelector('.color-preview .proj-dot').style.getPropertyValue('--proj-color') === '#ff8800'`)
			// Typing a valid hex moves the picker, and a swatch moves both.
			eval(`var x = ` + hex + `; x.value = '#00AA55'; x.dispatchEvent(new Event('input', {bubbles: true}))`)
			wait(picker + `.value === '#00aa55'`)
			eval(`var x = ` + hex + `; x.value = '#ff8800'; x.dispatchEvent(new Event('input', {bubbles: true}))`)
			wait(picker + `.value === '#ff8800'`)
			eval(`__browserClick([...document.querySelectorAll('.swatches .swatch')].find(b => b.getAttribute('aria-label') === 'Red'))`)
			wait(picker + `.value === '#dc2626' && ` + hex + `.value === '#dc2626'`)
			eval(`var p = ` + picker + `; p.value = '#ff8800'; p.dispatchEvent(new Event('input', {bubbles: true})); p.dispatchEvent(new Event('change', {bubbles: true}))`)
			wait(`document.querySelector('.settings-save [role="status"]').textContent === '1 unsaved change'`)
			if shots != "" {
				if err := os.MkdirAll(shots, 0o755); err != nil {
					t.Fatal(err)
				}
				eval(`document.querySelector('.color-field').scrollIntoView({block: 'center'})`)
				wait(`document.fonts.status === 'loaded'`)
				png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(shots, "g34-colour-picker-"+scheme+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			eval(`__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden')`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil || colourOf(&saved) != "#ff8800" {
				t.Fatalf("saved colour = %q, %v; want #ff8800", colourOf(&saved), err)
			}

			save := func() {
				eval(`__browserClick(document.querySelector('.settings-save button[type="submit"]'))`)
			}
			typeHex := func(text string) {
				eval(`var x = ` + hex + `; x.value = '` + text + `'; x.dispatchEvent(new Event('input', {bubbles: true}))`)
			}
			stored := func(want string) {
				t.Helper()
				got, err := w.st.GetProject(t.Context(), w.project.ID)
				if err != nil || colourOf(&got) != want {
					t.Fatalf("stored colour = %q, %v; want %q", colourOf(&got), err, want)
				}
			}
			dot := `document.querySelector('.color-preview .proj-dot').style.getPropertyValue('--proj-color')`

			// A hex that is not a colour is refused with the field's own error, and nothing is stored.
			typeHex("#zzzzzz")
			wait(hex + `.getAttribute('aria-invalid') === 'true'`)
			save()
			wait(`!!document.querySelector('.field:has(.color-field) .field-error[role="alert"]') && !document.querySelector('.settings-save').classList.contains('hidden')`)
			stored("#ff8800")

			// A valid colour saves, and a reload shows it in the box, the picker, the pressed swatch and the dot.
			typeHex("#2563eb")
			wait(picker + `.value === '#2563eb'`)
			save()
			wait(`document.querySelector('.settings-save').classList.contains('hidden')`)
			stored("#2563eb")
			if _, err := chromedp.Run(ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			wait(picker + ` && ` + hex + `.value === '#2563eb' && ` + picker + `.value === '#2563eb' && ` + pressed + ` === 'Blue' && ` + dot + ` === '#2563eb'`)

			// None saves no colour; after a reload the picker shows the slug's hue while the hex box is empty.
			eval(`__browserClick([...document.querySelectorAll('.swatches .swatch')].find(b => b.getAttribute('aria-label') === 'None'))`)
			wait(hex + `.value === '' && ` + pressed + ` === 'None' && /^#[0-9a-f]{6}$/.test(` + picker + `.value) && ` + picker + `.value !== '#2563eb'`)
			save()
			wait(`document.querySelector('.settings-save').classList.contains('hidden')`)
			stored("")
			if _, err := chromedp.Run(ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			wait(picker + ` && ` + hex + `.value === '' && ` + pressed + ` === 'None' && /^#[0-9a-f]{6}$/.test(` + picker + `.value) && ` + picker + `.value !== '#2563eb'`)
		})
	}
}

// colourOf is a project's colour, "" when it has none.
func colourOf(p *store.Project) string {
	if p == nil || p.Color == nil {
		return ""
	}
	return *p.Color
}
