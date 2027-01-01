// Package webui serves the console's web UI: the page that replaces the plain home page, the terminal page, and the
// embedded scripts, styles and vendored xterm.js they load (console-api.md, "Web UI"), with the web app manifest,
// icons and service worker that let a phone install it. The UI reads the JSON routes of the other modules and holds
// no state of its own. It is a console.Module: cmd/atc-tower lists it.
package webui

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/version"
	"github.com/bkuberek/codeatc/web"
	"github.com/bkuberek/codeatc/web/app"
	"github.com/bkuberek/codeatc/web/usage"
)

// Routes of the module, besides the home page.
const (
	PathTerminal = "/terminal"
	PathAppUI    = "/ui/app/"
	PathBrand    = "/ui/brand/"
	PathXTerm    = "/ui/vendor/xterm/"
	// PathWorker is the service worker. It sits at the root so that its scope covers every page of the console.
	PathWorker = "/sw.js"
)

// PageCSP is the policy of the UI's page: its own scripts and styles, its own JSON and event streams, its manifest
// and service worker, and nothing from elsewhere. The pages have no inline script, style or handler. frame-src 'self'
// lets the page frame an HTML artifact, which its own route runs in a sandbox (messaging.md, "HTML artifacts").
const PageCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; " +
	"font-src 'self'; manifest-src 'self'; worker-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// WorkerCSP is the policy of the service worker: it fetches from the console and nothing else. img-src is the
// notification's icon and badge: the browser checks them against the worker's policy, and under default-src 'none'
// it never fetches them.
const WorkerCSP = "default-src 'none'; connect-src 'self'; img-src 'self'"

// buildMark is the text of sw.js that the module replaces with the build's ID, and accessMark the one it replaces
// with the access provider's name (console-api.md, "Web UI").
const (
	buildMark  = "__LAB_BUILD__"
	accessMark = "__LAB_ACCESS__"
)

// TerminalCSP is the policy of the terminal page. xterm.js draws its screen with style elements that it writes
// itself, so this page allows inline styles and no more than that: scripts are still the console's own, and the
// socket is named, because not every browser lets 'self' cover a WebSocket.
func TerminalCSP(origin string) string {
	socket := strings.Replace(strings.Replace(origin, "https://", "wss://", 1), "http://", "ws://", 1)
	return "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self' " + socket +
		"; img-src 'self' data:; font-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}

// Module is the web UI of the console.
type Module struct {
	// build names this build of the UI's files, and worker is sw.js with that name and the access provider's in it.
	build  string
	worker []byte
}

// New returns the module.
func New() *Module {
	build := BuildID()
	raw, _ := fs.ReadFile(app.Files, "sw.js") // embedded, so it is there
	return &Module{build: build, worker: bytes.ReplaceAll(raw, []byte(buildMark), []byte(build))}
}

var _ console.Module = (*Module)(nil)

// Register adds the module's routes and takes over the home page.
func (m *Module) Register(r *console.Routes) error {
	m.worker = bytes.ReplaceAll(m.worker, []byte(accessMark), []byte(r.Config().Access))
	cfg := r.Config()
	r.Home(page("index.html", PageCSP))
	r.Owner("GET "+PathTerminal, pageFor("terminal.html", func(req *http.Request) string { return TerminalCSP(cfg.OriginFor(req)) }))
	r.Owner("GET "+PathWorker, m.serveWorker)
	r.Owner("GET "+PathAppUI+"{file}", serveDir(app.Files, ".", appFile))
	r.Identity("GET "+PathBrand+"{file}", serveDir(app.Files, ".", brandFile))
	r.Owner("GET "+PathXTerm+"{file}", serveDir(web.XTerm, "vendor/xterm/dist", vendorFile))
	return nil
}

// BuildID is a digest of every file the UI's pages load (the UI, the usage views and the vendored releases) and the
// console's version, so that a release that changes any of them gives the service worker a cache of its own.
func BuildID() string {
	sum := sha256.New()
	sum.Write([]byte(version.Version))
	for _, files := range []fs.FS{app.Files, usage.Files, web.XTerm, web.UPlot} {
		_ = fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			raw, err := fs.ReadFile(files, name)
			if err != nil {
				return err
			}
			sum.Write([]byte(name))
			sum.Write([]byte{0})
			sum.Write(raw)
			return nil
		})
	}
	return hex.EncodeToString(sum.Sum(nil))[:16]
}

// serveWorker answers with the service worker. Its policy lets it fetch from the console only.
func (m *Module) serveWorker(w http.ResponseWriter, _ *http.Request, _ console.Owner) error {
	if len(m.worker) == 0 {
		return store.ErrNotFound
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Content-Security-Policy", WorkerCSP)
	_, _ = w.Write(m.worker)
	return nil
}

var assetPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// appFile is a script, style, icon or the manifest of the UI: a plain name, and not one of the pages, which carry
// their policy, nor the service worker, which is served at the root with the build's ID in it.
func appFile(name string) bool {
	return assetPattern.MatchString(name) && !strings.HasSuffix(name, ".html") && !strings.HasSuffix(name, ".go") && name != "sw.js"
}

// brandFile is the web app manifest, one of the logo's icons, the wordmark, or one of the brand's fonts and its
// licence: files with no data in them that a browser and its installer fetch without the session cookie (the sign-in
// page uses the mark and the fonts too), so they need the owner's identity only.
func brandFile(name string) bool {
	switch name {
	case "manifest.webmanifest", "favicon.svg", "favicon-32.png", "apple-touch-icon.png",
		"icon-192.png", "icon-512.png", "icon-maskable-192.png", "icon-maskable-512.png", "badge-96.png",
		"wordmark-on-light.svg", "wordmark-on-dark.svg",
		"inter.woff2", "space-grotesk.woff2", "jetbrains-mono.woff2",
		"inter-OFL.txt", "space-grotesk-OFL.txt", "jetbrains-mono-OFL.txt":
		return true
	}
	return false
}

// vendorFile is a file of the vendored release that a page loads.
func vendorFile(name string) bool {
	switch name {
	case "xterm.js", "xterm.css", "addon-fit.js", "addon-webgl.js":
		return true
	}
	return false
}

// pageFor is page with a policy that depends on the request: the terminal's names the console's own WebSocket origin,
// which comes from the request when no base URL is configured.
func pageFor(name string, csp func(*http.Request) string) console.OwnerHandler {
	return func(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
		w.Header().Set("Content-Security-Policy", csp(r))
		return writeFile(w, app.Files, name)
	}
}

func page(name, csp string) console.OwnerHandler {
	return func(w http.ResponseWriter, _ *http.Request, _ console.Owner) error {
		w.Header().Set("Content-Security-Policy", csp)
		return writeFile(w, app.Files, name)
	}
}

// serveDir answers with a file of an embedded directory, named by the route's {file}. Only the names the filter
// allows are served, so a request cannot reach a path.
func serveDir(files fs.FS, dir string, allowed func(string) bool) console.OwnerHandler {
	return func(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
		name := r.PathValue("file")
		if !allowed(name) {
			return store.ErrNotFound
		}
		return writeFile(w, files, path.Join(dir, name))
	}
}

func writeFile(w http.ResponseWriter, files fs.FS, name string) error {
	raw, err := fs.ReadFile(files, name)
	if errors.Is(err, fs.ErrNotExist) {
		return store.ErrNotFound
	}
	if err != nil {
		return err
	}
	contentType := mime.TypeByExtension(path.Ext(name))
	switch path.Ext(name) {
	case ".webmanifest":
		// Not in Go's table, and a system's mime.types may not have it either.
		contentType = "application/manifest+json"
	case ".woff2":
		// Nor is a font.
		contentType = "font/woff2"
	}
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(raw)
	return nil
}
