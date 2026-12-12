package workflows

import (
	"testing"
	"time"
)

func TestActivityMonitorRequiresEverySlotToHaveRecentProgress(t *testing.T) {
	now := time.Now()
	for _, fixture := range []struct {
		name                   string
		ages                   []time.Duration
		saturated, progressing bool
	}{
		{name: "idle"},
		{name: "spare slot", ages: []time.Duration{0, 0, 0}},
		{name: "all progressing", ages: []time.Duration{time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second}, saturated: true, progressing: true},
		{name: "one stopped heartbeating", ages: []time.Duration{0, 0, 0, 31 * time.Second}, saturated: true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			monitor := &activityMonitor{active: make(map[*monitoredActivity]time.Time)}
			for _, age := range fixture.ages {
				monitor.active[&monitoredActivity{}] = now.Add(-age)
			}
			saturated, progressing := monitor.status(now)
			if saturated != fixture.saturated || progressing != fixture.progressing {
				t.Fatalf("saturated=%v progressing=%v; want %v, %v", saturated, progressing, fixture.saturated, fixture.progressing)
			}
		})
	}
}
