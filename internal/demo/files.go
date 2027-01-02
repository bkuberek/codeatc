package demo

// The files the demo writes into its invented checkouts and folders, for the file browser and the Work view.

var harborAPIFiles = map[string]string{
	"README.md": `# harbor-api

The order and inventory API behind the Harbor bike shops.

## Run it

` + "```bash" + `
make dev        # Postgres in a container, the API on :8080
make test       # unit and integration tests
` + "```" + `

## Layout

| Path | What |
|---|---|
| cmd/harbor | The server |
| internal/orders | Orders, carts and checkout |
| internal/stock | Stock levels and reservations |
| internal/payments | Payment intents and refunds |
`,
	"go.mod": "module example.com/harbor-api\n\ngo 1.26\n",
	"cmd/harbor/main.go": `package main

import (
	"log/slog"
	"net/http"
	"os"

	"example.com/harbor-api/internal/orders"
	"example.com/harbor-api/internal/stock"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	mux := http.NewServeMux()
	orders.Register(mux, log)
	stock.Register(mux, log)
	log.Info("listening", "addr", ":8080")
	if err := http.ListenAndServe(":8080", mux); err != nil {
		log.Error("server stopped", "err", err)
		os.Exit(1)
	}
}
`,
	"internal/orders/handler.go": `package orders

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// Register adds the order routes.
func Register(mux *http.ServeMux, log *slog.Logger) {
	h := &handler{log: log}
	mux.HandleFunc("GET /v1/orders", h.list)
	mux.HandleFunc("POST /v1/orders", h.create)
	mux.HandleFunc("GET /v1/orders/{id}", h.get)
}

type handler struct{ log *slog.Logger }

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	page, err := parsePage(r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"orders": []any{}, "next": page.Next})
}

func (h *handler) create(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusCreated) }

func (h *handler) get(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }
`,
	"internal/orders/page.go": `package orders

import (
	"errors"
	"net/url"
	"strconv"
)

// Page is a request for one page of orders.
type Page struct {
	Limit int
	Next  string
}

func parsePage(q url.Values) (Page, error) {
	p := Page{Limit: 50, Next: q.Get("cursor")}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			return p, errors.New("limit is 1 to 200")
		}
		p.Limit = n
	}
	return p, nil
}
`,
	"internal/stock/reserve.go": `package stock

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
)

// Register adds the stock routes.
func Register(mux *http.ServeMux, log *slog.Logger) {}

// Reserve holds quantity of a SKU for an order, in one transaction with the order's lines.
func Reserve(ctx context.Context, tx *sql.Tx, sku string, quantity int) error {
	_, err := tx.ExecContext(ctx,
		"UPDATE stock SET reserved = reserved + $2 WHERE sku = $1 AND on_hand - reserved >= $2", sku, quantity)
	return err
}
`,
	"docs/api.md": "# API\n\n- `GET /v1/orders` lists orders, newest first.\n- `POST /v1/orders` creates one.\n- `GET /v1/stock/{sku}` reads a stock level.\n",
}

var harborWebFiles = map[string]string{
	"README.md":    "# harbor-web\n\nThe admin for Harbor's shops: orders, stock and refunds. Vite and React.\n",
	"package.json": "{\n  \"name\": \"harbor-web\",\n  \"private\": true,\n  \"scripts\": {\"dev\": \"vite\", \"test\": \"vitest\"}\n}\n",
	"src/App.tsx": `import { Orders } from './orders/Orders';

export function App() {
  return (
    <main>
      <h1>Harbor admin</h1>
      <Orders />
    </main>
  );
}
`,
}

var harborNotes = map[string]string{
	"release-log.md": "# Release log\n\n## 2.14\n\n- Structured logs with request IDs (hb-104)\n- The store list no longer runs one query per store (hb-109)\n",
	"design/rate-limits.md": `# Rate limits

A token bucket per API key, kept in Postgres with one row per key and refilled on read.

- 120 requests a minute for orders, 30 for payments.
- 429 with Retry-After, in seconds.
- Internal callers carry a key with no limit.
`,
}

var lumenFiles = map[string]string{
	"README.md":    "# Lumen\n\nTokens, components and the docs site of the Lumen design system.\n",
	"package.json": "{\n  \"name\": \"@example/lumen\",\n  \"version\": \"4.2.0\",\n  \"private\": true\n}\n",
	"tokens/color.json": `{
  "surface": {"0": "#ffffff", "1": "#f6f7f9", "2": "#eceef2"},
  "accent": {"base": "#7c3aed", "hover": "#6d28d9"}
}
`,
	"src/combobox/Combobox.tsx": `export interface ComboboxProps<T> {
  load: (query: string) => Promise<T[]>;
  label: string;
}

export function Combobox<T>({ label }: ComboboxProps<T>) {
  return <div role="combobox" aria-label={label} />;
}
`,
}

var tidewaterFiles = map[string]string{
	"README.md":      "# Tidewater\n\nIngests station events into Postgres and rolls them up every hour.\n",
	"pyproject.toml": "[project]\nname = \"tidewater\"\nversion = \"0.9.3\"\nrequires-python = \">=3.13\"\n",
	"tidewater/rollup.py": `"""Hourly rollups of station events."""

from datetime import datetime, timedelta


def hours(start: datetime, end: datetime):
    t = start.replace(minute=0, second=0, microsecond=0)
    while t < end:
        yield t
        t += timedelta(hours=1)
`,
}

var quillFiles = map[string]string{
	"README.md":  "# quill\n\nA documentation site generator: Markdown in, a fast static site out.\n",
	"Cargo.toml": "[package]\nname = \"quill\"\nversion = \"0.12.0\"\nedition = \"2024\"\n",
	"src/main.rs": `fn main() {
    let args: Vec<String> = std::env::args().collect();
    println!("quill {}", args.get(1).map(String::as_str).unwrap_or("build"));
}
`,
}

var meridianFiles = map[string]string{
	"README.md":    "# Meridian\n\nField inspections that work offline and sync when the signal comes back.\n",
	"package.json": "{\n  \"name\": \"meridian\",\n  \"private\": true\n}\n",
	"app/sync/queue.ts": `export interface Pending {
  id: string;
  body: unknown;
  attempts: number;
}

export function nextDelay(p: Pending): number {
  return Math.min(60_000, 1000 * 2 ** p.attempts);
}
`,
}

// retentionArtifact is the HTML a tidewater worker attaches to its question to the owner (owner-requests.md,
// "Artifacts").
const retentionArtifact = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Raw event retention</title>
<style>
body{font:15px/1.5 system-ui,sans-serif;margin:24px;color:#1f2937}
h1{font-size:20px;margin:0 0 4px}p{color:#4b5563}
table{border-collapse:collapse;width:100%;margin-top:16px}
th,td{text-align:left;padding:8px 10px;border-bottom:1px solid #e5e7eb}
th{font-weight:600;background:#f9fafb}.n{text-align:right;font-variant-numeric:tabular-nums}
.pick{background:#ecfdf5}
.bar{height:8px;border-radius:4px;background:#14b8a6}
</style></head><body>
<h1>Raw event retention</h1>
<p>Storage for raw station events at today's rate of 41 million events a day, compressed.</p>
<table>
<tr><th>Window</th><th class="n">Storage</th><th class="n">Monthly cost</th><th>Replay a rollup bug</th><th></th></tr>
<tr><td>30 days</td><td class="n">0.9 TB</td><td class="n">$21</td><td>Last month only</td><td><div class="bar" style="width:12%"></div></td></tr>
<tr class="pick"><td>90 days</td><td class="n">2.7 TB</td><td class="n">$62</td><td>A quarter</td><td><div class="bar" style="width:36%"></div></td></tr>
<tr><td>1 year</td><td class="n">11 TB</td><td class="n">$253</td><td>Any time this year</td><td><div class="bar" style="width:100%"></div></td></tr>
</table>
<p>Recommendation: 90 days. Rollups older than that are already verified by the nightly check.</p>
</body></html>
`

// datepickerNotes is the markdown a lumen worker attaches to its check (owner-requests.md, "Checks").
const datepickerNotes = `# Date picker keys (LUM-024)

Open the Stations page on a phone with a keyboard, focus the date field and press:

| Key | Expected |
|---|---|
| Left, Right | One day back or ahead |
| Up, Down | One week back or ahead |
| Page Up, Page Down | One month back or ahead |
| Home, End | The first or last day of the week |
| Enter | Chooses the day and closes the picker |

- [x] Desktop Chrome and Safari
- [ ] A phone with a keyboard
`
