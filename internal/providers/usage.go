package providers

import (
	"context"
	"log/slog"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

// UsageReporter is an optional adapter capability. Vendor transport remains
// responsible for reporting response usage and every attempted HTTP request.
type UsageReporter interface{ SetUsageRecorder(usage.Recorder) }

func RecordUsage(provider any, recorder usage.Recorder) {
	if reporting, ok := underlyingProvider(provider).(UsageReporter); ok {
		reporting.SetUsageRecorder(recorder)
	}
}

func (p *GeminiText) SetUsageRecorder(recorder usage.Recorder)     { p.transport.recorder = recorder }
func (p *GeminiSpeech) SetUsageRecorder(recorder usage.Recorder)   { p.transport.recorder = recorder }
func (p *OpenAIText) SetUsageRecorder(recorder usage.Recorder)     { p.transport.recorder = recorder }
func (p *CompatibleText) SetUsageRecorder(recorder usage.Recorder) { p.transport.recorder = recorder }
func (p *OpenAISpeech) SetUsageRecorder(recorder usage.Recorder)   { p.transport.recorder = recorder }

func operation(ctx context.Context, info Info, stage string) context.Context {
	return usage.WithProvider(ctx, info.Name, info.Model, info.Namespace, stage)
}

func (t transport) record(ctx context.Context, started time.Time, attempt, status int, outcome string, raw []byte) {
	if t.recorder == nil {
		return
	}
	event, reserved := usage.Reservation(ctx)
	if !reserved {
		event = usage.Event{Operation: usage.Scope(ctx), At: started.UTC(), Attempt: attempt + 1}
	}
	event.HTTPStatus, event.Outcome, event.DurationMS = status, outcome, time.Since(started).Milliseconds()
	apiType := t.apiType
	if apiType == "" {
		apiType = event.Provider
	}
	event.Tokens = usage.ParseTokens(apiType, raw)
	event.ProviderReportedUSD = usage.ParseReportedCost(raw)
	event.UsageReported = usage.HasUsage(apiType, raw)
	// Cancellation must not erase a request which may already have been billed.
	deadline, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := t.recorder.RecordUsage(deadline, event); err != nil {
		slog.Error("save provider usage", "error", err)
	}
}
