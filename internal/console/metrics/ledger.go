package metrics

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The spend-per-task ledger (proposal 0011, slice E0; metrics.md, "Spend per task"): what each work item cost, in
// attempts, reviews, tokens, the API-equivalent estimate and window points; what each project's coordinator cost per
// task delivered; the messages that woke each coordinator, by class and sender; and how many points of a subscription
// window one estimated dollar takes. It only reads rows the console already keeps, and changes no behaviour.

// Routes of the ledger.
const (
	PathTasks  = "/v1/usage/tasks"
	PathWakes  = "/v1/usage/wakes"
	PathPoints = "/v1/usage/points"
)

// ledgerDefaultRange is the range of a ledger read that names none, and ledgerMaxDays the longest: session_usage,
// which the ledger's counters come from, keeps 30 days (data-model.md, "Retention").
const (
	ledgerDefaultRange = 7 * 24 * time.Hour
	ledgerMaxDays      = 30
)

// The parts a session plays on an item, the outcomes of an item and the classes of a wake.
const (
	PartAttempt = "attempt"
	PartReview  = "review"

	OutcomeDelivered = "delivered"
	OutcomeOpen      = "open"
	OutcomeAbandoned = "abandoned"

	ClassWake    = "wake"
	ClassDigest  = "digest"
	ClassConsole = "console"
)

// LedgerSessionView is one session of an item.
type LedgerSessionView struct {
	LaneID   string `json:"lane_id"`
	Handle   string `json:"handle"`
	Part     string `json:"part"`
	Role     string `json:"role"`
	Kind     string `json:"kind"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
	// EscalatedFrom is the lane of the failed attempt this attempt escalated to a higher tier (coordinators.md,
	// "Escalation"), or nil.
	EscalatedFrom       *string  `json:"escalated_from_lane_id,omitempty"`
	Tier                string   `json:"tier"`
	State               string   `json:"state"`
	WorkState           *string  `json:"work_state"`
	ForLane             *string  `json:"for_lane,omitempty"`
	StartedAt           int64    `json:"started_at"`
	EndedAt             *int64   `json:"ended_at"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	TotalTokens         int64    `json:"total_tokens"`
	CostUSD             *float64 `json:"cost_usd"`
	bySubscription      map[string]float64
}

// WindowPointsView is what an item took of one subscription window, in points of used_pct.
type WindowPointsView struct {
	SubscriptionID string  `json:"subscription_id"`
	Window         string  `json:"window"`
	Points         float64 `json:"points"`
}

// TaskView is one work item of the ledger.
type TaskView struct {
	Project         string              `json:"project"`
	Item            string              `json:"item"`
	Outcome         string              `json:"outcome"`
	Report          *string             `json:"report"`
	Live            bool                `json:"live"`
	Attempts        int                 `json:"attempts"`
	Reviews         int                 `json:"review_rounds"`
	SameTierRetries int                 `json:"same_tier_retries"`
	Escalations     int                 `json:"escalations"`
	Tiers           []string            `json:"tiers"`
	FirstAt         int64               `json:"first_at"`
	LastAt          int64               `json:"last_at"`
	TotalTokens     int64               `json:"total_tokens"`
	CostUSD         *float64            `json:"cost_usd"`
	WindowPoints    []WindowPointsView  `json:"window_points"`
	Sessions        []LedgerSessionView `json:"sessions"`
}

// CoordinatorView is one coordinator lane's use inside the range.
type CoordinatorView struct {
	LaneID      string   `json:"lane_id"`
	Handle      string   `json:"handle"`
	Project     string   `json:"project"`
	Provider    string   `json:"provider"`
	Model       string   `json:"model"`
	Effort      string   `json:"effort"`
	State       string   `json:"state"`
	TotalTokens int64    `json:"total_tokens"`
	CostUSD     *float64 `json:"cost_usd"`
	Wakes       int64    `json:"wakes"`
}

// ProjectLedgerView sums a project's items and coordinators.
type ProjectLedgerView struct {
	Project                       string            `json:"project"`
	Tasks                         int               `json:"tasks"`
	Delivered                     int               `json:"delivered"`
	Attempts                      int               `json:"attempts"`
	ReviewRounds                  int               `json:"review_rounds"`
	SameTierRetries               int               `json:"same_tier_retries"`
	Escalations                   int               `json:"escalations"`
	TaskCostUSD                   *float64          `json:"task_cost_usd"`
	CoordinatorCostUSD            *float64          `json:"coordinator_cost_usd"`
	CoordinatorShare              *float64          `json:"coordinator_share"`
	CostPerDelivered              *float64          `json:"cost_per_delivered"`
	CoordinatorCostPerDelivered   *float64          `json:"coordinator_cost_per_delivered"`
	Wakes                         int64             `json:"wakes"`
	WakesPerDelivered             *float64          `json:"wakes_per_delivered"`
	Coordinators                  []CoordinatorView `json:"coordinators"`
	taskCost, coordinatorCost     float64
	taskPriced, coordinatorPriced bool
}

// WindowRateView is how many points of one subscription window one estimated dollar took in the range.
type WindowRateView struct {
	SubscriptionID   string   `json:"subscription_id"`
	SubscriptionName string   `json:"subscription_name"`
	Provider         string   `json:"provider"`
	Window           string   `json:"window"`
	Periods          int      `json:"periods"`
	Points           float64  `json:"points"`
	CostUSD          float64  `json:"cost_usd"`
	PointsPerUSD     *float64 `json:"points_per_usd"`
}

// WakeSenderView is one sender's messages to a coordinator, of one kind.
type WakeSenderView struct {
	Kind        string `json:"from_kind"`
	ID          string `json:"from_id"`
	Name        string `json:"name"`
	Role        string `json:"role,omitempty"`
	MessageKind string `json:"message_kind"`
	Class       string `json:"class"`
	Count       int64  `json:"count"`
}

// CoordinatorWakesView is one coordinator lane's wakes in the range.
type CoordinatorWakesView struct {
	LaneID  string           `json:"lane_id"`
	Handle  string           `json:"handle"`
	Project string           `json:"project"`
	Total   int64            `json:"total"`
	ByClass map[string]int64 `json:"by_class"`
	Senders []WakeSenderView `json:"senders"`
}

// parseLedgerRange reads a ledger's range: 7 days by default, at most 30.
func parseLedgerRange(q url.Values, now time.Time) (window, error) {
	if q.Get("range") == "" && q.Get("from") == "" {
		q = cloneValues(q)
		q.Set("range", "7d")
	}
	win, err := parseRange(q, now)
	if err != nil {
		return window{}, err
	}
	if win.to-win.from > ledgerMaxDays*dayMs {
		return window{}, protocol.Invalid("the ledger's range is at most %d days: session counters are kept for %d", ledgerMaxDays, ledgerMaxDays)
	}
	return win, nil
}

func cloneValues(q url.Values) url.Values {
	out := url.Values{}
	for k, v := range q {
		out[k] = slices.Clone(v)
	}
	return out
}

// ledgerFilter reads the range and the project of a ledger request.
func (m *Module) ledgerFilter(ctx context.Context, st *store.Store, q url.Values) (store.LedgerFilter, error) {
	win, err := parseLedgerRange(q, m.now())
	if err != nil {
		return store.LedgerFilter{}, err
	}
	f := store.LedgerFilter{From: win.from, To: win.to}
	if slug := q.Get("project"); slug != "" {
		p, err := st.GetProjectBySlug(ctx, slug)
		if err != nil {
			return store.LedgerFilter{}, err
		}
		f.ProjectID = p.ID
	}
	return f, nil
}

func (m *Module) getTasks(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		f, err := m.ledgerFilter(ctx, st, r.URL.Query())
		if err != nil {
			return err
		}
		rows, err := st.LedgerSessions(ctx, f)
		if err != nil {
			return err
		}
		coordinators, err := st.CoordinatorSpendInRange(ctx, f)
		if err != nil {
			return err
		}
		wakes, err := st.CoordinatorWakes(ctx, f)
		if err != nil {
			return err
		}
		rates, err := windowRates(ctx, st, f.From, f.To)
		if err != nil {
			return err
		}
		tasks := buildTasks(rows, rates)
		projects := buildProjects(tasks, coordinators, wakes)
		protocol.WriteJSON(w, http.StatusOK, map[string]any{
			"from": f.From, "to": f.To, "estimate": EstimateLabel, "label": EstimateLabel,
			"projects": projects, "tasks": tasks, "windows": rates,
		})
		return nil
	}
}

func (m *Module) getWakes(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		f, err := m.ledgerFilter(ctx, st, r.URL.Query())
		if err != nil {
			return err
		}
		wakes, err := st.CoordinatorWakes(ctx, f)
		if err != nil {
			return err
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]any{"from": f.From, "to": f.To, "coordinators": buildWakes(wakes)})
		return nil
	}
}

func (m *Module) getPoints(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		win, err := parseLedgerRange(r.URL.Query(), m.now())
		if err != nil {
			return err
		}
		rates, err := windowRates(r.Context(), st, win.from, win.to)
		if err != nil {
			return err
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]any{"from": win.from, "to": win.to, "estimate": EstimateLabel, "windows": rates})
		return nil
	}
}

// itemKey names a work item: its project and its issue.
type itemKey struct{ project, item string }

// reviewsItsIssue is whether a session with no for_lane reviews its own issue rather than attempting it: its role is
// the project's role marked reviews, or, for a reviewer launched as a plain worker, its launch's worktree branch starts
// with review/ or its handle ends in -review (metrics.md, "Items and their sessions").
func reviewsItsIssue(row store.LedgerSession) bool {
	return row.RoleReviews || strings.HasPrefix(derefStr(row.Branch), "review/") || strings.HasSuffix(row.Handle, "-review")
}

// buildTasks groups the ledger's sessions into items. A session with a for_lane is a review of the item of the lane
// it serves (and is dropped when that lane is on no item of the range); a session that reviewsItsIssue is a review of
// its issue's item (and is dropped when that item has no attempt in the range); any other session with an issue is an
// attempt at it. Only an attempt's report decides the item's outcome.
func buildTasks(rows []store.LedgerSession, rates []WindowRateView) []TaskView {
	sessions := map[string]*LedgerSessionView{}
	var order []string
	attemptItem := map[string]itemKey{}
	reviewItem := map[string]itemKey{}
	raw := map[string]store.LedgerSession{}
	for _, row := range rows {
		v, ok := sessions[row.LaneID]
		if !ok {
			v = &LedgerSessionView{
				LaneID: row.LaneID, Handle: row.Handle, Role: row.Role, Kind: row.Kind, Provider: row.Provider,
				Model: derefStr(row.Model), Effort: derefStr(row.Effort), Tier: row.Tier, State: row.State, WorkState: row.WorkState, EscalatedFrom: row.EscalatedFromLaneID,
				ForLane: row.ForLane, StartedAt: cmp.Or(derefInt(row.StartedAt), row.CreatedAt), EndedAt: row.EndedAt,
				bySubscription: map[string]float64{},
			}
			sessions[row.LaneID] = v
			order = append(order, row.LaneID)
			raw[row.LaneID] = row
			issue := derefStr(row.IssueRef)
			switch {
			case row.ForLane != nil || issue == "":
				v.Part = PartReview
			case reviewsItsIssue(row):
				v.Part = PartReview
				reviewItem[row.LaneID] = itemKey{row.Project, issue}
			default:
				v.Part = PartAttempt
				attemptItem[row.LaneID] = itemKey{row.Project, issue}
			}
		}
		v.InputTokens += row.InputTokens
		v.OutputTokens += row.OutputTokens
		v.CacheReadTokens += row.CacheReadTokens
		v.CacheCreationTokens += row.CacheCreationTokens
		v.TotalTokens += row.InputTokens + row.OutputTokens + row.CacheReadTokens + row.CacheCreationTokens
		if row.CostUSD != nil {
			v.CostUSD = addCost(v.CostUSD, row.CostUSD)
			if row.SubscriptionID != nil {
				v.bySubscription[*row.SubscriptionID] += *row.CostUSD
			}
		}
	}
	items := map[itemKey]*TaskView{}
	var keys []itemKey
	itemOf := func(lane string) (*TaskView, bool) {
		key, ok := attemptItem[lane]
		if !ok {
			return nil, false
		}
		t, ok := items[key]
		if !ok {
			t = &TaskView{Project: key.project, Item: key.item, Tiers: []string{}, WindowPoints: []WindowPointsView{}, Sessions: []LedgerSessionView{}}
			items[key] = t
			keys = append(keys, key)
		}
		return t, true
	}
	// Attempts first, so a review finds its item whatever the order of the rows.
	for _, lane := range order {
		if sessions[lane].Part == PartAttempt {
			itemOf(lane)
		}
	}
	reports := map[itemKey]store.LedgerSession{}
	for _, lane := range order {
		v := sessions[lane]
		var t *TaskView
		var key itemKey
		if k, byIssue := reviewItem[lane]; byIssue {
			t, key = items[k], k
		} else {
			target := lane
			if v.Part == PartReview {
				target = derefStr(v.ForLane)
			}
			t, _ = itemOf(target)
			key = attemptItem[target]
		}
		if t == nil {
			continue
		}
		t.Sessions = append(t.Sessions, *v)
		if v.Part == PartAttempt {
			t.Attempts++
			if r := raw[lane]; r.WorkState != nil && r.WorkAt != nil {
				if prev, seen := reports[key]; !seen || *r.WorkAt > derefInt(prev.WorkAt) {
					reports[key] = r
				}
			}
		} else {
			t.Reviews++
		}
		if v.State != store.StateEnded {
			t.Live = true
		}
		t.TotalTokens += v.TotalTokens
		if v.CostUSD != nil {
			t.CostUSD = addCost(t.CostUSD, v.CostUSD)
		}
		if t.FirstAt == 0 || v.StartedAt < t.FirstAt {
			t.FirstAt = v.StartedAt
		}
		last := cmp.Or(derefInt(v.EndedAt), v.StartedAt)
		if v.EndedAt == nil {
			last = max(last, v.StartedAt)
		}
		t.LastAt = max(t.LastAt, last)
	}
	out := make([]TaskView, 0, len(keys))
	for _, key := range keys {
		t := items[key]
		seen := map[string]int{}
		for _, s := range t.Sessions {
			if s.Part != PartAttempt {
				continue
			}
			switch {
			case s.EscalatedFrom != nil:
				// A launch with escalates, which the console let through only at a higher tier.
				t.Escalations++
			case seen[s.Tier] > 0:
				// A later attempt at a tier the item already ran at, without escalates: a same-tier retry.
				t.SameTierRetries++
			}
			if seen[s.Tier] == 0 {
				t.Tiers = append(t.Tiers, s.Tier)
			}
			seen[s.Tier]++
		}
		if r, ok := reports[key]; ok {
			t.Report = r.WorkState
		}
		switch {
		case t.Report != nil && (*t.Report == protocol.WorkDone || *t.Report == protocol.WorkInReview):
			t.Outcome = OutcomeDelivered
		case t.Live:
			t.Outcome = OutcomeOpen
		default:
			t.Outcome = OutcomeAbandoned
		}
		t.WindowPoints = itemPoints(t.Sessions, rates)
		out = append(out, *t)
	}
	slices.SortStableFunc(out, func(a, b TaskView) int { return cmp.Compare(b.LastAt, a.LastAt) })
	return out
}

// itemPoints converts an item's estimate per subscription into points of each window whose rate is known.
func itemPoints(sessions []LedgerSessionView, rates []WindowRateView) []WindowPointsView {
	bySub := map[string]float64{}
	for _, s := range sessions {
		for sub, cost := range s.bySubscription {
			bySub[sub] += cost
		}
	}
	out := []WindowPointsView{}
	for _, rate := range rates {
		cost, ok := bySub[rate.SubscriptionID]
		if !ok || rate.PointsPerUSD == nil {
			continue
		}
		out = append(out, WindowPointsView{SubscriptionID: rate.SubscriptionID, Window: rate.Window, Points: round2(cost * *rate.PointsPerUSD)})
	}
	return out
}

// buildProjects sums items and coordinators per project.
func buildProjects(tasks []TaskView, coordinators []store.CoordinatorSpend, wakes []store.CoordinatorWake) []ProjectLedgerView {
	byProject := map[string]*ProjectLedgerView{}
	var order []string
	get := func(slug string) *ProjectLedgerView {
		p, ok := byProject[slug]
		if !ok {
			p = &ProjectLedgerView{Project: slug, Coordinators: []CoordinatorView{}}
			byProject[slug] = p
			order = append(order, slug)
		}
		return p
	}
	for _, t := range tasks {
		p := get(t.Project)
		p.Tasks++
		if t.Outcome == OutcomeDelivered {
			p.Delivered++
		}
		p.Attempts += t.Attempts
		p.ReviewRounds += t.Reviews
		p.SameTierRetries += t.SameTierRetries
		p.Escalations += t.Escalations
		if t.CostUSD != nil {
			p.taskCost += *t.CostUSD
			p.taskPriced = true
		}
	}
	wakesByLane := map[string]int64{}
	for _, w := range wakes {
		wakesByLane[w.LaneID] += w.Count
	}
	for _, c := range coordinators {
		p := get(c.Project)
		v := CoordinatorView{
			LaneID: c.LaneID, Handle: c.Handle, Project: c.Project, Provider: c.Provider, Model: derefStr(c.Model),
			Effort: derefStr(c.Effort), State: c.State, CostUSD: c.CostUSD, Wakes: wakesByLane[c.LaneID],
			TotalTokens: c.InputTokens + c.OutputTokens + c.CacheReadTokens + c.CacheCreationTokens,
		}
		p.Coordinators = append(p.Coordinators, v)
		p.Wakes += v.Wakes
		if c.CostUSD != nil {
			p.coordinatorCost += *c.CostUSD
			p.coordinatorPriced = true
		}
	}
	out := make([]ProjectLedgerView, 0, len(order))
	for _, slug := range order {
		p := byProject[slug]
		if p.taskPriced {
			p.TaskCostUSD = ptr(round6(p.taskCost))
		}
		if p.coordinatorPriced {
			p.CoordinatorCostUSD = ptr(round6(p.coordinatorCost))
		}
		if total := p.taskCost + p.coordinatorCost; (p.taskPriced || p.coordinatorPriced) && total > 0 {
			p.CoordinatorShare = ptr(round4(p.coordinatorCost / total))
		}
		if p.Delivered > 0 {
			n := float64(p.Delivered)
			if p.taskPriced || p.coordinatorPriced {
				p.CostPerDelivered = ptr(round6((p.taskCost + p.coordinatorCost) / n))
			}
			if p.coordinatorPriced {
				p.CoordinatorCostPerDelivered = ptr(round6(p.coordinatorCost / n))
			}
			p.WakesPerDelivered = ptr(round2(float64(p.Wakes) / n))
		}
		out = append(out, *p)
	}
	slices.SortStableFunc(out, func(a, b ProjectLedgerView) int { return cmp.Compare(a.Project, b.Project) })
	return out
}

// WakeClass is the class of a message admitted to a coordinator, by the rules the quiet coordinator will apply
// (proposal 0011, "The quiet coordinator"), from what a stored message says of itself: the owner's messages wake; a
// session's notice is digest, its instruction or answer (a request, a report, a verdict) wakes; a notice of the
// console wakes when it asks for a reply (notice_kind acknowledgement, the idle-worker warning) or carries an owner
// request, and is "console" otherwise (input_waiting asks for no reply), since no stored field tells its kind until
// slice E2 records one.
func WakeClass(fromKind, kind, noticeKind string, request bool) string {
	switch fromKind {
	case store.FromOwner:
		return ClassWake
	case store.FromSession:
		if kind == store.MsgNotice {
			return ClassDigest
		}
		return ClassWake
	}
	if noticeKind == store.NoticeAcknowledgement || request {
		return ClassWake
	}
	return ClassConsole
}

// buildWakes groups the wakes by coordinator, with each sender's messages classed.
func buildWakes(rows []store.CoordinatorWake) []CoordinatorWakesView {
	byLane := map[string]*CoordinatorWakesView{}
	var order []string
	for _, w := range rows {
		v, ok := byLane[w.LaneID]
		if !ok {
			v = &CoordinatorWakesView{LaneID: w.LaneID, Handle: w.Handle, Project: w.Project,
				ByClass: map[string]int64{ClassWake: 0, ClassDigest: 0, ClassConsole: 0}, Senders: []WakeSenderView{}}
			byLane[w.LaneID] = v
			order = append(order, w.LaneID)
		}
		class := WakeClass(w.FromKind, w.Kind, w.NoticeKind, w.Request)
		v.Total += w.Count
		v.ByClass[class] += w.Count
		name := w.FromID
		switch {
		case w.FromKind == store.FromOwner:
			name = "owner"
		case w.FromKind == store.FromSystem:
			name = "the console"
		case w.SenderHandle != nil:
			name = *w.SenderHandle
		}
		sender := WakeSenderView{Kind: w.FromKind, ID: w.FromID, Name: name, Role: derefStr(w.SenderRole), MessageKind: w.Kind, Class: class, Count: w.Count}
		if i := slices.IndexFunc(v.Senders, func(s WakeSenderView) bool {
			return s.Kind == sender.Kind && s.ID == sender.ID && s.MessageKind == sender.MessageKind && s.Class == sender.Class
		}); i >= 0 {
			v.Senders[i].Count += w.Count
		} else {
			v.Senders = append(v.Senders, sender)
		}
	}
	out := make([]CoordinatorWakesView, 0, len(order))
	for _, lane := range order {
		v := byLane[lane]
		slices.SortStableFunc(v.Senders, func(a, b WakeSenderView) int { return cmp.Compare(b.Count, a.Count) })
		out = append(out, *v)
	}
	return out
}

// windowRates measures each attributed subscription window's points per estimated dollar in the range: in each reset
// period with two readings or more, the rise from its lowest to its highest reading, against the subscription's
// estimate in the UTC slots from its first reading to its last.
func windowRates(ctx context.Context, st *store.Store, from, to int64) ([]WindowRateView, error) {
	latest, err := st.LatestProviderWindows(ctx)
	if err != nil {
		return nil, err
	}
	type pair struct{ provider, window string }
	var pairs []pair
	for _, w := range latest {
		p := pair{w.Provider, w.WindowName}
		if w.SubscriptionID != nil && !slices.Contains(pairs, p) {
			pairs = append(pairs, p)
		}
	}
	if len(pairs) == 0 {
		return []WindowRateView{}, nil
	}
	subs, err := st.ListSubscriptions(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, s := range subs {
		names[s.ID] = s.Name
	}
	slots, err := st.SubscriptionSlotSpend(ctx, from, to)
	if err != nil {
		return nil, err
	}
	spend := map[string][]store.SlotSpend{}
	for _, s := range slots {
		spend[s.SubscriptionID] = append(spend[s.SubscriptionID], s)
	}
	out := []WindowRateView{}
	for _, p := range pairs {
		periods, err := st.WindowPeriods(ctx, p.provider, p.window, from, to)
		if err != nil {
			return nil, err
		}
		bySub := map[string]*WindowRateView{}
		var order []string
		for _, period := range periods {
			if period.Readings < 2 {
				continue
			}
			v, ok := bySub[period.SubscriptionID]
			if !ok {
				v = &WindowRateView{SubscriptionID: period.SubscriptionID, SubscriptionName: names[period.SubscriptionID], Provider: p.provider, Window: p.window}
				bySub[period.SubscriptionID] = v
				order = append(order, period.SubscriptionID)
			}
			v.Periods++
			v.Points += period.MaxUsedPct - period.MinUsedPct
			v.CostUSD += slotSpend(spend[period.SubscriptionID], period.FirstAt, period.LastAt)
		}
		for _, sub := range order {
			v := bySub[sub]
			v.Points, v.CostUSD = round2(v.Points), round6(v.CostUSD)
			if v.CostUSD > 0 {
				v.PointsPerUSD = ptr(round4(v.Points / v.CostUSD))
			}
			out = append(out, *v)
		}
	}
	return out, nil
}

// slotSpend sums the estimate of the slots that start inside [from, to], with the slot that holds from included.
func slotSpend(slots []store.SlotSpend, from, to int64) float64 {
	first := from - from%900000
	var sum float64
	for _, s := range slots {
		if s.SlotAt >= first && s.SlotAt <= to && s.CostUSD != nil {
			sum += *s.CostUSD
		}
	}
	return sum
}

func ptr[T any](v T) *T { return &v }

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func derefInt(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func round2(v float64) float64 { return roundTo(v, 100) }
func round4(v float64) float64 { return roundTo(v, 10000) }
func round6(v float64) float64 { return roundTo(v, 1000000) }

func roundTo(v, scale float64) float64 {
	if v < 0 {
		return -roundTo(-v, scale)
	}
	return float64(int64(v*scale+0.5)) / scale
}
