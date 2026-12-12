package audio_test

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestLongProviderBackoffReleasesSharedRecordingAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, err := store.Open(filepath.Join(t.TempDir(), "pacing.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		ctx := context.Background()
		channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now()
		limits := &usage.ProductionLimits{PeriodStart: at.Add(-time.Hour), PeriodEnd: at.Add(time.Hour), BudgetMicroUSD: testBudget(10_000_000), ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: testBudget(10_000_000), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
		if _, err := db.SaveProductionPolicy(ctx, usage.ProductionPolicy{Limits: limits}, 1); err != nil {
			t.Fatal(err)
		}
		gate := &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return at }}
		sends := 0
		client := &http.Client{Transport: sharedAttemptTransport(func(r *http.Request) (*http.Response, error) {
			sends++
			if sends == 1 {
				return &http.Response{StatusCode: 503, Header: http.Header{"Retry-After": []string{"600"}}, Body: http.NoBody, Request: r}, nil
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
		})}
		config := providers.Config{TextProvider: "openai", SpeechProvider: "openai", OpenAIKey: "fixture", OpenAIBaseURL: "https://fixture.invalid"}
		text, speech, err := providers.NewRegistry().Build(config, client)
		if err != nil {
			t.Fatal(err)
		}
		config.OpenAIKey = "different-fixture-credential"
		_, otherSpeech, err := providers.NewRegistry().Build(config, client)
		if err != nil {
			t.Fatal(err)
		}
		pricing, _ := db.PricingSettings(ctx)
		for _, provider := range []interface{ Info() providers.Info }{text, speech} {
			info := provider.Info()
			pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", Source: "fictional fixture"})
		}
		if _, err := db.SavePricing(ctx, pricing, pricing.Version); err != nil {
			t.Fatal(err)
		}
		for _, provider := range []interface{ Info() providers.Info }{text, speech, otherSpeech} {
			if err := providers.ConfigureAdmission(provider, gate); err != nil {
				t.Fatal(err)
			}
			providers.RecordUsage(provider, db)
		}
		work := usage.WithScope(ctx, channel.ID, "fixture-story", "dialogue")
		if _, err := text.GenerateJSON(work, providers.JSONRequest{Task: "dialogue", MaxOutputTokens: 200}); !providers.IsTransient(err) {
			t.Fatal(err)
		}
		manager := &audio.Manager{Dir: t.TempDir(), Speech: speech, Admission: gate}
		started := time.Now()
		_, err = manager.PrepareRecording(work, "waiting-recording", func(job context.Context) (audio.Asset, error) {
			_, err := speech.Synthesize(usage.WithScope(job, channel.ID, "fixture-story", "speech"), providers.SpeechRequest{Text: "Fictional audio", Voice: "marin"})
			return audio.Asset{}, err
		})
		if !providers.IsPacingDeferred(err) || providers.RetryAfter(err) != 10*time.Minute || time.Now() != started || gate.Running().Jobs != 0 || sends != 1 {
			t.Fatal("long shared backoff retained ConcurrentJobs=1 admission", err, time.Since(started), gate.Running(), sends)
		}
		other := &audio.Manager{Dir: t.TempDir(), Speech: otherSpeech, Admission: gate}
		_, err = other.PrepareRecording(work, "other-recording", func(job context.Context) (audio.Asset, error) {
			_, err := otherSpeech.Synthesize(usage.WithScope(job, channel.ID, "fixture-story", "speech"), providers.SpeechRequest{Text: "Fictional audio", Voice: "marin"})
			return audio.Asset{}, err
		})
		if blocked, ok := usage.Blocked(err); ok || sends != 2 || gate.Running().Jobs != 0 {
			t.Fatal("deferred job prevented another credential's preparation", blocked, err, sends, gate.Running())
		}
		events, err := db.UsageEvents(ctx, time.Time{}, "")
		if err != nil || len(events) != 2 {
			t.Fatal("pacing deferral reserved or charged an attempt", events, err)
		}
	})
}
