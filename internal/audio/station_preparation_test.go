package audio_test

import (
	"context"
	"errors"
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

func TestStationPreparationCacheCompletionRaceSurvivesStop(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "station-preparation.sqlite"))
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
	var sends atomic.Int32
	client := &http.Client{Transport: sharedAttemptTransport(func(r *http.Request) (*http.Response, error) {
		sends.Add(1)
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(make([]byte, 4800)))), Request: r}, nil
	})}
	_, speech, err := providers.NewRegistry().Build(providers.Config{TextProvider: "preview", SpeechProvider: "openai", OpenAIKey: "local-fixture-only", OpenAIBaseURL: "https://local-fixture.example/v1"}, client)
	if err != nil {
		t.Fatal(err)
	}
	providers.RecordUsage(speech, db)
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
	segment := domain.Segment{ID: "exact-cached-segment", Turns: []domain.Turn{{HostID: channel.Hosts[0].ID, Text: "One explicit fixture line."}}}
	show := domain.Show{ID: "exact-cached-publication", ChannelID: channel.ID, Hosts: channel.Hosts, Items: []domain.ShowItem{{SegmentID: segment.ID}}}
	ctx := usage.WithScope(context.Background(), channel.ID, segment.ID, "story_audio")
	firstLookup := true
	cached := func(readCtx context.Context) (audio.StationRecording, error) {
		asset, err := manager.SegmentAssetContext(readCtx, segment, channel.Hosts, "")
		if firstLookup {
			firstLookup = false
			if err != audio.ErrNotReady {
				t.Fatal("fixture requires an initially missing WAV", err)
			}
			// Another already requested recording finishes just after this
			// lookup observes the missing cache, then Stop is persisted.
			if _, err := manager.RenderSegment(ctx, segment, channel.Hosts); err != nil {
				t.Fatal(err)
			}
			policy.Stopped = true
			if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
				t.Fatal(err)
			}
			return audio.StationRecording{}, audio.ErrNotReady
		}
		return audio.StationRecording{Show: show, Segment: segment, Asset: asset}, err
	}
	result, err := manager.PrepareStationRecording(ctx, "missing-script-preparation-identity", cached, func(context.Context) (audio.StationRecording, error) {
		return audio.StationRecording{}, errors.New("completed cache started new preparation after Stop")
	})
	if err != nil || result.Show.ID != show.ID || result.Segment.ID != segment.ID || result.Asset.Key == "" {
		t.Fatal("completed immutable cache was hidden by racing admission", result, err)
	}
	report, err := db.ProductionReport(context.Background())
	if err != nil || report.Totals.Charged != 1 || sends.Load() != 1 || gate.Running().Jobs != 0 {
		t.Fatal("cache race dispatched another attempt or retained a job", report, gate.Running(), err)
	}
}
