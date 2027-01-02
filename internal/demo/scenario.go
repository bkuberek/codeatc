package demo

// This file is the demo's world (demo.md, "Scenario"): every name, path, prompt and line of output is invented.
// Nothing here describes a real machine, person or repository.

// Machine is one invented machine of the fleet.
type Machine struct {
	Name      string
	OS        string // linux or darwin
	OSVersion string
	Arch      string
	Cores     int
	MemoryGiB int
	DiskGiB   int
	// Load is the machine's usual load, as a share of its cores, and Memory the share of memory in use.
	Load, Memory float64
	// Workers says whether coordinators may launch workers on it, and Cap how many.
	Workers bool
	Cap     int
	// Created is how many days ago the machine joined, which the stats panels start their ranges at.
	Created int
	// SwapGiB is the size of its swap and SwapUsed the share in use, 0 to 1.
	SwapGiB  float64
	SwapUsed float64
	// MemoryBand is a fixed band of memory in use (low, high) that the wave moves through; zero means the share
	// formula.
	MemoryBand [2]float64
	// DiskFree is the share of the home disk free; 0 means 0.58.
	DiskFree float64
	// SrcDiskGiB is a disk of its own for ~/src, which holds the checkouts (role projects); 0 means none. SrcDiskFree
	// is its share free.
	SrcDiskGiB  int
	SrcDiskFree float64
	// UptimeDays is how long the machine has been up when the demo starts.
	UptimeDays int
}

// Fleet is the demo's machines. orion holds the console.
var Fleet = []Machine{
	{Name: "orion", OS: "linux", OSVersion: "Ubuntu 24.04.3 LTS", Arch: "amd64", Cores: 16, MemoryGiB: 64, DiskGiB: 1863, Load: 0.32, Memory: 0.41, Workers: true, Cap: 6, Created: 61, SwapGiB: 8, SwapUsed: 0.025, UptimeDays: 41},
	{Name: "vega", OS: "linux", OSVersion: "Debian 13", Arch: "arm64", Cores: 12, MemoryGiB: 32, DiskGiB: 931, Load: 0.46, Memory: 0.52, Workers: true, Cap: 6, Created: 54, SwapGiB: 4, SwapUsed: 0.60, MemoryBand: [2]float64{0.81, 0.83}, UptimeDays: 17},
	{Name: "lyra", OS: "darwin", OSVersion: "15.5", Arch: "arm64", Cores: 24, MemoryGiB: 128, DiskGiB: 3726, Load: 0.21, Memory: 0.38, Workers: true, Cap: 8, Created: 47, SwapGiB: 2, SwapUsed: 0.40, UptimeDays: 9},
	{Name: "atlas", OS: "linux", OSVersion: "Fedora 43", Arch: "amd64", Cores: 32, MemoryGiB: 128, DiskGiB: 3726, Load: 0.38, Memory: 0.33, Workers: true, Cap: 8, Created: 40, SwapGiB: 16, SwapUsed: 0.00625, SrcDiskGiB: 7452, SrcDiskFree: 0.63, UptimeDays: 63},
	{Name: "nova", OS: "darwin", OSVersion: "15.4.1", Arch: "arm64", Cores: 12, MemoryGiB: 36, DiskGiB: 931, Load: 0.55, Memory: 0.78, Workers: true, Cap: 5, Created: 33, SwapGiB: 4, SwapUsed: 0.75, UptimeDays: 6},
	{Name: "kepler", OS: "linux", OSVersion: "Ubuntu 22.04.5 LTS", Arch: "amd64", Cores: 8, MemoryGiB: 16, DiskGiB: 465, Load: 0.62, Memory: 0.64, Workers: true, Cap: 2, Created: 19, SwapGiB: 2, SwapUsed: 0.30, DiskFree: 0.04, UptimeDays: 23},
}

// ConsoleMachine is the machine the console runs on, and the default coordinator machine.
const ConsoleMachine = "orion"

// Repo is one repository of a project, with the files the demo writes into its checkouts.
type Repo struct {
	Slug, Name, URL string
	// Machines are the machines that hold a checkout of it.
	Machines []string
	// Files are the checkout's files, path to content, beside a README and the tracker's files.
	Files map[string]string
}

// Folder is a project folder (folders.md).
type Folder struct {
	Slug, Name, Purpose, Description string
	Access                           string
	Machines                         []string
	Files                            map[string]string
}

// Item is a tracker item, a Beads issue or a task file.
type Item struct {
	ID, Title, State, Type string
	Priority               int
	Labels                 []string
	Assignee               string
	Body                   string
	BlockedBy              []string
	// Age is how many days ago the item was made, and Closed how many days ago it was closed, for a done one.
	Age, Closed int
}

// Role is a project role beside coordinator and worker (roles.md).
type Role struct {
	Slug, Name, Description string
	Lifecycle               string // standing or on_demand
	Provider                string // claude, codex, other or random
	Machine                 string
	Reviews                 bool
	CoordinatorChooses      bool
}

// Project is one invented project.
type Project struct {
	Slug, Name, Color, Description string
	Tracker                        string // none, beads or files
	TrackerRef                     string
	Autonomy                       string
	CoordinatorMachine             string
	CoordinatorProvider            string
	Repos                          []Repo
	Folders                        []Folder
	Roles                          []Role
	Items                          []Item
	Streams                        []Stream
	// Economy is the project's economy settings as JSON (data-model.md, "Projects"), empty for none.
	Economy string
}

// Stream is a stream of a project's work (work.md, "Streams"): a label scope, the paths it owns and its worker cap.
type Stream struct {
	Slug, Name, Label string
	Paths             []string
	MaxWorkers        int
}

// Projects are the demo's projects.
var Projects = []Project{
	{
		Slug: "harbor", Name: "Harbor", Color: "#3b82f6", Tracker: "beads", TrackerRef: ".beads",
		Description: "Order and inventory API for a fictional chain of bike shops.",
		Autonomy:    "autonomous", CoordinatorMachine: "orion", CoordinatorProvider: "claude",
		Repos: []Repo{
			{Slug: "harbor-api", Name: "harbor-api", URL: "git@github.com:example/harbor-api.git", Machines: []string{"orion", "vega", "atlas", "lyra"}, Files: harborAPIFiles},
			{Slug: "harbor-web", Name: "harbor-web", URL: "git@github.com:example/harbor-web.git", Machines: []string{"orion", "lyra", "nova"}, Files: harborWebFiles},
		},
		Folders: []Folder{{Slug: "notes", Name: "Harbor notes", Purpose: "notes", Description: "Design notes and the release log, shared by every session of the project.", Access: "write", Machines: []string{"orion", "vega", "atlas"}, Files: harborNotes}},
		Roles: []Role{
			{Slug: "reviewer", Name: "Reviewer", Description: "Reviews every pull request with the provider that did not write it.", Lifecycle: "on_demand", Provider: "other", CoordinatorChooses: true, Reviews: true},
			{Slug: "planner", Name: "Planner", Description: "Keeps the backlog groomed and splits epics into issues.", Lifecycle: "standing", Provider: "claude", Machine: "lyra"},
		},
		Items: []Item{
			{ID: "hb-118", Title: "Rate-limit the public order endpoints", State: "open", Type: "feature", Priority: 1, Labels: []string{"api", "security"}, Age: 3, Body: "Clients of /v1/orders can exhaust the pool. Add a token bucket per API key, 120 requests a minute, and answer 429 with Retry-After."},
			{ID: "hb-119", Title: "Paginate GET /v1/orders with cursors", State: "open", Type: "feature", Priority: 2, Labels: []string{"api"}, Age: 3, Body: "Offset pagination drifts while orders arrive. Switch to opaque cursors over (created_at, id)."},
			{ID: "hb-112", Title: "Idempotency keys for POST /v1/payments", State: "in_progress", Type: "feature", Priority: 1, Labels: []string{"api", "payments"}, Assignee: "harbor-worker-4", Age: 6},
			{ID: "hb-115", Title: "Move stock reservations to a single transaction", State: "in_progress", Type: "bug", Priority: 0, Labels: []string{"inventory"}, Assignee: "harbor-worker-5", Age: 5},
			{ID: "hb-120", Title: "Webhook retries with exponential backoff", State: "open", Type: "feature", Priority: 2, Labels: []string{"webhooks"}, Age: 2, BlockedBy: []string{"hb-112"}},
			{ID: "hb-121", Title: "Export orders as CSV from the admin", State: "open", Type: "feature", Priority: 3, Labels: []string{"web"}, Age: 1},
			{ID: "hb-109", Title: "Fix the N+1 query on the store list", State: "closed", Type: "bug", Priority: 1, Labels: []string{"performance"}, Age: 9, Closed: 1},
			{ID: "hb-104", Title: "Structured logs with request IDs", State: "closed", Type: "task", Priority: 2, Labels: []string{"observability"}, Age: 12, Closed: 4},
			{ID: "hb-101", Title: "Split the monolith config into per-service files", State: "closed", Type: "chore", Priority: 3, Age: 14, Closed: 8},
			{ID: "hb-122", Title: "Audit trail for refunds", State: "blocked", Type: "feature", Priority: 2, Labels: []string{"payments"}, Age: 2, BlockedBy: []string{"hb-112"}},
			{ID: "hb-123", Title: "Spike: gRPC for the warehouse sync", State: "deferred", Type: "task", Priority: 4, Age: 8},
		},
		Streams: []Stream{
			{Slug: "payments", Name: "Payments", Label: "payments", Paths: []string{"services/api/payments/"}, MaxWorkers: 2},
			{Slug: "orders", Name: "Orders", Label: "api", Paths: []string{"services/api/orders/"}, MaxWorkers: 2},
			{Slug: "web", Name: "Web", Label: "web", Paths: []string{"harbor-web/"}, MaxWorkers: 1},
		},
		// The budget guard with a daily cap well above a day of the seeded history, so it shows and holds nothing.
		Economy: `{"budget_guard": true, "daily_spend_cap_usd": 500}`,
	},
	{
		Slug: "lumen", Name: "Lumen", Color: "#a855f7", Tracker: "files", TrackerRef: "odd/tasks/*.md",
		Description: "A design system and component library: tokens, React components and their docs site.",
		Autonomy:    "supervised", CoordinatorMachine: "lyra", CoordinatorProvider: "codex",
		Repos: []Repo{{Slug: "lumen", Name: "lumen", URL: "git@github.com:example/lumen.git", Machines: []string{"lyra", "nova", "orion"}, Files: lumenFiles}},
		Roles: []Role{{Slug: "reviewer", Name: "Reviewer", Description: "Checks accessibility and visual regressions on each pull request.", Lifecycle: "on_demand", Provider: "claude", Machine: "nova", Reviews: true}},
		Items: []Item{
			{ID: "LUM-019", Title: "Dark mode tokens for the surface scale", State: "done", Age: 10, Closed: 2},
			{ID: "LUM-021", Title: "Combobox with async options", State: "in_progress", Age: 4, Assignee: "lumen-worker-2"},
			{ID: "LUM-022", Title: "Focus rings that pass WCAG 2.2", State: "todo", Age: 3},
			{ID: "LUM-023", Title: "Visual regression snapshots in CI", State: "todo", Age: 3, BlockedBy: []string{"LUM-022"}},
			{ID: "LUM-024", Title: "Date picker keyboard navigation", State: "in_progress", Age: 2, Assignee: "lumen-worker-3"},
			{ID: "LUM-025", Title: "Docs: theming guide", State: "backlog", Age: 1},
			{ID: "LUM-017", Title: "Drop the legacy grid", State: "done", Age: 15, Closed: 6},
		},
	},
	{
		Slug: "tidewater", Name: "Tidewater", Color: "#14b8a6", Tracker: "beads", TrackerRef: ".beads",
		Description: "Event ingestion and nightly rollups for a made-up sensor network.",
		Autonomy:    "supervised", CoordinatorMachine: "atlas", CoordinatorProvider: "claude",
		Repos: []Repo{{Slug: "tidewater", Name: "tidewater", URL: "git@github.com:example/tidewater.git", Machines: []string{"atlas", "kepler", "orion"}, Files: tidewaterFiles}},
		Items: []Item{
			{ID: "tw-31", Title: "Retention policy for raw events", State: "in_progress", Type: "task", Priority: 1, Labels: []string{"storage"}, Assignee: "tidewater-worker-3", Age: 4},
			{ID: "tw-28", Title: "Backfill the hourly rollups after the outage", State: "in_progress", Type: "bug", Priority: 0, Labels: []string{"rollups"}, Assignee: "tidewater-worker-2", Age: 5},
			{ID: "tw-33", Title: "Parquet export for the analysts", State: "open", Type: "feature", Priority: 2, Age: 2},
			{ID: "tw-34", Title: "Alert when a station goes quiet", State: "open", Type: "feature", Priority: 2, Age: 1, BlockedBy: []string{"tw-31"}},
			{ID: "tw-27", Title: "Deduplicate late events by sequence", State: "closed", Type: "bug", Priority: 1, Age: 7, Closed: 1},
			{ID: "tw-25", Title: "Schema registry for event versions", State: "closed", Type: "feature", Priority: 2, Age: 13, Closed: 5},
		},
	},
	{
		Slug: "quill", Name: "Quill", Color: "#f59e0b", Tracker: "files", TrackerRef: "tasks/ledger.md",
		Description: "A static site generator for documentation, written in Rust.",
		Autonomy:    "autonomous", CoordinatorMachine: "vega", CoordinatorProvider: "codex",
		Repos: []Repo{{Slug: "quill", Name: "quill", URL: "git@github.com:example/quill.git", Machines: []string{"vega", "kepler", "orion"}, Files: quillFiles}},
		Roles: []Role{{Slug: "planner", Name: "Planner", Description: "Writes the release plan and keeps the task files current.", Lifecycle: "on_demand", Provider: "random", CoordinatorChooses: true, Machine: "orion"}},
		Items: []Item{
			{ID: "Q-5", Title: "Incremental rebuilds", State: "done", Age: 9, Closed: 3},
			{ID: "Q-7", Title: "Search index in WebAssembly", State: "in_progress", Age: 4, Assignee: "quill-worker-1"},
			{ID: "Q-8", Title: "Admonition blocks", State: "approved", Age: 2},
			{ID: "Q-9", Title: "Versioned docs switcher", State: "queued", Age: 2},
		},
	},
	{
		Slug: "meridian", Name: "Meridian", Color: "#ef4444", Tracker: "none",
		Description: "Offline-first mobile app for field inspections, built with React Native.",
		Autonomy:    "manual", CoordinatorMachine: "nova", CoordinatorProvider: "claude",
		Repos: []Repo{{Slug: "meridian", Name: "meridian", URL: "git@github.com:example/meridian.git", Machines: []string{"nova", "lyra", "orion"}, Files: meridianFiles}},
	},
}

// The parts a session plays (demo.md, "Sessions").
const (
	PartCoordinator = "coordinator"
	PartWorker      = "worker"
	PartPlanner     = "planner"
	PartReviewer    = "reviewer"
	PartOwner       = "owner"
)

// Session is one session the demo starts when it starts. The live story launches more.
type Session struct {
	// Key names the session in the scripts.
	Key     string
	Project string
	// Stream is the stream of the project a launched session works for, by slug, empty for none.
	Stream   string
	Part     string
	Machine  string
	Provider string
	Model    string
	Issue    string
	// Script is the script the session plays (scripts.go).
	Script string
	// Repo is the repository it runs in; empty is the project's first.
	Repo string
}

// Sessions are the sessions the demo launches at start, in order.
var Sessions = []Session{
	{Key: "harbor-coord", Project: "harbor", Part: PartCoordinator, Machine: "orion", Provider: "claude", Model: "opus", Script: "harbor-coordinator"},
	{Key: "harbor-112", Project: "harbor", Part: PartWorker, Machine: "vega", Provider: "claude", Model: "sonnet", Issue: "hb-112", Script: "worker-busy"},
	{Key: "harbor-115", Project: "harbor", Part: PartWorker, Machine: "atlas", Provider: "codex", Model: "gpt-5.5", Issue: "hb-115", Script: "worker-busy"},
	{Key: "harbor-planner", Project: "harbor", Part: PartPlanner, Machine: "lyra", Provider: "claude", Model: "opus", Script: "planner-idle"},
	{Key: "harbor-109", Project: "harbor", Part: PartWorker, Machine: "vega", Provider: "claude", Model: "sonnet", Issue: "hb-109", Script: "worker-finished"},
	{Key: "lumen-coord", Project: "lumen", Part: PartCoordinator, Machine: "lyra", Provider: "codex", Model: "gpt-5.5", Script: "lumen-coordinator"},
	{Key: "lumen-021", Project: "lumen", Part: PartWorker, Machine: "nova", Provider: "claude", Model: "sonnet", Issue: "LUM-021", Script: "worker-permission"},
	{Key: "lumen-024", Project: "lumen", Part: PartWorker, Machine: "lyra", Provider: "codex", Model: "gpt-5.5", Issue: "LUM-024", Script: "worker-busy"},
	{Key: "lumen-019", Project: "lumen", Part: PartWorker, Machine: "nova", Provider: "claude", Model: "sonnet", Issue: "LUM-019", Script: "worker-finished"},
	{Key: "tide-coord", Project: "tidewater", Part: PartCoordinator, Machine: "atlas", Provider: "claude", Model: "opus", Script: "coordinator-watch"},
	{Key: "tide-31", Project: "tidewater", Part: PartWorker, Machine: "kepler", Provider: "claude", Model: "sonnet", Issue: "tw-31", Script: "worker-asks-owner"},
	{Key: "tide-28", Project: "tidewater", Part: PartWorker, Machine: "atlas", Provider: "codex", Model: "gpt-5.5", Issue: "tw-28", Script: "worker-busy"},
	{Key: "tide-27", Project: "tidewater", Part: PartWorker, Machine: "kepler", Provider: "codex", Model: "gpt-5.5", Issue: "tw-27", Script: "worker-finished"},
	{Key: "quill-coord", Project: "quill", Part: PartCoordinator, Machine: "vega", Provider: "codex", Model: "gpt-5.5", Script: "coordinator-idle"},
	{Key: "quill-7", Project: "quill", Part: PartWorker, Machine: "kepler", Provider: "codex", Model: "gpt-5.5", Issue: "Q-7", Script: "worker-busy"},
	{Key: "quill-planner", Project: "quill", Part: PartPlanner, Machine: "orion", Provider: "claude", Model: "opus", Script: "planner-busy"},
	{Key: "quill-5", Project: "quill", Part: PartWorker, Machine: "vega", Provider: "codex", Model: "gpt-5.5", Issue: "Q-5", Script: "worker-stopped"},
	{Key: "meridian-owner", Project: "meridian", Part: PartOwner, Machine: "nova", Provider: "claude", Model: "opus", Script: "owner-explore"},
	{Key: "meridian-spike", Project: "meridian", Part: PartOwner, Machine: "orion", Provider: "codex", Model: "gpt-5.5", Script: "owner-idle"},
	{Key: "meridian-old", Project: "meridian", Part: PartOwner, Machine: "lyra", Provider: "claude", Model: "sonnet", Script: "worker-finished"},
}

// StoryWorkers are the workers the harbor coordinator launches in each run of the live story, and the reviewer it
// asks for.
var StoryWorkers = []Session{
	{Key: "story-118", Project: "harbor", Stream: "orders", Part: PartWorker, Machine: "vega", Provider: "claude", Model: "sonnet", Issue: "hb-118", Script: "story-worker-118"},
	{Key: "story-119", Project: "harbor", Stream: "orders", Part: PartWorker, Machine: "atlas", Provider: "codex", Model: "gpt-5.5", Issue: "hb-119", Script: "story-worker-119"},
}
