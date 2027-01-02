package work

import (
	"context"
	"time"
)

const summaryRefreshEvery = 10 * time.Minute

// scheduleSummaries shares one cadence across all authenticated browser streams.
func (m *Module) scheduleSummaries(ctx context.Context) {
	var schedule summarySchedule
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for {
		wake := m.routes.Hub().Wait()
		now := m.st.Now()
		settings, err := m.st.GetSettings(ctx)
		if err == nil && schedule.due(now, m.routes.Hub().HasBrowsers(), settings.WorkSummariesAutoRefresh) {
			if _, err := m.startSummaryRefresh(ctx, true); err != nil {
				m.log.Debug("scheduled work summaries could not be read", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-timer.C:
		}
	}
}

// summarySchedule keeps reconnects and disabled settings from resetting the cadence.
type summarySchedule struct{ last time.Time }

func (s *summarySchedule) due(now time.Time, connected, enabled bool) bool {
	if !connected || !enabled || (!s.last.IsZero() && now.Sub(s.last) < summaryRefreshEvery) {
		return false
	}
	s.last = now
	return true
}

func (m *Module) summaryReadsAllowed(ctx context.Context) bool {
	settings, err := m.st.GetSettings(ctx)
	return err == nil && settings.WorkSummariesAutoRefresh && m.routes.Hub().HasBrowsers()
}
