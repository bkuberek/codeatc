package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/demo/actor"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// owner is the login the demo's owner signs in as.
const ownerLogin = "owner"

// checkoutPath is where a machine holds a repository's checkout.
func checkoutPath(h *host, repo string) string { return filepath.Join(h.home, "src", repo) }

// folderPath is where a machine holds a project folder.
func folderPath(h *host, project, folder string) string {
	return filepath.Join(h.home, "notes", project+"-"+folder)
}

// seedDisk writes every checkout and folder of the scenario into the machines' homes (demo.md, "Checkouts"): a git
// repository with the repository's files and the project's tracker, committed on main.
func seedDisk(ctx context.Context, root string, f *fleet, gitBin string, now time.Time) error {
	for _, p := range Projects {
		for i, repo := range p.Repos {
			// The checkouts' origin is a bare repository in the demo's directory, so that a fetch never leaves it.
			origin := filepath.Join(root, "remotes", repo.Slug+".git")
			if err := gitRun(ctx, gitBin, "", now, "init", "-q", "--bare", "-b", "main", origin); err != nil {
				return err
			}
			for _, name := range repo.Machines {
				h := f.byName(name)
				if h == nil {
					continue
				}
				dir := checkoutPath(h, repo.Slug)
				files := map[string]string{}
				for path, content := range repo.Files {
					files[path] = content
				}
				if i == 0 {
					for path, content := range trackerFiles(p, now) {
						files[path] = content
					}
				}
				if err := writeTree(dir, files); err != nil {
					return err
				}
				if err := gitInit(ctx, gitBin, dir, origin, repo.URL, now); err != nil {
					return fmt.Errorf("the checkout of %s on %s: %w", repo.Slug, name, err)
				}
				if p.Slug == "quill" {
					if err := seedLedger(ctx, gitBin, dir, now); err != nil {
						return err
					}
				}
			}
		}
		for _, folder := range p.Folders {
			for _, name := range folder.Machines {
				if h := f.byName(name); h != nil {
					if err := writeTree(folderPath(h, p.Slug, folder.Slug), folder.Files); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func writeTree(dir string, files map[string]string) error {
	for path, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return os.MkdirAll(dir, 0o755)
}

// gitInit makes a repository of a directory with one commit and a local origin, with no configuration of the
// host's. The first checkout of a repository pushes its commit to the origin, and the others take it from there. A
// second remote, upstream, names the repository's URL and is never fetched, so the checkout reads ready.
func gitInit(ctx context.Context, gitBin, dir, origin, repoURL string, now time.Time) error {
	steps := [][]string{{"init", "-q", "-b", "main"}, {"remote", "add", "origin", origin}, {"remote", "add", "upstream", repoURL}}
	if gitRun(ctx, gitBin, "", now, "--git-dir", origin, "rev-parse", "--verify", "-q", "refs/heads/main") == nil {
		steps = append(steps, []string{"fetch", "-q", "origin", "main"}, []string{"reset", "-q", "--hard", "origin/main"})
	} else {
		steps = append(steps, []string{"add", "-A"}, []string{"commit", "-q", "-m", "Initial import"}, []string{"push", "-q", "origin", "main"})
	}
	steps = append(steps, []string{"branch", "-q", "--set-upstream-to=origin/main", "main"})
	for _, args := range steps {
		if err := gitRun(ctx, gitBin, dir, now, args...); err != nil {
			return err
		}
	}
	return nil
}

// gitRun runs git in dir with no configuration of the host's and the file protocol only.
func gitRun(ctx context.Context, gitBin, dir string, now time.Time, args ...string) error {
	date := now.AddDate(0, 0, -3).Format(time.RFC3339)
	cmd := exec.CommandContext(ctx, gitBin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ALLOW_PROTOCOL=file",
		"GIT_AUTHOR_NAME=Demo Owner", "GIT_AUTHOR_EMAIL=owner@example.com", "GIT_COMMITTER_NAME=Demo Owner",
		"GIT_COMMITTER_EMAIL=owner@example.com", "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// trackerFiles are the files of a project's tracker in its home repository: Beads-shaped issues, or task files.
func trackerFiles(p Project, now time.Time) map[string]string {
	files := map[string]string{}
	switch p.Tracker {
	case "beads":
		var issues []map[string]any
		for _, it := range p.Items {
			created := now.AddDate(0, 0, -it.Age).Add(-3 * time.Hour)
			issue := map[string]any{
				"id": it.ID, "title": it.Title, "status": it.State, "priority": it.Priority, "issue_type": it.Type,
				"labels": it.Labels, "assignee": it.Assignee, "description": it.Body,
				"created_at": created.UTC().Format(time.RFC3339), "updated_at": now.Add(-time.Duration(it.Age+1) * time.Hour).UTC().Format(time.RFC3339),
			}
			if it.Body == "" {
				issue["description"] = it.Title + "."
			}
			if it.State == "closed" {
				issue["closed_at"] = now.AddDate(0, 0, -it.Closed).UTC().Format(time.RFC3339)
				issue["close_reason"] = "merged"
			}
			var deps []map[string]any
			for _, b := range it.BlockedBy {
				deps = append(deps, map[string]any{"issue_id": it.ID, "depends_on_id": b, "type": "blocks"})
			}
			if deps != nil {
				issue["dependencies"] = deps
			}
			issues = append(issues, issue)
		}
		raw, _ := json.MarshalIndent(issues, "", "  ")
		files[actor.IssuesFile] = string(raw) + "\n"
	case "files":
		if p.Slug == "quill" {
			return map[string]string{p.TrackerRef: quillLedger("HEAD")}
		}
		dir := strings.TrimSuffix(p.TrackerRef, "/*.md")
		for _, it := range p.Items {
			var b strings.Builder
			b.WriteString("---\nstatus: " + it.State + "\n")
			if it.Assignee != "" {
				b.WriteString("owner: " + it.Assignee + "\n")
			}
			if len(it.BlockedBy) > 0 {
				b.WriteString("depends_on: " + strings.Join(it.BlockedBy, ", ") + "\n")
			}
			b.WriteString("---\n\n# " + it.Title + "\n\n")
			body := it.Body
			if body == "" {
				body = "Part of the " + p.Name + " roadmap."
			}
			b.WriteString(body + "\n\n## Acceptance\n\n")
			done := it.State == "done"
			for i, check := range []string{"Implemented behind the existing API", "Tests cover the new paths", "Docs updated"} {
				mark := " "
				if done || (it.State == "in_progress" && i == 0) {
					mark = "x"
				}
				b.WriteString("- [" + mark + "] " + check + "\n")
			}
			files[dir+"/"+it.ID+".md"] = b.String()
		}
	}
	return files
}

// seedConfig writes the scenario's settings, projects, repositories, checkouts, folders and roles into the store,
// as the owner would in Settings (demo.md, "Seed"). The machines have joined.
func seedConfig(ctx context.Context, st *store.Store, f *fleet, d *director, zone string, now time.Time) error {
	if err := st.SetSetting(ctx, store.SettingTimeZone, zone, ownerLogin); err != nil {
		return fmt.Errorf("time zone: %w", err)
	}
	if err := st.SetSetting(ctx, store.SettingDefaultCoordinatorMachine, f.byName(ConsoleMachine).id, ownerLogin); err != nil {
		return fmt.Errorf("coordinator machine: %w", err)
	}
	for _, h := range f.hosts {
		if err := st.SetAllowWorkers(ctx, h.id, h.m.Workers, ownerLogin); err != nil {
			return err
		}
		capacity := h.m.Cap
		if _, err := st.SetWorkerCap(ctx, h.id, &capacity, ownerLogin); err != nil {
			return err
		}
		created := now.AddDate(0, 0, -h.m.Created).UnixMilli()
		if err := st.RawExec(ctx, "UPDATE machines SET created_at = $1 WHERE id = $2", created, h.id); err != nil {
			return err
		}
	}
	for _, p := range Projects {
		np := store.NewProject{
			Slug: p.Slug, Name: p.Name, Color: p.Color, Autonomy: p.Autonomy,
			MergePolicy:         store.MergeCoordinatorAfterReview,
			CoordinatorProvider: p.CoordinatorProvider, CoordinatorMachineID: f.byName(p.CoordinatorMachine).id,
			CoordinatorModel: map[string]string{"claude": "opus", "codex": "gpt-5.5"}[p.CoordinatorProvider],
			MaxWorkers:       ptr(6), LaunchesPerHour: ptr(0),
		}
		if p.Tracker != "none" {
			np.TrackerKind, np.TrackerRef = p.Tracker, p.TrackerRef
		}
		if p.Economy != "" {
			np.Economy = json.RawMessage(p.Economy)
		}
		if p.Slug == "quill" {
			np.TrackerConfig = json.RawMessage(`{"layout":"table"}`)
		}
		for _, r := range p.Repos {
			np.Repositories = append(np.Repositories, store.NewRepository{Slug: r.Slug, Name: r.Name, RepoURL: r.URL, DefaultBranch: "main"})
		}
		project, err := st.CreateProject(ctx, np, ownerLogin)
		if err != nil {
			return fmt.Errorf("project %s: %w", p.Slug, err)
		}
		d.addProject(project.ID, p.Slug)
		repos, err := st.ListRepositories(ctx, project.ID)
		if err != nil {
			return err
		}
		home := ""
		for _, r := range repos {
			for _, sr := range p.Repos {
				if sr.Slug != r.Slug {
					continue
				}
				if home == "" {
					home = r.ID
				}
				for _, name := range sr.Machines {
					if err := st.SetRepositoryCheckout(ctx, r.ID, f.byName(name).id, checkoutPath(f.byName(name), r.Slug), ownerLogin); err != nil {
						return fmt.Errorf("checkout of %s on %s: %w", r.Slug, name, err)
					}
				}
			}
		}
		folders := map[string]string{}
		for _, folder := range p.Folders {
			paths := map[string]string{}
			for _, name := range folder.Machines {
				paths[f.byName(name).id] = folderPath(f.byName(name), p.Slug, folder.Slug)
			}
			made, err := st.CreateFolder(ctx, project.ID, store.NewFolder{
				Slug: folder.Slug, Name: folder.Name, Purpose: folder.Purpose, Description: folder.Description,
				Access: folder.Access, Attach: protocol.AttachAlways, Paths: paths,
			}, ownerLogin)
			if err != nil {
				return fmt.Errorf("folder %s: %w", folder.Slug, err)
			}
			folders[folder.Slug] = made.ID
		}
		for _, role := range p.Roles {
			nr := store.NewRole{
				Slug: role.Slug, Name: role.Name, Description: role.Description, Lifecycle: role.Lifecycle,
				HomeKind: protocol.HomeRepository, HomeID: home, Mode: protocol.ModeWorktree, Provider: role.Provider,
				MaxSessions: 2, Reviews: role.Reviews, CoordinatorChooses: role.CoordinatorChooses,
				Instructions: "Follow the project's brief. Report what you find with atc_progress and message the coordinator when done.",
			}
			if role.Machine != "" {
				nr.MachineID = f.byName(role.Machine).id
			}
			if role.Lifecycle == protocol.LifecycleStanding {
				nr.Mode = protocol.ModeCheckout
			}
			if _, err := st.CreateRole(ctx, project.ID, nr, ownerLogin); err != nil {
				return fmt.Errorf("role %s of %s: %w", role.Slug, p.Slug, err)
			}
		}
		for _, s := range p.Streams {
			ns := store.NewStream{Slug: s.Slug, Name: s.Name, ScopeKind: protocol.StreamScopeLabel, ScopeRef: s.Label, Paths: s.Paths,
				MaxWorkers: ptr(s.MaxWorkers), Lead: protocol.StreamLeadNone}
			if _, err := st.CreateStream(ctx, project.ID, ns, store.OwnerActor(ownerLogin)); err != nil {
				return fmt.Errorf("stream %s of %s: %w", s.Slug, p.Slug, err)
			}
		}
	}
	return nil
}

func ptr[T any](v T) *T { return &v }

// seedHistory writes 30 days of usage, the provider windows and a day of resource samples (demo.md, "History"):
// minute rows an hour apart, which the daily rollup then sums into its tables as it does every night, so every chart
// and stats panel reads what the console itself made of them. A fixed seed makes the same history every time.
func seedHistory(ctx context.Context, st *store.Store, f *fleet, seed uint64, now time.Time) error {
	rng := rand.New(rand.NewPCG(seed, 0x617463))
	type mix struct {
		provider, model, project string
		weight                   float64
	}
	// A machine works on each project it holds a checkout of, once however many of the project's repositories it holds,
	// so that no two rows share a key.
	mixes := map[string][]mix{}
	held := map[[2]string]bool{}
	for _, p := range Projects {
		for _, r := range p.Repos {
			for _, name := range r.Machines {
				if held[[2]string{name, p.Slug}] {
					continue
				}
				held[[2]string{name, p.Slug}] = true
				mixes[name] = append(mixes[name],
					mix{protocol.ProviderClaude, "claude-sonnet-5-5", p.Slug, 1.0},
					mix{protocol.ProviderClaude, "claude-opus-5-5", p.Slug, 0.35},
					mix{protocol.ProviderCodex, "gpt-5.5", p.Slug, 0.8})
			}
		}
	}
	start := now.Truncate(time.Hour).AddDate(0, 0, -30)
	var rows []store.UsageMinute
	for _, h := range f.hosts {
		created := now.AddDate(0, 0, -h.m.Created)
		for at := start; at.Before(now.Add(-time.Hour)); at = at.Add(time.Hour) {
			if at.Before(created) {
				continue
			}
			activity := hourActivity(at, rng)
			if activity < 0.05 {
				continue
			}
			for _, m := range mixes[h.m.Name] {
				scale := activity * m.weight * (0.5 + rng.Float64()) * float64(h.m.Cores) / 16
				if scale < 0.15 {
					continue
				}
				u := minuteUsage(m.provider, scale)
				// Within its hour, so that the hours of one four-hour session never share a minute.
				minute := at.Add(time.Duration(rng.IntN(55))*time.Minute).UnixMilli() / 60_000 * 60_000
				project := m.project
				psid := fmt.Sprintf("hist-%s-%s-%d", h.m.Name, m.project, at.Unix()/(4*3600))
				cost := u.cost
				detail, _ := json.Marshal(map[string]any{"lines_added": u.output / 40, "lines_removed": u.output / 120, "commits": int(scale), "pull_requests": int(scale / 3)})
				rows = append(rows, store.UsageMinute{
					MachineID: h.id, Provider: m.provider, ProviderSessionID: psid, Model: m.model, MinuteAt: minute,
					ProjectID: &project, InputTokens: u.input, OutputTokens: u.output, CacheReadTokens: u.cacheRead,
					CacheCreationTokens: u.cacheCreation, CostUSD: &cost, ActiveMs: int64(scale * 600_000),
					RequestCount: int(scale*40) + 1, Detail: detail,
				})
			}
		}
	}
	// Many rows to a statement: one upsert a row takes minutes under the race detector.
	if err := st.SeedUsageMinutes(ctx, rows); err != nil {
		return fmt.Errorf("usage history: %w", err)
	}
	if _, err := st.RollupUsageDaily(ctx); err != nil {
		return fmt.Errorf("the daily rollup: %w", err)
	}
	for _, h := range f.hosts {
		for i, w := range []struct {
			provider, name string
			minutes        int
			used           float64
		}{
			{protocol.ProviderClaude, "five_hour", 300, 22 + 9*float64(len(h.m.Name)%5)},
			{protocol.ProviderClaude, "weekly", 10080, 31 + 4*float64(len(h.m.Name)%4)},
			{protocol.ProviderCodex, "five_hour", 300, 12 + 7*float64(len(h.m.Name)%3)},
			{protocol.ProviderCodex, "weekly", 10080, 18 + 6*float64(len(h.m.Name)%4)},
		} {
			source := "statusline"
			if w.provider == protocol.ProviderCodex {
				source = "codex_token_count"
			}
			resets := now.Add(time.Duration(w.minutes/3+i*17) * time.Minute).UnixMilli()
			if _, err := st.RecordProviderWindow(ctx, store.ProviderWindow{
				Provider: w.provider, WindowName: w.name, ObservedAt: now.Add(-time.Minute).UnixMilli(), MachineID: h.id,
				UsedPct: w.used, ResetsAt: &resets, WindowMinutes: &w.minutes, Source: source,
			}); err != nil {
				return fmt.Errorf("provider windows: %w", err)
			}
		}
		// A day of the machine's measures, a minute apart.
		for at := now.Add(-24 * time.Hour); at.Before(now.Add(-time.Minute)); at = at.Add(time.Minute) {
			working := int(math.Round(3 * hourActivity(at, nil)))
			s := sampleAt(h.m, h.home, at, h.boot, working)
			r := s.Readings
			st.SeedResourceSample(h.id, at.UnixMilli(), store.ResourceSample{
				Cores: s.Cores, MemoryTotalBytes: s.Load.MemoryTotalBytes, Load1: s.Load.Load1, Load5: s.Load.Load5,
				Load15: s.Load.Load15, Load1Max: s.Load.Load1 * 1.1, MemoryAvailableBytes: s.Load.MemoryAvailableBytes,
				MemoryAvailableMinBytes: s.Load.MemoryAvailableBytes * 95 / 100, MemoryPressure: s.Load.MemoryPressure,
				SessionsRunningMax: working + 1,
				CPUUsedPct:         copied(r.CPUUsedPct), CPUUsedPctMax: scaled(r.CPUUsedPct, 1.15, 100),
				SwapTotalBytes: copied(r.SwapTotalBytes), SwapUsedBytes: copied(r.SwapUsedBytes),
				CPUPressureSomeAvg60Max: copied(r.CPUPressureSomeAvg60), MemoryPressureSomeAvg60Max: copied(r.MemoryPressureSomeAvg60),
				IOPressureSomeAvg60Max: copied(r.IOPressureSomeAvg60),
			})
		}
	}
	return nil
}

// copied is a fresh pointer to the same value, nil for nil.
func copied[T any](p *T) *T {
	if p == nil {
		return nil
	}
	return new(*p)
}

// scaled is a fresh pointer to a value times a factor, at most limit.
func scaled(p *float64, factor, limit float64) *float64 {
	if p == nil {
		return nil
	}
	return new(min(limit, *p*factor))
}

// hourActivity is how busy the fleet is at a time, from 0 to about 1: weekdays more than weekends, the working day
// more than the night, with a little noise when rng is given.
func hourActivity(at time.Time, rng *rand.Rand) float64 {
	hour := float64(at.UTC().Hour()) + float64(at.UTC().Minute())/60
	day := 0.35 + 0.65*math.Max(0, math.Sin((hour-6)/16*math.Pi))
	if wd := at.UTC().Weekday(); wd == time.Saturday || wd == time.Sunday {
		day *= 0.35
	}
	// The fleet grew: the last weeks are busier than the first.
	growth := 0.7 + 0.3*math.Min(1, math.Max(0, 1-time.Since(at).Hours()/(30*24)))
	noise := 1.0
	if rng != nil {
		noise = 0.75 + 0.5*rng.Float64()
	}
	return day * growth * noise
}

// hourUsage is one history row's tokens and cost.
type hourUsage struct {
	input, output, cacheRead, cacheCreation int64
	cost                                    float64
}

func minuteUsage(provider string, scale float64) hourUsage {
	if provider == protocol.ProviderCodex {
		u := hourUsage{input: int64(scale * 210_000), output: int64(scale * 48_000), cacheRead: int64(scale * 1_900_000)}
		u.cost = float64(u.input)*1.25e-6 + float64(u.output)*10e-6 + float64(u.cacheRead)*0.125e-6
		return u
	}
	u := hourUsage{input: int64(scale * 38_000), output: int64(scale * 61_000), cacheRead: int64(scale * 2_900_000), cacheCreation: int64(scale * 140_000)}
	u.cost = float64(u.input)*3e-6 + float64(u.output)*15e-6 + float64(u.cacheRead)*0.3e-6 + float64(u.cacheCreation)*3.75e-6
	return u
}

// sortedHosts orders hosts by name, for a stable order of launches and logs.
func sortedHosts(f *fleet) []*host {
	hosts := append([]*host(nil), f.hosts...)
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].m.Name < hosts[j].m.Name })
	return hosts
}
