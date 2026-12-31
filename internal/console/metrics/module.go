// Package metrics is the console's usage feature: the JSON endpoints that answer the charts and tables of the usage
// views from the stored rollups, counters and windows, the embedded page and chart component that draw them, and the
// route that takes ccusage's daily history (metrics.md, "Console dashboard fields", "Console charts" and
// "Backfill with ccusage"). It is a console.Module: cmd/atc-tower lists it, and the console core imports nothing of it.
//
// The endpoints are the owner's (the identity, the session cookie, and for a change the origin check) and are
// reads plus owner-only subscription naming and assignment writes, and the daemon's backfill route. Every dollar figure in an answer is an API-equivalent estimate,
// and says so.
package metrics

import (
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/web"
	usageui "github.com/bkuberek/codeatc/web/usage"
)

// Routes of the module, besides the worker protocol's backfill route.
const (
	PathPage     = "/usage"
	PathUsageUI  = "/ui/usage/"
	PathUPlot    = "/ui/vendor/uplot/"
	PathOverview = "/v1/usage/overview"
	PathSeries   = "/v1/usage/series"
	PathWindows  = "/v1/usage/windows"
	PathSessions = "/v1/usage/sessions"
	PathHistory  = "/v1/usage/history"
	PathFleet    = "/v1/usage/fleet"
)

// PageCSP is the content security policy of the usage page: it runs its own scripts and styles, reads the console's
// own JSON, and loads nothing from elsewhere. The page has no inline script, style or handler.
const PageCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; " +
	"font-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// Module is the usage feature of the console.
type Module struct {
	now     func() time.Time
	cache   *statsCache
	started int64 // when the module was registered: the console's start, which the resource ring dates from
}

// Option adjusts a Module.
type Option func(*Module)

// WithClock sets the clock, for tests. The default is the store's.
func WithClock(now func() time.Time) Option { return func(m *Module) { m.now = now } }

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

var _ console.Module = (*Module)(nil)

// Register adds the module's routes.
func (m *Module) Register(r *console.Routes) error {
	st := r.Store()
	if m.now == nil {
		m.now = st.Now
	}
	m.cache = newStatsCache(m.now)
	m.started = m.now().UnixMilli()
	r.Owner("GET "+pathSubscriptions, wrap(m.getSubscriptions(st)))
	r.Owner("POST "+pathSubscriptions, wrap(m.createSubscription(st)))
	r.Owner("PATCH "+pathSubscriptions+"/{id}", wrap(m.renameSubscription(st)))
	r.Owner("POST "+pathSubscriptions+"/{id}/merge", wrap(m.mergeSubscription(st)))
	r.Owner("PUT "+pathSubscriptions+"/assignment", wrap(m.assignSubscription(st)))
	r.Owner("GET "+PathOverview, wrap(m.getOverview(st)))
	r.Owner("GET "+PathSeries, wrap(m.getSeries(st)))
	r.Owner("GET "+PathWindows, wrap(m.getWindows(st)))
	r.Owner("GET "+PathWindows+"/history", wrap(m.getWindowHistory(st)))
	r.Owner("GET "+PathSessions, wrap(m.getSessions(st)))
	r.Owner("GET "+PathSessions+"/{lane_id}", wrap(m.getSessionDetail(st)))
	r.Owner("GET "+PathHistory, wrap(m.getHistory(st)))
	r.Owner("GET "+PathFleet, wrap(m.getFleet(st)))
	r.Owner("GET "+PathTasks, wrap(m.getTasks(st)))
	r.Owner("GET "+PathWakes, wrap(m.getWakes(st)))
	r.Owner("GET "+PathPoints, wrap(m.getPoints(st)))
	r.Owner("GET "+PathStatsMachines+"{id}", wrap(m.getMachineStats(st)))
	r.Owner("GET "+PathStatsMachines+"{id}/resources", wrap(m.getMachineResources(st)))
	r.Owner("GET "+PathStatsProjects+"{project}", wrap(m.getProjectStats(st)))

	r.Owner("GET "+PathPage, func(w http.ResponseWriter, r *http.Request, o console.Owner) error {
		w.Header().Set("Content-Security-Policy", PageCSP)
		return serveFile(usageui.Files, "usage.html")(w, r, o)
	})
	r.Owner("GET "+PathUsageUI+"{file}", serveDir(usageui.Files, ".", assetName))
	r.Owner("GET "+PathUPlot+"{file}", serveDir(web.UPlot, "vendor/uplot/dist", assetName))

	r.Machine(protocol.PatternUsageBackfill, m.postBackfill(st, r.Logger()))
	return nil
}

// wrap adapts a handler that has no use for the owner.
func wrap(h func(http.ResponseWriter, *http.Request) error) console.OwnerHandler {
	return func(w http.ResponseWriter, r *http.Request, _ console.Owner) error { return h(w, r) }
}

// assetName is a file name the module serves: a plain name, no path.
var assetPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func assetName(name string) bool { return assetPattern.MatchString(name) }

// serveFile answers with one embedded file.
func serveFile(files fs.FS, name string) console.OwnerHandler {
	return func(w http.ResponseWriter, _ *http.Request, _ console.Owner) error {
		return writeFile(w, files, name)
	}
}

// serveDir answers with a file of an embedded directory, named by the route's {file}. Only plain names are
// served, so a request cannot reach a path.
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
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(raw)
	return nil
}
