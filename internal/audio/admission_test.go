package audio_test

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type sharedAttemptTransport func(*http.Request) (*http.Response, error)

func (transport sharedAttemptTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestAdmissionSharedCanceledNestedRecordingChargesOnceAndCacheSurvivesStop(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "shared.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	channel, err := db.EnsureChannel(context.Background(), domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	policy, err := db.SaveProductionPolicy(context.Background(), usage.ProductionPolicy{Limits: &usage.ProductionLimits{PeriodStart: at.Add(-time.Hour), PeriodEnd: at.Add(time.Hour), BudgetMicroUSD: testBudget(1000000), ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: testBudget(1000000), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return at }}
	started, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	client := &http.Client{Transport: sharedAttemptTransport(func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		close(started)
		select {
		case <-request.Context().Done():
			return nil, request.Context().Err()
		case <-finish:
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(make([]byte, 4800))))}, nil
	})}
	_, speech, err := providers.NewRegistry().Build(providers.Config{TextProvider: "preview", SpeechProvider: "openai", OpenAIKey: "fake-fixture-key", OpenAIBaseURL: "https://fixture.example/v1"}, client)
	if err != nil {
		t.Fatal(err)
	}
	pricing, _ := db.PricingSettings(context.Background())
	for _, provider := range []interface{ Info() providers.Info }{speech} {
		info := provider.Info()
		pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", Source: "fictional fixture"})
	}
	if _, err := db.SavePricing(context.Background(), pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	if err := providers.ConfigureAdmission(speech, gate); err != nil {
		t.Fatal(err)
	}
	manager := &audio.Manager{Dir: t.TempDir(), Speech: speech, Admission: gate}
	segment := domain.Segment{ID: "nested-paid-fixture", Turns: []domain.Turn{{HostID: channel.Hosts[0].ID, Text: "One human-scripted fixture line."}}}
	ctx := usage.WithScope(context.Background(), channel.ID, segment.ID, "transition_audio")
	ctx, cancel := context.WithCancel(ctx)
	first := make(chan error, 1)
	go func() {
		_, err := manager.PrepareRecording(ctx, "root-preparation", func(jobCtx context.Context) (audio.Asset, error) {
			return manager.RenderSegment(jobCtx, segment, channel.Hosts)
		})
		first <- err
	}()
	await(t, started)
	if running := gate.Running(); running.Jobs != 1 || running.Attempts != 1 {
		t.Fatalf("nested preparation double-counted jobs: %+v", running)
	}
	other := domain.Segment{ID: "different-recording", Turns: []domain.Turn{{HostID: channel.Hosts[0].ID, Text: "A different fixture line."}}}
	_, err = manager.RenderSegment(usage.WithScope(context.Background(), channel.ID, other.ID, "story_audio"), other, channel.Hosts)
	if blocked, ok := usage.Blocked(err); !ok || blocked.Code != "platform_cap" && blocked.Code != "generation_busy" {
		t.Fatal("another unique job was unbounded", err)
	}
	cancel()
	if err := await(t, first); err != context.Canceled {
		t.Fatal("departing listener did not leave the wait", err)
	}
	second := make(chan error, 1)
	go func() {
		_, err := manager.RenderSegment(usage.WithScope(context.Background(), channel.ID, segment.ID, "story_audio"), segment, channel.Hosts)
		second <- err
	}()
	close(finish)
	if err := await(t, second); err != nil {
		t.Fatal("joiner consumed another allowance or lost shared work", err)
	}
	if err := manager.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	policy.Stopped = true
	if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	restarted := &audio.Manager{Dir: manager.Dir, Speech: speech, Admission: &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return at }}}
	if _, err := restarted.RenderSegment(context.Background(), segment, channel.Hosts); err != nil {
		t.Fatal("stopped/exhausted gate blocked a ready cache", err)
	}
	report, _ := db.ProductionReport(context.Background())
	if calls.Load() != 1 || report.Totals.Charged != 1 || report.Totals.Settled != 1 || report.Totals.UnknownCost != 1 || gate.Running().Jobs != 0 {
		t.Fatalf("cache/joiner/canceled wait changed accounting: calls=%d report=%+v", calls.Load(), report)
	}
}

func testBudget(value int64) *usage.MicroUSD { amount := usage.MicroUSD(value); return &amount }
