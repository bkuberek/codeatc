package coordinators

import (
	"context"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// ProjectSummary is the opt-in, minute-cached read for the Projects cards.
type ProjectSummary struct {
	Work     *store.ProjectWork        `json:"work"`
	Sessions ProjectSessionSummary     `json:"sessions"`
	Waiting  store.ProjectWaitingCount `json:"waiting"`
	Spend    ProjectSpendSummary       `json:"spend"`
}

type ProjectSessionSummary struct {
	Total       int                       `json:"total"`
	ByRole      map[string]int            `json:"by_role"`
	ByState     map[string]int            `json:"by_state"`
	ByRoleState map[string]map[string]int `json:"by_role_state"`
}

type ProjectSpendDay struct {
	Day        string              `json:"day"`
	ByProvider map[string]*float64 `json:"by_provider"`
}

type ProjectSpendSummary struct {
	TodayUSD *float64          `json:"today_usd"`
	WeekUSD  *float64          `json:"week_usd"`
	Days     []ProjectSpendDay `json:"days"`
}

type projectSummaryCache struct {
	mu   sync.Mutex
	at   time.Time
	zone string
	rev  int64
	rows map[string]*ProjectSummary
}

func (m *Module) projectSummaries(ctx context.Context, projects []store.Project) (map[string]*ProjectSummary, error) {
	c := &m.summaryCache
	c.mu.Lock()
	defer c.mu.Unlock()
	settings, err := m.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	rev, err := m.st.LatestEventRev(ctx)
	if err != nil {
		return nil, err
	}
	now := m.now()
	complete := c.rows != nil
	for _, p := range projects {
		if c.rows[p.ID] == nil {
			complete = false
		}
	}
	if complete && c.rev == rev && c.zone == settings.TimeZone && now.Sub(c.at) >= 0 && now.Sub(c.at) < time.Minute {
		return c.rows, nil
	}
	rows := make(map[string]*ProjectSummary, len(projects))
	for _, p := range projects {
		rows[p.ID] = &ProjectSummary{Sessions: ProjectSessionSummary{ByRole: map[string]int{}, ByState: map[string]int{}, ByRoleState: map[string]map[string]int{}}}
	}
	counts, err := m.st.ProjectSessionCounts(ctx)
	if err != nil {
		return nil, err
	}
	for _, count := range counts {
		if s := rows[count.ProjectID]; s != nil {
			s.Sessions.Total += count.Count
			s.Sessions.ByRole[count.Role] += count.Count
			s.Sessions.ByState[count.State] += count.Count
			if s.Sessions.ByRoleState[count.Role] == nil {
				s.Sessions.ByRoleState[count.Role] = map[string]int{}
			}
			s.Sessions.ByRoleState[count.Role][count.State] += count.Count
		}
	}
	waiting, err := m.st.ProjectWaitingCounts(ctx)
	if err != nil {
		return nil, err
	}
	for _, count := range waiting {
		if s := rows[count.ProjectID]; s != nil {
			s.Waiting = count
		}
	}
	work, err := m.st.ListProjectWork(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range work {
		if s := rows[row.ProjectID]; s != nil {
			s.Work = new(row)
		}
	}
	local := now.In(settings.Location())
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
	for _, p := range projects {
		spend, err := m.projectSpend(ctx, p.Slug, today)
		if err != nil {
			return nil, err
		}
		rows[p.ID].Spend = spend
	}
	c.rows, c.at, c.zone, c.rev = rows, now, settings.TimeZone, rev
	return rows, nil
}

func (m *Module) projectSpend(ctx context.Context, slug string, today time.Time) (ProjectSpendSummary, error) {
	out := ProjectSpendSummary{Days: make([]ProjectSpendDay, 7)}
	for i := range out.Days {
		out.Days[i] = ProjectSpendDay{Day: today.AddDate(0, 0, i-6).Format(time.DateOnly), ByProvider: map[string]*float64{}}
	}
	rows, err := m.st.StatsProjectDays(ctx, slug, out.Days[0].Day, today.AddDate(0, 0, 1).Format(time.DateOnly))
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		for i := range out.Days {
			if row.Day != out.Days[i].Day {
				continue
			}
			previous := out.Days[i].ByProvider[row.Provider]
			if row.CostUSD != nil {
				if previous == nil {
					previous = new(float64)
				}
				*previous += *row.CostUSD
				if out.WeekUSD == nil {
					out.WeekUSD = new(float64)
				}
				*out.WeekUSD += *row.CostUSD
				if i == 6 {
					if out.TodayUSD == nil {
						out.TodayUSD = new(float64)
					}
					*out.TodayUSD += *row.CostUSD
				}
			}
			out.Days[i].ByProvider[row.Provider] = previous
		}
	}
	return out, nil
}
