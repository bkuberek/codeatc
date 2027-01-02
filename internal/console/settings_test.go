package console_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// ATC_TOWER_TIME_ZONE is an IANA zone name, and anything else is a configuration error that names the variable.
func TestLoadConfigReadsTheTimeZone(t *testing.T) {
	cfg, err := console.LoadConfig(env(map[string]string{console.EnvTimeZone: " Europe/Berlin "}))
	if err != nil || cfg.TimeZone != "Europe/Berlin" {
		t.Fatalf("zone = %q, %v", cfg.TimeZone, err)
	}
	if cfg, err := console.LoadConfig(env(nil)); err != nil || cfg.TimeZone != "" {
		t.Fatalf("unset zone = %q, %v", cfg.TimeZone, err)
	}
	for _, zone := range []string{"Mars/Olympus", "Local", "europe berlin"} {
		_, err := console.LoadConfig(env(map[string]string{console.EnvTimeZone: zone}))
		if !errors.Is(err, console.ErrConfig) || !strings.Contains(err.Error(), console.EnvTimeZone) || strings.Contains(err.Error(), zone) {
			t.Errorf("%q: %v", zone, err)
		}
	}
}

// serveOnce starts Serve on a database and returns once this instance binds its listener, or with Serve's error when it stopped at start.
func serveOnce(t *testing.T, dbURL string, vars map[string]string, opts ...console.Option) (*running, error) {
	t.Helper()
	addr := "127.0.0.1:0"
	extra := map[string]string{console.EnvDatabaseURL: dbURL, console.EnvListen: addr}
	for k, v := range vars {
		extra[k] = v
	}
	cfg, err := console.LoadConfig(env(extra))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	r := &running{cancel: cancel, done: make(chan error, 1), addr: addr}
	bound := make(chan string, 1)
	opts = append(opts, console.WithBoundListener(func(addr string) { bound <- addr }))
	go func() { r.done <- console.Serve(ctx, cfg, opts...) }()
	select {
	case err := <-r.done:
		cancel()
		return nil, err
	case r.addr = <-bound:
		return r, nil
	case <-t.Context().Done():
		cancel()
		t.Fatal("the console neither started nor stopped")
		return nil, t.Context().Err()
	}
}

func storedZone(t *testing.T, dbURL string) (string, string) {
	t.Helper()
	var value json.RawMessage
	var zone, by string
	if err := storetest.Scan(t, dbURL, "SELECT value, updated_by FROM console_settings WHERE key = 'time_zone'", nil,
		&value, &by); err != nil {
		return "", ""
	}
	if err := json.Unmarshal(value, &zone); err != nil {
		t.Fatal(err)
	}
	return zone, by
}

// The console settles its time zone at start, before it listens (deployment.md, "atc-tower serve", step 4).
func TestServeSettlesTheTimeZone(t *testing.T) {
	tokyo := console.WithMachineZone(func() string { return "Asia/Tokyo" })

	t.Run("from the environment", func(t *testing.T) {
		dbURL := storetest.DatabaseURL(t)
		r, err := serveOnce(t, dbURL, map[string]string{console.EnvTimeZone: "Europe/Berlin"}, tokyo)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.stop(t); err != nil {
			t.Fatal(err)
		}
		if zone, by := storedZone(t, dbURL); zone != "Europe/Berlin" || by != store.SystemActor.ID {
			t.Fatalf("stored zone = %q by %q", zone, by)
		}
		// A stored zone wins over the variable, which is only logged as ignored.
		logs := &logBuffer{}
		r, err = serveOnce(t, dbURL, map[string]string{console.EnvTimeZone: "Asia/Tokyo"}, console.WithLogger(testLogger(logs)))
		if err != nil {
			t.Fatal(err)
		}
		if err := r.stop(t); err != nil {
			t.Fatal(err)
		}
		if zone, _ := storedZone(t, dbURL); zone != "Europe/Berlin" || !strings.Contains(logs.String(), "is ignored") {
			t.Fatalf("zone %q, log %s", zone, logs.String())
		}
	})

	t.Run("from the machine on a new install", func(t *testing.T) {
		dbURL := storetest.DatabaseURL(t)
		logs := &logBuffer{}
		r, err := serveOnce(t, dbURL, nil, tokyo, console.WithLogger(testLogger(logs)))
		if err != nil {
			t.Fatal(err)
		}
		if err := r.stop(t); err != nil {
			t.Fatal(err)
		}
		if zone, _ := storedZone(t, dbURL); zone != "Asia/Tokyo" || !strings.Contains(logs.String(), "display zone in Settings") {
			t.Fatalf("zone %q, log %s", zone, logs.String())
		}
	})

	t.Run("unset machine zone falls back to UTC", func(t *testing.T) {
		dbURL := storetest.DatabaseURL(t)
		r, err := serveOnce(t, dbURL, nil, console.WithMachineZone(func() string { return "Local" }))
		if err != nil {
			t.Fatal(err)
		}
		if err := r.stop(t); err != nil {
			t.Fatal(err)
		}
		if zone, _ := storedZone(t, dbURL); zone != "UTC" {
			t.Fatalf("zone %q", zone)
		}
	})

	// An upgraded database: daily rollups from a release before phase A, which counted days in America/New_York,
	// and no zone stored. The console starts, stores that zone and logs it; the machine's zone is not used.
	t.Run("an upgraded database keeps the zone its days were counted in", func(t *testing.T) {
		dbURL := storetest.DatabaseURL(t)
		st, err := store.Open(t.Context(), dbURL)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		st.Close()
		storetest.Exec(t, dbURL, `INSERT INTO usage_daily (machine_id, provider, day, model, source, updated_at)
			VALUES ('m', 'claude', '2026-12-01', 'opus', 'rollup', 1)`)
		logs := &logBuffer{}
		r, err := serveOnce(t, dbURL, nil, tokyo, console.WithLogger(testLogger(logs)))
		if err != nil {
			t.Fatalf("the console did not start: %v", err)
		}
		if err := r.stop(t); err != nil {
			t.Fatal(err)
		}
		zone, by := storedZone(t, dbURL)
		if zone != console.UpgradeTimeZone || by != store.SystemActor.ID || !strings.Contains(logs.String(), "America/New_York") {
			t.Fatalf("stored zone %q by %q, log %s", zone, by, logs.String())
		}
		// The next start reads the stored zone and writes nothing.
		r, err = serveOnce(t, dbURL, nil, tokyo)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.stop(t); err != nil {
			t.Fatal(err)
		}
		var events int
		if err := storetest.Scan(t, dbURL, "SELECT count(*) FROM events WHERE type = 'console.settings_changed'", nil, &events); err != nil || events != 1 {
			t.Fatalf("settings events = %d (%v), want 1", events, err)
		}
	})
}

type settingsAnswer struct {
	Settings struct {
		TimeZone                  string `json:"time_zone"`
		DefaultWorkerCap          int    `json:"default_worker_cap"`
		MemoryFloorBytes          int64  `json:"memory_floor_bytes"`
		NewMachinesRunWorkers     bool   `json:"new_machines_run_workers"`
		CommandWaitNoticeMinutes  int    `json:"command_wait_notice_minutes"`
		DefaultCoordinatorMachine *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"default_coordinator_machine"`
	} `json:"settings"`
	Set      []string       `json:"set"`
	Defaults map[string]any `json:"defaults"`
	Console  map[string]any `json:"console"`
}

func (b *browser) patch(path string, body any) reply {
	b.h.t.Helper()
	return b.send(http.MethodPatch, path, body)
}

func TestSettingsRoutes(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()

	var got settingsAnswer
	r := owner.get("/v1/settings")
	r.json(t, &got)
	if r.StatusCode != http.StatusOK || got.Settings.TimeZone != storetest.TestTimeZone || got.Settings.DefaultWorkerCap != 2 ||
		got.Settings.MemoryFloorBytes != 4<<30 || got.Settings.NewMachinesRunWorkers || got.Settings.DefaultCoordinatorMachine != nil ||
		got.Settings.CommandWaitNoticeMinutes != 10 ||
		!slices.Equal(got.Set, []string{store.SettingTimeZone}) || got.Console["mode"] != console.ModeFleet {
		t.Fatalf("GET = %d %s", r.StatusCode, r.Body)
	}
	for _, k := range []string{"version", "commit", "built"} {
		if v, _ := got.Console[k].(string); v == "" {
			t.Fatalf("console.%s is empty: %v", k, got.Console)
		}
	}
	if _, ok := got.Defaults[store.SettingTimeZone]; ok || got.Defaults[store.SettingDefaultWorkerCap] != float64(2) || got.Defaults[store.SettingCommandWaitNoticeMinutes] != float64(10) {
		t.Fatalf("defaults = %v", got.Defaults)
	}

	// One machine: it is where a coordinator would start, though no setting names it.
	alpha := h.joinMachine("alpha")
	owner.get("/v1/settings").json(t, &got)
	if got.Settings.DefaultCoordinatorMachine == nil || got.Settings.DefaultCoordinatorMachine.ID != alpha.machineID {
		t.Fatalf("the only machine = %+v", got.Settings.DefaultCoordinatorMachine)
	}
	beta := h.joinMachine("beta")

	r = owner.patch("/v1/settings", map[string]any{"default_worker_cap": 4, "memory_floor_bytes": 3 << 30, "default_coordinator_machine": "beta"})
	r.json(t, &got)
	if r.StatusCode != http.StatusOK || got.Settings.DefaultWorkerCap != 4 || got.Settings.MemoryFloorBytes != 3<<30 ||
		got.Settings.DefaultCoordinatorMachine == nil || got.Settings.DefaultCoordinatorMachine.ID != beta.machineID {
		t.Fatalf("PATCH = %d %s", r.StatusCode, r.Body)
	}
	if n := h.countEvents("console.settings_changed"); n != 1 {
		t.Fatalf("events = %d", n)
	}
	// The same again writes nothing; a reset brings the default back.
	owner.patch("/v1/settings", map[string]any{"default_worker_cap": 4})
	if n := h.countEvents("console.settings_changed"); n != 1 {
		t.Fatalf("an unchanged PATCH wrote an event: %d", n)
	}
	owner.patch("/v1/settings", map[string]any{"command_wait_notice_minutes": 0}).json(t, &got)
	if got.Settings.CommandWaitNoticeMinutes != 0 || !slices.Contains(got.Set, store.SettingCommandWaitNoticeMinutes) {
		t.Fatalf("wait notice off = %+v %v", got.Settings, got.Set)
	}
	owner.patch("/v1/settings", map[string]any{"default_worker_cap": nil}).json(t, &got)
	if got.Settings.DefaultWorkerCap != 2 || slices.Contains(got.Set, store.SettingDefaultWorkerCap) {
		t.Fatalf("after reset = %+v %v", got.Settings, got.Set)
	}

	for name, body := range map[string]map[string]any{
		"unknown key":            {"colour": "blue"},
		"cap out of range":       {"default_worker_cap": 101},
		"cap with a fraction":    {"default_worker_cap": 2.5},
		"floor negative":         {"memory_floor_bytes": -1},
		"wait notice over a day": {"command_wait_notice_minutes": 1441},
		"wait notice fraction":   {"command_wait_notice_minutes": 2.5},
		"bool as a string":       {"new_machines_run_workers": "yes"},
		"zone reset":             {"time_zone": nil},
		"zone Local":             {"time_zone": "Local"},
		"zone unknown":           {"time_zone": "Mars/Olympus"},
		"machine unknown":        {"default_coordinator_machine": "gamma"},
	} {
		t.Run(name, func(t *testing.T) {
			r := owner.patch("/v1/settings", body)
			if r.StatusCode != http.StatusBadRequest || r.code() != "invalid" {
				t.Fatalf("= %d %s", r.StatusCode, r.Body)
			}
			for key := range body {
				if key != "colour" && !strings.Contains(string(r.Body), key) {
					t.Errorf("the refusal does not name %s: %s", key, r.Body)
				}
			}
		})
	}

	// The display zone changes freely after usage has been counted.
	if r := owner.patch("/v1/settings", map[string]any{"time_zone": "Europe/Berlin"}); r.StatusCode != http.StatusOK {
		t.Fatalf("zone change = %d %s", r.StatusCode, r.Body)
	}
	if err := h.st.AddUsageMinute(h.ctx(), store.UsageMinute{
		MachineID: alpha.machineID, Provider: store.ProviderClaude, Model: "opus", MinuteAt: h.nowMs() / 60000 * 60000, InputTokens: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.RollupUsageDaily(h.ctx()); err != nil {
		t.Fatal(err)
	}
	r = owner.patch("/v1/settings", map[string]any{"time_zone": "Asia/Tokyo"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("zone after the rollup = %d %s", r.StatusCode, r.Body)
	}
}

func TestWorkerCapRoute(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	alpha := h.joinMachine("alpha")
	put := func(body string) reply {
		return owner.send(http.MethodPut, "/v1/machines/"+alpha.machineID+"/worker-cap", json.RawMessage(body))
	}
	var got struct {
		ID                 string `json:"id"`
		WorkerCap          *int   `json:"worker_cap"`
		EffectiveWorkerCap int    `json:"effective_worker_cap"`
	}
	r := put(`{"worker_cap": 6}`)
	r.json(t, &got)
	if r.StatusCode != http.StatusOK || got.WorkerCap == nil || *got.WorkerCap != 6 || got.EffectiveWorkerCap != 6 {
		t.Fatalf("PUT = %d %s", r.StatusCode, r.Body)
	}
	var machine struct {
		WorkerCap          *int `json:"worker_cap"`
		EffectiveWorkerCap int  `json:"effective_worker_cap"`
	}
	owner.get("/v1/machines/"+alpha.machineID).json(t, &machine)
	if machine.WorkerCap == nil || *machine.WorkerCap != 6 || machine.EffectiveWorkerCap != 6 {
		t.Fatalf("machine view = %+v", machine)
	}
	put(`{"worker_cap": 6}`)
	if n := h.countEvents("machine.worker_cap_changed"); n != 1 {
		t.Fatalf("an unchanged cap wrote an event: %d", n)
	}
	put(`{"worker_cap": null}`).json(t, &got)
	if got.WorkerCap != nil || got.EffectiveWorkerCap != 2 {
		t.Fatalf("back to the default = %+v", got)
	}
	for _, body := range []string{`{}`, `{"worker_cap": 101}`, `{"worker_cap": "3"}`} {
		if r := put(body); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s = %d %s", body, r.StatusCode, r.Body)
		}
	}
	if r := owner.send(http.MethodPut, "/v1/machines/01JE00000000000000000NOPE0/worker-cap", json.RawMessage(`{"worker_cap": 1}`)); r.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown machine = %d %s", r.StatusCode, r.Body)
	}
}

// hookModule records the changes it sees and refuses one cap, to show that its error rolls the change back.
type hookModule struct{ seen []console.SettingsChange }

func (m *hookModule) Register(*console.Routes) error { return nil }

func (m *hookModule) SettingsChanged(_ context.Context, _ *store.Tx, change console.SettingsChange) error {
	m.seen = append(m.seen, change)
	if change.New.DefaultWorkerCap == 13 {
		return errors.New("thirteen is unlucky")
	}
	return nil
}

func TestSettingsHooksRunInTheTransaction(t *testing.T) {
	hook := &hookModule{}
	h := newHarness(t, console.WithModules(hook))
	owner := h.owner()
	if r := owner.patch("/v1/settings", map[string]any{"default_worker_cap": 5}); r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH = %d %s", r.StatusCode, r.Body)
	}
	if len(hook.seen) != 1 || !hook.seen[0].Has(store.SettingDefaultWorkerCap) || hook.seen[0].Old.DefaultWorkerCap != 2 ||
		hook.seen[0].New.DefaultWorkerCap != 5 {
		t.Fatalf("hook saw %+v", hook.seen)
	}
	if r := owner.patch("/v1/settings", map[string]any{"default_worker_cap": 13}); r.StatusCode < 400 {
		t.Fatalf("a hook's refusal was answered %d", r.StatusCode)
	}
	var got settingsAnswer
	owner.get("/v1/settings").json(t, &got)
	if got.Settings.DefaultWorkerCap != 5 {
		t.Fatalf("the refused change stuck: %d", got.Settings.DefaultWorkerCap)
	}
	// A request that changes nothing runs no hook.
	owner.patch("/v1/settings", map[string]any{"default_worker_cap": 5})
	if len(hook.seen) != 2 {
		t.Fatalf("hook calls = %d", len(hook.seen))
	}
}

func TestWorktreeRootOwnerSettings(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	r := owner.patch("/v1/settings", map[string]any{"default_worktree_root": "~/trees"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("set root: %d %s", r.StatusCode, r.Body)
	}
	s, err := h.st.GetSettings(t.Context())
	if err != nil || s.DefaultWorktreeRoot != "~/trees" {
		t.Fatalf("root = %q, %v", s.DefaultWorktreeRoot, err)
	}
	for _, root := range []string{"/", "~/../outside", "/srv//trees"} {
		if r := owner.patch("/v1/settings", map[string]any{"default_worktree_root": root}); r.StatusCode != http.StatusBadRequest {
			t.Fatalf("accepted %q: %d", root, r.StatusCode)
		}
	}
}

// show_project_spend is on by default, in settings and defaults; PATCH turns it off and null back on; a value that is
// not a boolean is refused naming the key (console-api.md, "The Projects list").
func TestShowProjectSpendRoute(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	var got struct {
		Settings map[string]any `json:"settings"`
		Defaults map[string]any `json:"defaults"`
		Set      []string       `json:"set"`
	}
	owner.get("/v1/settings").json(t, &got)
	if got.Settings[store.SettingShowProjectSpend] != true || got.Defaults[store.SettingShowProjectSpend] != true {
		t.Fatalf("default = %v / %v", got.Settings[store.SettingShowProjectSpend], got.Defaults[store.SettingShowProjectSpend])
	}
	r := owner.patch("/v1/settings", map[string]any{store.SettingShowProjectSpend: false})
	r.json(t, &got)
	if r.StatusCode != http.StatusOK || got.Settings[store.SettingShowProjectSpend] != false || !slices.Contains(got.Set, store.SettingShowProjectSpend) {
		t.Fatalf("off = %d %s", r.StatusCode, r.Body)
	}
	owner.patch("/v1/settings", map[string]any{store.SettingShowProjectSpend: nil}).json(t, &got)
	if got.Settings[store.SettingShowProjectSpend] != true || slices.Contains(got.Set, store.SettingShowProjectSpend) {
		t.Fatalf("after reset = %v %v", got.Settings[store.SettingShowProjectSpend], got.Set)
	}
	r = owner.patch("/v1/settings", map[string]any{store.SettingShowProjectSpend: "no"})
	if r.StatusCode != http.StatusBadRequest || r.code() != "invalid" || !strings.Contains(string(r.Body), store.SettingShowProjectSpend) {
		t.Fatalf("a string = %d %s", r.StatusCode, r.Body)
	}
}

// A later hook failure rolls the setting and its settled inbox copies back together.
func TestTurningOffApprovalCopiesRollsBackWithTheSettingsHooks(t *testing.T) {
	h := newHarness(t, console.WithModules(&hookModule{}))
	owner := h.owner()
	if r := owner.patch("/v1/settings", map[string]any{"approvals_in_inbox": true}); r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode)
	}
	p, err := h.st.CreateProject(t.Context(), store.NewProject{Slug: "example", Name: "Example", Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo.git"}}}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := h.st.CreateApproval(t.Context(), store.NewApproval{ProjectID: p.ID, LaunchID: "example-launch", Request: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = h.st.CreateMessage(t.Context(), store.NewMessage{ID: a.ID, Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: 1, Kind: store.MsgInstruction, Body: "Pending launch"})
	if err != nil {
		t.Fatal(err)
	}
	if r := owner.patch("/v1/settings", map[string]any{"approvals_in_inbox": false, "default_worker_cap": 13}); r.StatusCode < 400 {
		t.Fatal("hook failure was ignored")
	}
	settings, err := h.st.GetSettings(t.Context())
	if err != nil || !settings.ApprovalsInInbox {
		t.Fatalf("setting did not roll back: %+v, %v", settings, err)
	}
	message, err := h.st.GetMessage(t.Context(), a.ID)
	if err != nil || message.State != store.MsgAdmitted || message.ReadAt != nil {
		t.Fatalf("copy did not roll back: %+v, %v", message, err)
	}
	if r := owner.patch("/v1/settings", map[string]any{"approvals_in_inbox": false}); r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode)
	}
	message, err = h.st.GetMessage(t.Context(), a.ID)
	if err != nil || message.State != store.MsgReplied || message.ReadAt == nil {
		t.Fatalf("copy not settled at PATCH response: %+v, %v", message, err)
	}
}
