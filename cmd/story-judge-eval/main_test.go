package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/research/storyjudgeeval"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func fixtureArgs(out string) []string {
	return []string{"-stories", "testdata/stories.json", "-ratings", "testdata/ratings.json", "-brief", "AI and technology news; skip event ticket sales.", "-out", out, "-dry-run"}
}

func readReport(t *testing.T, out string) storyjudgeeval.Report {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, "answers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report storyjudgeeval.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestDryRunUsesSyntheticJudgmentsWithExactAdmissionAndLedger(t *testing.T) {
	t.Setenv("FINALFM_TEXT_PROVIDER", "not-a-provider")
	t.Setenv("FINALFM_TEXT_MODEL", "never-contact-this-model")
	out := filepath.Join(t.TempDir(), "evaluation")
	var output bytes.Buffer
	if err := run(context.Background(), fixtureArgs(out), &output); err != nil {
		t.Fatal(err)
	}
	report := readReport(t, out)
	stats := report.Statistics
	if !report.DryRun || len(report.Stories) != 4 || len(report.Observations) != 4 || len(report.Ledger) != 4 || stats.Labeled != 4 || stats.ExactMatches != 1 || stats.ExactAgreement == nil || *stats.ExactAgreement != 0.25 || stats.UnknownCost != 0 || stats.KnownCostUSD == nil || *stats.KnownCostUSD != 0.00064 || report.Provider.Model != storyjudgeeval.FixtureModel || len(report.StoriesSHA256) != 64 || len(report.RatingsSHA256) != 64 || len(report.RequestsSHA256) != 64 || len(report.FixturesSHA256) != 64 || report.PromptVersion == "" || !strings.Contains(report.Prompt, "Station story judge") {
		t.Fatalf("dry evaluation omitted data or cost/admission: %+v", report)
	}
	for _, event := range report.Ledger {
		if event.Stage != "story_judge" || event.StationID != "story-judge-eval" || event.ResourceID == "" || event.Admission == nil || event.Admission.State != "settled" || event.Admission.PayerID != "platform" || event.Tokens == nil || event.EstimatedUSD == nil || event.Rate == nil || !strings.Contains(event.Rate.Source, "Synthetic") {
			t.Fatalf("metering or admission missing: %+v", event)
		}
	}
	for _, observation := range report.Observations {
		if observation.Judgment == nil || observation.Judgment.Model != storyjudgeeval.FixtureModel {
			t.Fatal("per-story model identity omitted", observation)
		}
	}
	for _, text := range []string{"synthetic", "Event ticket sale", "Research findings", "Confusion matrix", "25.0% (1/4)", "$0.000640"} {
		if !strings.Contains(output.String(), text) {
			t.Fatalf("console output omitted %q", text)
		}
	}
	db, err := store.Open(filepath.Join(out, "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	events, err := db.UsageEvents(context.Background(), report.At, "")
	if err != nil || len(events) != len(report.Ledger) {
		t.Fatal("report differs from persisted attempt ledger", len(events), err)
	}
	policy, err := db.ProductionPolicy(context.Background())
	if err != nil || policy.Limits == nil || !policy.Limits.Valid() {
		t.Fatal("dry run bypassed funding admission", err)
	}
	if err := run(context.Background(), fixtureArgs(out), &output); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatal("evaluation overwrote previous outputs", err)
	}
}

func TestCustomSyntheticJudgmentsReportNoFitFalseSkipsAndFailedLabels(t *testing.T) {
	root := t.TempDir()
	fixturesPath := filepath.Join(root, "fixtures.json")
	fixtures := `{"skip":{"fit":true,"weight":"skip","kind":"event_promotion","reason":"Ticket sales."},"mention":{"fit":true,"weight":"mention","kind":"launch","reason":"Small change."},"segment":{"fit":false,"weight":"segment","kind":"opinion","reason":"Off brief."},"deep":{"weight":"skip","kind":"research","reason":"Malformed fixture missing fit."}}`
	if err := os.WriteFile(fixturesPath, []byte(fixtures), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "evaluation")
	var output bytes.Buffer
	err := run(context.Background(), append(fixtureArgs(out), "-fixtures", fixturesPath), &output)
	if err == nil || !strings.Contains(err.Error(), "1 failed calls") {
		t.Fatal("malformed judgment was reported as a successful evaluation", err)
	}
	report := readReport(t, out)
	stats := report.Statistics
	wantAttempts := len(report.Stories) + providers.MalformedJSONRetries
	wantCost := 0.00016 * float64(wantAttempts)
	deepAttempts := 0
	for _, event := range report.Ledger {
		if event.ResourceID == "deep" {
			deepAttempts++
		}
	}
	if len(report.Ledger) != wantAttempts || stats.Attempts != wantAttempts || stats.RetainedMicroUSD != usage.MicroUSD(wantAttempts*160) || stats.KnownCostUSD == nil || *stats.KnownCostUSD != wantCost || deepAttempts != 1+providers.MalformedJSONRetries || stats.Failed != 1 || stats.Labeled != 4 || stats.ExactAgreement == nil || *stats.ExactAgreement != 0.5 || len(stats.FalseSkips) != 1 || stats.FalseSkips[0] != "segment" || stats.ConfusionMatrix["segment"]["skip"] != 1 || stats.ConfusionMatrix["deep"]["failed"] != 1 {
		t.Fatalf("failed/no-fit judgment changed measured agreement: %+v", stats)
	}
}

func TestValidationPreventsOpeningLedgerOrDispatching(t *testing.T) {
	root := t.TempDir()
	ratingsPath := filepath.Join(root, "invalid-ratings.json")
	if err := os.WriteFile(ratingsPath, []byte(`{"unknown":"skip"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		name, contains string
		args           []string
	}{
		{"live budget", "positive dollar", []string{"-budget-usd", "0"}},
		{"long brief", "1000", []string{"-brief", strings.Repeat("x", 1001), "-dry-run"}},
		{"invalid timeout", "timeout", []string{"-timeout", "6m", "-dry-run"}},
		{"live fixtures", "fixtures requires", []string{"-fixtures", "missing.json", "-budget-usd", "1"}},
		{"invalid ratings", "unknown story", []string{"-ratings", ratingsPath, "-dry-run"}},
	} {
		t.Run(item.name, func(t *testing.T) {
			out := filepath.Join(root, item.name)
			args := []string{"-stories", "testdata/stories.json", "-out", out}
			args = append(args, item.args...)
			calls := 0
			factory := func(providers.Config, *http.Client) (providers.TextProvider, error) { calls++; return nil, nil }
			var output bytes.Buffer
			err := runWithProvider(context.Background(), args, &output, factory)
			if err == nil || !strings.Contains(err.Error(), item.contains) || calls != 0 {
				t.Fatalf("invalid input reached provider setup: %v, calls=%d", err, calls)
			}
			if _, err := os.Stat(filepath.Join(out, "usage.sqlite")); !os.IsNotExist(err) {
				t.Fatal("invalid evaluation opened a ledger")
			}
		})
	}
}

func TestLiveConfigRejectsPreviewAndMissingKeyBeforeOpeningLedger(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	for _, provider := range []string{"preview", "openai"} {
		t.Run(provider, func(t *testing.T) {
			t.Setenv("FINALFM_TEXT_PROVIDER", provider)
			out := filepath.Join(t.TempDir(), "evaluation")
			var output bytes.Buffer
			err := run(context.Background(), []string{"-stories", "testdata/stories.json", "-out", out, "-budget-usd", "1"}, &output)
			if err == nil {
				t.Fatal("live configuration silently substituted fixture or untracked generation")
			}
			if _, err := os.Stat(filepath.Join(out, "usage.sqlite")); !os.IsNotExist(err) {
				t.Fatal("invalid live provider opened a ledger")
			}
		})
	}
}

func fixtureFactory(t *testing.T) providerFactory {
	t.Helper()
	return func(_ providers.Config, _ *http.Client) (providers.TextProvider, error) {
		data, err := os.ReadFile("testdata/stories.json")
		if err != nil {
			return nil, err
		}
		stories, err := storyjudgeeval.LoadStories(data)
		if err != nil {
			return nil, err
		}
		client, err := storyjudgeeval.FixtureClient(storyjudgeeval.DefaultFixtures(stories), stories)
		if err != nil {
			return nil, err
		}
		return productionProvider(storyjudgeeval.FixtureConfig(), client)
	}
}

func TestLiveBudgetAndUnpricedModelBlockAllTransportAttempts(t *testing.T) {
	root := t.TempDir()
	pricingPath := filepath.Join(root, "prices.json")
	raw, _ := json.Marshal(usage.PricingSettings{Version: 1, Rates: []usage.Rate{storyjudgeeval.FixtureRate()}})
	if err := os.WriteFile(pricingPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		name, budget, price, message string
	}{
		{"exhausted", "0.000001", pricingPath, "usage limit"},
		{"unpriced", "1", "", "no price"},
	} {
		t.Run(item.name, func(t *testing.T) {
			out := filepath.Join(root, item.name)
			args := []string{"-stories", "testdata/stories.json", "-ratings", "testdata/ratings.json", "-out", out, "-budget-usd", item.budget}
			if item.price != "" {
				args = append(args, "-pricing", item.price)
			}
			var output bytes.Buffer
			err := runWithProvider(context.Background(), args, &output, fixtureFactory(t))
			if err == nil || !strings.Contains(err.Error(), "4 failed calls") {
				t.Fatal("ineligible attempts dispatched or evaluation hid failures", err)
			}
			report := readReport(t, out)
			if len(report.Ledger) != 0 || report.Statistics.Failed != 4 || report.Statistics.ExactAgreement == nil || *report.Statistics.ExactAgreement != 0 || !strings.Contains(report.Observations[0].Error, item.message) {
				t.Fatalf("admission was bypassed: %+v", report)
			}
		})
	}
}

type policyChangingText struct {
	providers.TextProvider
	gate    *usage.Gate
	change  func(*usage.ProductionPolicy)
	changed bool
}

func (provider *policyChangingText) SetUsageRecorder(recorder usage.Recorder) {
	providers.RecordUsage(provider.TextProvider, recorder)
}

func (provider *policyChangingText) SetAdmissionGate(gate *usage.Gate) {
	provider.gate = gate
	providers.ConfigureAdmission(provider.TextProvider, gate)
}

func (provider *policyChangingText) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	if !provider.changed {
		provider.changed = true
		db := provider.gate.Repository.(*store.Store)
		policy, err := db.ProductionPolicy(ctx)
		if err != nil {
			return nil, err
		}
		provider.change(&policy)
		if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
			return nil, err
		}
	}
	return provider.TextProvider.GenerateJSON(ctx, request)
}

func TestStopAndExpiredWindowAreRecheckedBeforeTransport(t *testing.T) {
	for _, item := range []struct {
		name, message string
		change        func(*usage.ProductionPolicy)
	}{
		{"stopped", "stopped", func(policy *usage.ProductionPolicy) { policy.Stopped = true }},
		{"expired", "period has ended", func(policy *usage.ProductionPolicy) {
			policy.Limits.PeriodStart = time.Now().Add(-2 * time.Hour)
			policy.Limits.PeriodEnd = time.Now().Add(-time.Hour)
		}},
	} {
		t.Run(item.name, func(t *testing.T) {
			baseFactory := fixtureFactory(t)
			factory := func(config providers.Config, client *http.Client) (providers.TextProvider, error) {
				provider, err := baseFactory(config, client)
				return &policyChangingText{TextProvider: provider, change: item.change}, err
			}
			out := filepath.Join(t.TempDir(), "evaluation")
			var output bytes.Buffer
			err := runWithProvider(context.Background(), fixtureArgs(out), &output, factory)
			if err == nil || !strings.Contains(err.Error(), "4 failed calls") {
				t.Fatal("policy change did not stop evaluation", err)
			}
			report := readReport(t, out)
			if len(report.Ledger) != 0 || report.Statistics.Failed != 4 || !strings.Contains(report.Observations[0].Error, item.message) {
				t.Fatalf("provider dispatched after policy change: %+v", report)
			}
		})
	}
}

func TestLiveConfigurationUsesSelectedEnvironmentProviderAndRates(t *testing.T) {
	t.Setenv("FINALFM_TEXT_PROVIDER", "openai-compatible")
	t.Setenv("FINALFM_TEXT_MODEL", storyjudgeeval.FixtureModel)
	t.Setenv("FINALFM_COMPATIBLE_BASE_URL", storyjudgeeval.FixtureEndpoint)
	t.Setenv("FINALFM_COMPATIBLE_API_KEY", "synthetic-key")
	root := t.TempDir()
	pricingPath := filepath.Join(root, "prices.json")
	raw, _ := json.Marshal(usage.PricingSettings{Version: 1, Rates: []usage.Rate{storyjudgeeval.FixtureRate()}})
	if err := os.WriteFile(pricingPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	factory := func(config providers.Config, _ *http.Client) (providers.TextProvider, error) {
		calls++
		if config.TextProvider != "openai-compatible" || config.TextModel != storyjudgeeval.FixtureModel || config.CompatibleBaseURL != storyjudgeeval.FixtureEndpoint || config.CompatibleKey != "synthetic-key" {
			t.Fatal("evaluation replaced the selected environment provider")
		}
		data, _ := os.ReadFile("testdata/stories.json")
		stories, _ := storyjudgeeval.LoadStories(data)
		client, err := storyjudgeeval.FixtureClient(storyjudgeeval.DefaultFixtures(stories), stories)
		if err != nil {
			return nil, err
		}
		return productionProvider(config, client)
	}
	out := filepath.Join(root, "evaluation")
	var output bytes.Buffer
	err := runWithProvider(context.Background(), []string{"-stories", "testdata/stories.json", "-out", out, "-budget-usd", "1", "-pricing", pricingPath}, &output, factory)
	if err != nil {
		t.Fatal(err)
	}
	report := readReport(t, out)
	if calls != 1 || report.DryRun || report.Provider.Model != storyjudgeeval.FixtureModel || len(report.Ledger) != 4 || report.Statistics.UnknownCost != 0 {
		t.Fatalf("environment evaluation omitted selected provider or accounting: %+v", report)
	}
}

func TestPricingOverridesReachDryAdmissionAndSettlement(t *testing.T) {
	root := t.TempDir()
	pricingPath := filepath.Join(root, "prices.json")
	rate := storyjudgeeval.FixtureRate()
	rate.InputPerMillion, rate.OutputPerMillion, rate.Source = "2", "3", "Synthetic explicit override"
	raw, _ := json.Marshal(map[string]any{"settings": usage.PricingSettings{Version: 1, Rates: []usage.Rate{rate}}})
	if err := os.WriteFile(pricingPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "evaluation")
	var output bytes.Buffer
	if err := run(context.Background(), append(fixtureArgs(out), "-pricing", pricingPath), &output); err != nil {
		t.Fatal(err)
	}
	report := readReport(t, out)
	if report.Statistics.KnownCostUSD == nil || *report.Statistics.KnownCostUSD != 0.00144 {
		t.Fatalf("saved rate did not determine ledger cost: %+v", report.Statistics)
	}
	for _, event := range report.Ledger {
		if event.Rate == nil || event.Rate.InputPerMillion != "2" || event.Rate.OutputPerMillion != "3" {
			t.Fatal("saved rate was not snapshotted", event)
		}
	}
}

func TestEvaluationWithoutRatingsKeepsAgreementUnknown(t *testing.T) {
	out := filepath.Join(t.TempDir(), "evaluation")
	var output bytes.Buffer
	if err := run(context.Background(), []string{"-stories", "testdata/stories.json", "-out", out, "-dry-run"}, &output); err != nil {
		t.Fatal(err)
	}
	report := readReport(t, out)
	if report.Statistics.ExactAgreement != nil || report.Statistics.Labeled != 0 || report.RatingsSHA256 != "" || !strings.Contains(output.String(), "no human ratings") {
		t.Fatal("unlabelled stories were measured as human agreement", report.Statistics)
	}
}

func TestStationFileOverridesLegacyBriefAndPinsInput(t *testing.T) {
	root := t.TempDir()
	stationPath := filepath.Join(root, "station.json")
	channel := domain.DefaultChannel()
	channel.ID, channel.Name, channel.Description, channel.Brief = "frozen-station", "Frozen station", "Frozen description", "The saved legacy mission"
	channel.Labels = []string{"Politics"}
	brief := domain.DefaultProducerBrief()
	brief.Mission.Statement = "Explain court decisions"
	brief.Airtime["politics"] = "mention"
	channel.ProducerBrief = &brief
	stationData, _ := json.Marshal(storyjudgeeval.Station(channel))
	if err := os.WriteFile(stationPath, stationData, 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "evaluation")
	var output bytes.Buffer
	args := append(fixtureArgs(out), "-brief", strings.Repeat("x", 1001), "-station", stationPath)
	if err := run(context.Background(), args, &output); err != nil {
		t.Fatal(err)
	}
	report := readReport(t, out)
	questions, _ := json.Marshal(storyjudgeeval.Requests(channel, report.Stories))
	if report.Brief != channel.Brief || report.RequestsSHA256 != storyjudgeeval.Digest(questions) {
		t.Fatal("station file did not replace the legacy brief flag")
	}
	raw, _ := os.ReadFile(filepath.Join(out, "answers.json"))
	var stored struct {
		Station       storyjudgeeval.Station `json:"station"`
		StationSHA256 string                 `json:"station_sha256"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.StationSHA256 != storyjudgeeval.Digest(stationData) || stored.Station.ID != channel.ID || stored.Station.ProducerBrief == nil || stored.Station.ProducerBrief.Airtime["politics"] != "mention" {
		t.Fatalf("frozen station provenance missing: %+v", stored)
	}
	for _, event := range report.Ledger {
		if event.StationID != channel.ID {
			t.Fatal("evaluation lost the station identity", event)
		}
	}
}

func TestStationDryRunUsesMultiReportEvidence(t *testing.T) {
	out := filepath.Join(t.TempDir(), "evaluation")
	var output bytes.Buffer
	if err := run(context.Background(), []string{"-stories", "testdata/multi-reports.json", "-station", "testdata/station-politics.json", "-out", out, "-dry-run"}, &output); err != nil {
		t.Fatal(err)
	}
	report := readReport(t, out)
	if len(report.Stories) != 1 || len(report.Observations) != 1 || report.Statistics.Failed != 0 || len(report.Stories[0].Domain().Sources) != 2 {
		t.Fatalf("multi-report dry run did not use the frozen story: %+v", report)
	}
	stationData, _ := os.ReadFile("testdata/station-politics.json")
	var station storyjudgeeval.Station
	json.Unmarshal(stationData, &station)
	requests := storyjudgeeval.Requests(domain.Channel(station), report.Stories)
	input, _ := json.Marshal(requests[0].Input)
	for _, text := range []string{`"distinct_outlets":2`, `"article_text":"The court adopted the rule after a public hearing.`, `"excerpt":"The court adopted a reporting rule."`, `"publisher":"Other Press"`} {
		if !strings.Contains(string(input), text) {
			t.Fatalf("request omitted frozen reporting %q: %s", text, input)
		}
	}
}

func TestOwnedStationUsesIsolatedEvaluationAllowance(t *testing.T) {
	const stationPath = "testdata/station-owned.json"
	stationData, err := os.ReadFile(stationPath)
	if err != nil {
		t.Fatal(err)
	}
	var station storyjudgeeval.Station
	if err := json.Unmarshal(stationData, &station); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"dry-run", "isolated-ledger"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			out := filepath.Join(root, "evaluation")
			args := []string{"-stories", "testdata/stories.json", "-station", stationPath, "-out", out}
			if mode == "dry-run" {
				args = append(args, "-dry-run")
			} else {
				pricingPath := filepath.Join(root, "pricing.json")
				raw, err := json.Marshal(usage.PricingSettings{Version: 1, Rates: []usage.Rate{storyjudgeeval.FixtureRate()}})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(pricingPath, raw, 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-budget-usd", "1", "-pricing", pricingPath)
			}
			var output bytes.Buffer
			if err := runWithProvider(context.Background(), args, &output, fixtureFactory(t)); err != nil {
				t.Fatalf("owned station evaluation failed: %v\n%s", err, output.String())
			}
			report := readReport(t, out)
			if report.DryRun != (mode == "dry-run") || report.Statistics.Failed != 0 || len(report.Observations) != 4 || len(report.Ledger) != 4 {
				t.Fatalf("owned station did not receive funded judgments: %+v", report)
			}
			if report.Station == nil || domain.JSONHash(*report.Station) != domain.JSONHash(station) || report.StationSHA256 != storyjudgeeval.Digest(stationData) {
				t.Fatal("evaluation changed the frozen station or its ownership")
			}
			requests, err := json.Marshal(storyjudgeeval.Requests(domain.Channel(station), report.Stories))
			if err != nil || report.RequestsSHA256 != storyjudgeeval.Digest(requests) {
				t.Fatal("evaluation changed frozen station requests", err)
			}
			for _, event := range report.Ledger {
				if event.StationID != station.ID || event.Admission == nil || event.Admission.PayerID != "platform" || event.Admission.State != "settled" {
					t.Fatalf("evaluation did not use its isolated allowance: %+v", event)
				}
			}
			db, err := store.Open(filepath.Join(out, "usage.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			fundingStation, err := db.Channel(context.Background(), station.ID)
			if err != nil || fundingStation.OwnerID != "system" {
				t.Fatalf("isolated ledger retained the frozen station's payer: %+v, %v", fundingStation, err)
			}
		})
	}
}

func TestInvalidStationFileNeverBuildsProviderOrOpensLedger(t *testing.T) {
	for _, value := range []string{`null`, `[]`, `{"producer_brief":`} {
		root := t.TempDir()
		stationPath := filepath.Join(root, "station.json")
		if err := os.WriteFile(stationPath, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(root, "evaluation")
		calls := 0
		factory := func(providers.Config, *http.Client) (providers.TextProvider, error) { calls++; return nil, nil }
		var output bytes.Buffer
		err := runWithProvider(context.Background(), []string{"-stories", "testdata/stories.json", "-station", stationPath, "-out", out, "-dry-run"}, &output, factory)
		if err == nil || !strings.Contains(err.Error(), "station") || calls != 0 {
			t.Fatalf("invalid station reached provider setup: %v, %d", err, calls)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatal("invalid station created an output directory")
		}
	}
}

func TestInvalidExplicitStationBriefCannotStartEvaluation(t *testing.T) {
	for _, item := range []struct {
		name   string
		change func(*domain.ProducerBrief)
	}{
		{"airtime", func(b *domain.ProducerBrief) { b.Airtime["funding"] = "brief" }},
		{"persona", func(b *domain.ProducerBrief) { b.Persona.Archetype = "opinionated" }},
		{"knowledge", func(b *domain.ProducerBrief) { b.Audience.Knowledge = "smart" }},
		{"wants", func(b *domain.ProducerBrief) { b.Audience.Wants = []string{"busy"} }},
		{"lint", func(b *domain.ProducerBrief) { b.Mission.Statement = "Visit https://example.invalid" }},
	} {
		t.Run(item.name, func(t *testing.T) {
			root := t.TempDir()
			station := domain.DefaultChannel()
			brief := domain.DefaultProducerBrief()
			item.change(&brief)
			station.ProducerBrief = &brief
			raw, err := json.Marshal(storyjudgeeval.Station(station))
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "station.json")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(root, "evaluation")
			calls := 0
			factory := func(providers.Config, *http.Client) (providers.TextProvider, error) {
				calls++
				return nil, providers.ErrMalformed
			}
			var output bytes.Buffer
			err = runWithProvider(context.Background(), []string{"-stories", "testdata/stories.json", "-station", path, "-out", out, "-dry-run"}, &output, factory)
			if err == nil || !strings.Contains(err.Error(), "station producer_brief") || calls != 0 {
				t.Fatalf("invalid explicit brief reached provider setup: %v, calls=%d", err, calls)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatal("invalid brief created evaluation artifacts")
			}
		})
	}
}

func TestLegacyStationBriefKeepsReadTimeDerivation(t *testing.T) {
	root := t.TempDir()
	station := domain.DefaultChannel()
	station.Brief = strings.Repeat("legacy ", domain.MissionMaxRunes)
	raw, _ := json.Marshal(storyjudgeeval.Station(station))
	path := filepath.Join(root, "station.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	out := filepath.Join(root, "evaluation")
	if err := run(context.Background(), []string{"-stories", "testdata/stories.json", "-station", path, "-out", out, "-dry-run"}, &output); err != nil {
		t.Fatal("legacy station required a save-time brief validation", err)
	}
	if got := readReport(t, out); got.Brief != station.Brief || got.Statistics.Failed != 0 {
		t.Fatal("legacy derivation changed", got.Brief, got.Statistics)
	}
}

func TestStationBriefUsesSaveNormalizationBeforeJudging(t *testing.T) {
	root := t.TempDir()
	station := domain.DefaultChannel()
	brief := domain.DefaultProducerBrief()
	brief.Persona.Archetype = " explainer "
	brief.Audience.Knowledge = " informed "
	brief.Audience.Wants = []string{" stay_current ", "stay_current"}
	brief.Mission.Statement = " Explain government decisions. "
	brief.Airtime["funding"] = " mention "
	station.ProducerBrief = &brief
	raw, err := json.Marshal(storyjudgeeval.Station(station))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "station.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	out := filepath.Join(root, "evaluation")
	if err := run(context.Background(), []string{"-stories", "testdata/stories.json", "-station", path, "-out", out, "-dry-run"}, &output); err != nil {
		t.Fatal(err)
	}
	report := readReport(t, out)
	normalized := domain.NextProducerBrief(station, brief)
	station.ProducerBrief = &normalized
	questions, _ := json.Marshal(storyjudgeeval.Requests(station, report.Stories))
	if report.Station == nil || report.Station.ProducerBrief == nil || domain.JSONHash(report.Station.ProducerBrief) != domain.JSONHash(&normalized) || report.RequestsSHA256 != storyjudgeeval.Digest(questions) || report.JudgeAirtime["funding"] != "mention" {
		t.Fatal("station-file inputs differed from the production save contract")
	}
}

func TestDollarBudgetParsingIsExact(t *testing.T) {
	for _, value := range []string{"", "0", "-1", "NaN", "0.0000001", "1000000000000000000000000"} {
		if _, err := budgetDollars(value); err == nil {
			t.Fatal("invalid budget was accepted", value)
		}
	}
	value, err := budgetDollars("1.234567")
	if err != nil || *value != 1234567 {
		t.Fatal("budget lost precision", value, err)
	}
}

func TestPricingRejectsInvalidOrDuplicateRates(t *testing.T) {
	rate := storyjudgeeval.FixtureRate()
	bad := rate
	bad.InputPerMillion = "-1"
	for _, item := range []struct {
		name     string
		settings usage.PricingSettings
	}{
		{"unversioned", usage.PricingSettings{}},
		{"invalid", usage.PricingSettings{Version: 1, Rates: []usage.Rate{bad}}},
		{"duplicate", usage.PricingSettings{Version: 1, Rates: []usage.Rate{rate, rate}}},
	} {
		t.Run(item.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "pricing.json")
			data, _ := json.Marshal(item.settings)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadPricing(path); err == nil {
				t.Fatal("invalid price configuration was accepted")
			}
		})
	}
}
