package editorial_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type assessmentProviderProbe struct {
	providers.TextProvider
	lastErr error
}

func (p *assessmentProviderProbe) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	raw, err := p.TextProvider.GenerateJSON(ctx, request)
	p.lastErr = err
	return raw, err
}

func attachAssessmentProvider(t *testing.T, db *store.Store, p *editorial.Producer, transport http.RoundTripper) providers.TextProvider {
	t.Helper()
	ctx := context.Background()
	provider, _, err := providers.NewRegistry().Build(providers.Config{TextProvider: "gemini", TextModel: "gemini-fixture-storyline", SpeechProvider: "none", GeminiKey: "fictional", GeminiBaseURL: "https://storyline.fixture.invalid/v1beta"}, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: db, Now: p.Now}
	if err = providers.ConfigureAdmission(provider, gate); err != nil {
		t.Fatal(err)
	}
	pricing, err := db.PricingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	info := provider.Info()
	pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "2", Source: "fictional fixture"})
	if _, err = db.SavePricing(ctx, pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	policy, err := db.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	budget := usage.MicroUSD(10_000_000)
	policy.Stopped = false
	policy.Limits = &usage.ProductionLimits{PeriodStart: now.Add(-time.Hour), PeriodEnd: now.Add(time.Hour), BudgetMicroUSD: &budget, ConcurrentAttempts: 2, ConcurrentJobs: 2, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: &budget, ConcurrentAttempts: 2, ConcurrentJobs: 2}}}
	if _, err = db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	p.Text, p.Admission = provider, gate
	return provider
}

func assessmentResponse(status int, retryAfter string) *http.Response {
	body := `{"error":{"status":"UNAVAILABLE"}}`
	if status == http.StatusOK {
		body = `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"group\":false}"}]}}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":10}}`
	}
	header := make(http.Header)
	if retryAfter != "" {
		header.Set("Retry-After", retryAfter)
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}
}

func TestStorylineAssessmentRetriesAfterUnchargedPacingDeferral(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, p := setup(t)
		importAll(t, db, source("paced-frame", "Atlas publishes model safeguards"))
		stories, err := db.Stories(ctx)
		if err != nil || len(stories) != 1 {
			t.Fatal("story fixture", stories, err)
		}
		var sends atomic.Int32
		started, finish := make(chan struct{}), make(chan struct{})
		provider := attachAssessmentProvider(t, db, p, judgeTransport(func(*http.Request) (*http.Response, error) {
			switch sends.Add(1) {
			case 1:
				return assessmentResponse(http.StatusServiceUnavailable, "120"), nil
			case 2:
				close(started)
				<-finish
			}
			return assessmentResponse(http.StatusOK, ""), nil
		}))
		warmup := usage.WithScope(ctx, p.Channel.ID, "unrelated-story", "dialogue")
		if _, err = provider.GenerateJSON(warmup, providers.JSONRequest{Task: "dialogue", MaxOutputTokens: 200}); !providers.IsTransient(err) || providers.RetryAfter(err) != 120*time.Second {
			t.Fatal("shared embargo fixture", err)
		}
		probe := &assessmentProviderProbe{TextProvider: provider}
		p.Text = probe
		before := time.Now()
		for range 2 {
			if changed, err := p.AssessStoryline(ctx, stories[0].ID, "alice", false); err != nil || changed || !providers.IsPacingDeferred(probe.lastErr) {
				t.Fatal("assessment did not defer", changed, err, probe.lastErr)
			}
		}
		ledger, err := db.UsageEvents(ctx, time.Time{}, p.Channel.ID)
		if err != nil || len(ledger) != 1 || sends.Load() != 1 || time.Since(before) != 0 || p.Admission.Running().Jobs != 0 {
			t.Fatal("deferral dispatched or held admission", sends.Load(), len(ledger), err, time.Since(before), p.Admission.Running())
		}
		time.Sleep(121 * time.Second)
		done := make(chan error, 1)
		go func() {
			_, err := p.AssessStoryline(ctx, stories[0].ID, "alice", false)
			done <- err
		}()
		select {
		case <-started:
		case err := <-done:
			t.Fatalf("uncharged assessment never retried after embargo: sends=%d, err=%v", sends.Load(), err)
		}
		other := &editorial.Producer{Store: db, Text: provider, Channel: p.SnapshotChannel(), Now: p.Now, Admission: p.Admission}
		before = time.Now()
		changed, concurrentErr := other.AssessStoryline(ctx, stories[0].ID, "bob", false)
		elapsed := time.Since(before)
		close(finish)
		if err = <-done; err != nil || probe.lastErr != nil || concurrentErr != nil || changed || sends.Load() != 2 || elapsed != 0 {
			t.Fatal("concurrent preparation repurchased assessment", sends.Load(), err, probe.lastErr, concurrentErr, elapsed)
		}
		ledger, err = db.UsageEvents(ctx, time.Time{}, p.Channel.ID)
		if err != nil || len(ledger) != 2 || ledger[0].Stage != "story_frame" || ledger[0].ResourceID != stories[0].ID || ledger[0].Admission == nil {
			t.Fatal("retry did not reserve exact grouping attempt", ledger, err)
		}
		if changed, err := p.AssessStoryline(ctx, stories[0].ID, "alice", false); err != nil || changed || sends.Load() != 2 {
			t.Fatal("completed uncertain assessment was repurchased", sends.Load(), err)
		}
	})
}

func TestStorylineAssessmentRetainsDispatchedThenDeferredClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := providers.WithoutPacingWait(context.Background())
		db, p := setup(t)
		importAll(t, db, source("dispatched-frame", "Atlas publishes model safeguards"))
		stories, err := db.Stories(ctx)
		if err != nil || len(stories) != 1 {
			t.Fatal("story fixture", stories, err)
		}
		sends := 0
		provider := attachAssessmentProvider(t, db, p, judgeTransport(func(*http.Request) (*http.Response, error) {
			sends++
			if sends == 1 {
				return assessmentResponse(http.StatusServiceUnavailable, "1"), nil
			}
			return assessmentResponse(http.StatusOK, ""), nil
		}))
		probe := &assessmentProviderProbe{TextProvider: provider}
		p.Text = probe
		if changed, err := p.AssessStoryline(ctx, stories[0].ID, "alice", false); err != nil || changed || !providers.IsPacingDeferred(probe.lastErr) || sends != 1 {
			t.Fatal("fixture did not dispatch before deferring its retry", sends, err, probe.lastErr)
		}
		ledger, err := db.UsageEvents(ctx, time.Time{}, p.Channel.ID)
		if err != nil || len(ledger) != 1 || ledger[0].Stage != "story_frame" || ledger[0].ResourceID != stories[0].ID || ledger[0].HTTPStatus != http.StatusServiceUnavailable || ledger[0].Admission == nil {
			t.Fatal("dispatched attempt not retained in ledger", ledger, err)
		}
		time.Sleep(121 * time.Second)
		if changed, err := p.AssessStoryline(ctx, stories[0].ID, "alice", false); err != nil || changed || sends != 1 {
			t.Fatal("dispatched assessment claim was released", sends, err)
		}
		ledger, err = db.UsageEvents(ctx, time.Time{}, p.Channel.ID)
		if err != nil || len(ledger) != 1 {
			t.Fatal("dispatched assessment was charged again", ledger, err)
		}
	})
}
