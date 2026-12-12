package audio_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestParallelDialogueSpeechRetainsAdmissionAndCharges(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "parallel.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	channel.Hosts[0].Voice, channel.Hosts[1].Voice = "Sulafat", "Puck"
	at := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	policy, err := db.SaveProductionPolicy(ctx, usage.ProductionPolicy{Limits: &usage.ProductionLimits{PeriodStart: at.Add(-time.Hour), PeriodEnd: at.Add(time.Hour), BudgetMicroUSD: testBudget(10_000_000), ConcurrentAttempts: 2, ConcurrentJobs: 2, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: testBudget(10_000_000), ConcurrentAttempts: 2, ConcurrentJobs: 2}}}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return at }}
	started, finish := make(chan usage.Operation, 2), make(chan struct{})
	client := &http.Client{Transport: sharedAttemptTransport(func(request *http.Request) (*http.Response, error) {
		started <- usage.Scope(request.Context())
		select {
		case <-request.Context().Done():
			return nil, request.Context().Err()
		case <-finish:
		}
		wav := audio.WAV(providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1})
		part := map[string]any{"inlineData": map[string]string{"mimeType": "audio/wav", "data": base64.StdEncoding.EncodeToString(wav)}}
		body, _ := json.Marshal(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{part}}}}, "usageMetadata": map[string]int{"promptTokenCount": 5, "candidatesTokenCount": 4}})
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(body))), Request: request}, nil
	})}
	_, speech, err := providers.NewRegistry().Build(providers.Config{TextProvider: "preview", SpeechProvider: "gemini", GeminiKey: "local-fixture-only", GeminiBaseURL: "https://local-fixture.example"}, client)
	if err != nil {
		t.Fatal(err)
	}
	info := speech.Info()
	pricing, _ := db.PricingSettings(ctx)
	pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", Source: "fictional fixture"})
	if _, err := db.SavePricing(ctx, pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	providers.RecordUsage(speech, db)
	if err := providers.ConfigureAdmission(speech, gate); err != nil {
		t.Fatal(err)
	}
	manager := &audio.Manager{Dir: t.TempDir(), Speech: speech, Admission: gate}
	released := false
	t.Cleanup(func() {
		if !released {
			close(finish)
		}
		_ = manager.Wait(ctx)
	})
	segment := func(id string) domain.Segment {
		return domain.Segment{ID: id, Turns: []domain.Turn{{HostID: channel.Hosts[0].ID, Text: "A reviewed fixture conversation for " + id}}}
	}
	render := func(id string) error {
		_, err := manager.RenderSegment(usage.WithScope(ctx, channel.ID, id, "story_audio"), segment(id), channel.Hosts)
		return err
	}
	done := make(chan error, 2)
	go func() { done <- render("first") }()
	first := await(t, started)
	go func() { done <- render("second") }()
	second := await(t, started)
	if first.ResourceID != "first" || second.ResourceID != "second" || first.Stage != "story_audio" || second.Stage != "story_audio" || first.StationID != channel.ID || second.StationID != channel.ID {
		t.Fatal("parallel speech lost distinct activity attribution", first, second)
	}
	if running := gate.Running(); running.Jobs != 2 || running.Attempts != 2 || running.PayerJobs["platform"] != 2 || running.PayerAttempts["platform"] != 2 {
		t.Fatal("parallel jobs escaped the saved concurrency limits", running)
	}
	denied := func(code string) {
		t.Helper()
		if blocked, ok := usage.Blocked(render("third")); !ok || blocked.Code != code {
			t.Fatal("missing speech was not refused", code, blocked)
		}
	}
	denied("generation_busy")
	save := func() {
		t.Helper()
		policy, err = db.SaveProductionPolicy(ctx, policy, policy.Version)
		if err != nil {
			t.Fatal(err)
		}
	}
	policy.Stopped = true
	save()
	denied("production_stopped")
	close(finish)
	released = true
	for range 2 {
		if err := await(t, done); err != nil {
			t.Fatal(err)
		}
	}
	if err := manager.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	policy.Stopped = false
	policy.Limits.PeriodEnd = at
	save()
	denied("production_period_inactive")
	policy.Limits.PeriodEnd = at.Add(time.Hour)
	policy.Limits.BudgetMicroUSD = testBudget(1)
	save()
	denied("platform_cap")
	if err := render("first"); err != nil {
		t.Fatal("budget refusal blocked authorized cached speech", err)
	}
	report, err := db.ProductionReport(ctx)
	if err != nil || report.Totals.Charged != 2 || report.Totals.Settled != 2 || report.Totals.UnknownCost != 0 || gate.Running().Jobs != 0 || len(started) != 0 {
		t.Fatal("parallel speech duplicated/lost charges or dispatched refused work", report, err)
	}
}
