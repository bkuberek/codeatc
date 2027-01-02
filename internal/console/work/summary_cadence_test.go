package work

import (
	"testing"
	"time"
)

func TestSummaryCadenceSurvivesReconnectsAndSettingChanges(t *testing.T) {
	var s summarySchedule
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	if s.due(now, false, true) || s.due(now, true, false) {
		t.Fatal("read without viewers or while disabled")
	}
	if !s.due(now, true, true) {
		t.Fatal("first browser did not read")
	}
	if s.due(now.Add(time.Minute), true, true) {
		t.Fatal("second browser bypassed cadence")
	}
	if s.due(now.Add(2*time.Minute), false, true) {
		t.Fatal("read while disconnected")
	}
	if s.due(now.Add(3*time.Minute), true, true) {
		t.Fatal("reconnect bypassed cadence")
	}
	if s.due(now.Add(10*time.Minute), true, false) {
		t.Fatal("disabled scheduled read")
	}
	if !s.due(now.Add(11*time.Minute), true, true) {
		t.Fatal("enabled overdue read missing")
	}
	if s.due(now.Add(20*time.Minute), true, true) {
		t.Fatal("cadence did not restart at last read")
	}
	if !s.due(now.Add(21*time.Minute), true, true) {
		t.Fatal("next read missing")
	}
}
