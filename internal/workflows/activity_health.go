package workflows

import (
	"context"
	"sync"
	"time"

	"go.temporal.io/sdk/interceptor"
)

const maxConcurrentActivities = 4

// Activity pollers reserve execution slots before polling. When all slots are
// executing, starts/heartbeats provide liveness evidence instead of new polls.
// Observe existing heartbeats without retaining activity arguments or results.
type activityMonitor struct {
	interceptor.WorkerInterceptorBase
	mu     sync.Mutex
	active map[*monitoredActivity]time.Time
}

func (m *activityMonitor) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	return &monitoredActivity{ActivityInboundInterceptorBase: interceptor.ActivityInboundInterceptorBase{Next: next}, monitor: m}
}

func (m *activityMonitor) status(now time.Time) (saturated, progressing bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	saturated = len(m.active) == maxConcurrentActivities
	progressing = saturated
	for _, last := range m.active {
		if now.Sub(last) > 30*time.Second {
			progressing = false
		}
	}
	return
}

type monitoredActivity struct {
	interceptor.ActivityInboundInterceptorBase
	monitor *activityMonitor
}

func (a *monitoredActivity) Init(outbound interceptor.ActivityOutboundInterceptor) error {
	return a.Next.Init(&monitoredHeartbeat{ActivityOutboundInterceptorBase: interceptor.ActivityOutboundInterceptorBase{Next: outbound}, activity: a})
}

func (a *monitoredActivity) ExecuteActivity(ctx context.Context, input *interceptor.ExecuteActivityInput) (any, error) {
	a.monitor.mu.Lock()
	if a.monitor.active == nil {
		a.monitor.active = make(map[*monitoredActivity]time.Time)
	}
	a.monitor.active[a] = time.Now()
	a.monitor.mu.Unlock()
	defer func() {
		a.monitor.mu.Lock()
		delete(a.monitor.active, a)
		a.monitor.mu.Unlock()
	}()
	return a.Next.ExecuteActivity(ctx, input)
}

type monitoredHeartbeat struct {
	interceptor.ActivityOutboundInterceptorBase
	activity *monitoredActivity
}

func (h *monitoredHeartbeat) RecordHeartbeat(ctx context.Context, details ...any) {
	m := h.activity.monitor
	m.mu.Lock()
	if _, active := m.active[h.activity]; active && ctx.Err() == nil {
		m.active[h.activity] = time.Now()
	}
	m.mu.Unlock()
	h.Next.RecordHeartbeat(ctx, details...)
}
