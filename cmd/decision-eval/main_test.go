package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/research/decisioneval"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func fixtureArgs(out string) []string {
	return []string{"-dataset", "../../internal/research/decisioneval/testdata/dataset.json", "-labels", "../../internal/research/decisioneval/testdata/labels.md", "-out", out, "-as-of", "2026-10-08T12:00:00Z", "-dry-run"}
}

func TestDryComparisonRunsAllModelsWithExactLedgerAndUnlabelledItems(t *testing.T) {
	t.Setenv("FINALFM_PROVIDER_KEY_OPENROUTER", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	out := filepath.Join(t.TempDir(), "comparison")
	var output bytes.Buffer
	if err := run(context.Background(), fixtureArgs(out), &output); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "answers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report decisioneval.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if !report.DryRun || len(report.Cases) != 14 || len(report.Ledger) != 42 || len(report.Observations) != 58 || len(report.Statistics) != 21 || report.Labels["S03"].Worth != nil || report.Labels["S03"].Breaking != nil || len(report.DatasetSHA256) != 64 || len(report.QuestionsSHA256) != 64 || len(report.FixtureSHA256) != 64 {
		t.Fatalf("comparison omitted data: cases=%d events=%d observations=%d stats=%d", len(report.Cases), len(report.Ledger), len(report.Observations), len(report.Statistics))
	}
	for _, event := range report.Ledger {
		if event.Admission == nil || event.Admission.State != "settled" || event.Admission.PayerID != "platform" || event.Rate == nil || !strings.Contains(event.Rate.Source, "2026-10-08") || event.EstimatedUSD == nil || event.Tokens == nil || !strings.HasPrefix(event.Stage, "decision_") {
			t.Fatalf("missing admission, price or usage: %+v", event)
		}
	}
	for _, stats := range report.Statistics {
		if stats.Task == "worth" && stats.Metrics.Labeled != 2 {
			t.Fatal("unlabelled story affected accuracy", stats)
		}
		if stats.Model == providers.LunaModel && stats.ConfidenceAvailable != 0 {
			t.Fatal("chat confidence was invented")
		}
	}
	db, err := store.Open(filepath.Join(out, "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	events, err := db.UsageEvents(context.Background(), report.At, "")
	if err != nil || len(events) != 42 {
		t.Fatal("raw output differs from persisted ledger", len(events), err)
	}
	policy, _ := db.ProductionPolicy(context.Background())
	if policy.Limits == nil || !policy.Limits.Valid() {
		t.Fatal("comparison bypassed dollar admission")
	}
	markdown, err := os.ReadFile(filepath.Join(out, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(markdown), "Dry run") || !strings.Contains(string(markdown), providers.HaikuModel) {
		t.Fatal("report omitted a comparison model")
	}
	if err := run(context.Background(), fixtureArgs(out), &output); err == nil {
		t.Fatal("comparison overwrote previous results")
	}
}

func TestComparisonRejectsLabelsAndLiveConfigBeforeOpeningLedger(t *testing.T) {
	t.Setenv("FINALFM_PROVIDER_KEY_OPENROUTER", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	root := t.TempDir()
	labelPath := filepath.Join(root, "labels.md")
	if err := os.WriteFile(labelPath, []byte("- [x] S01 Worth a segment\n- [x] S01 Skip it"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		name     string
		args     []string
		contains string
	}{
		{"conflicting_labels", []string{"-dataset", "../../internal/research/decisioneval/testdata/dataset.json", "-labels", labelPath, "-out", filepath.Join(root, "bad-labels"), "-dry-run"}, "conflicting ticks"},
		{"no_live_key", fixtureArgs(filepath.Join(root, "live"))[:8], "FINALFM_PROVIDER_KEY_OPENROUTER"},
		{"duplicate_models", append(fixtureArgs(filepath.Join(root, "duplicates")), "-models", "jev,typesafe/jev-1.13"), "distinct"},
		{"bad_threshold", append(fixtureArgs(filepath.Join(root, "threshold")), "-confidence", "NaN"), "confidence"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			var output bytes.Buffer
			err := run(context.Background(), fixture.args, &output)
			if err == nil || !strings.Contains(err.Error(), fixture.contains) {
				t.Fatalf("wrong validation failure: %v", err)
			}
		})
	}
	for _, name := range []string{"bad-labels", "live", "duplicates", "threshold"} {
		if _, err := os.Stat(filepath.Join(root, name, "usage.sqlite")); !os.IsNotExist(err) {
			t.Fatal("invalid comparison opened a ledger")
		}
	}
}

func TestComparisonSelectedModelAndSavedPriceOverrides(t *testing.T) {
	t.Setenv("DECISION_MODEL", "luna")
	root := t.TempDir()
	pricingPath := filepath.Join(root, "pricing.json")
	info := providers.DecisionModels()[1]
	pricing := usage.PricingSettings{Version: 1, Rates: []usage.Rate{{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "2", OutputPerMillion: "3", CachedInputPerMillion: "1", Source: "Explicit fixture override"}}}
	data, _ := json.Marshal(map[string]any{"settings": pricing})
	if err := os.WriteFile(pricingPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "comparison")
	args := append(fixtureArgs(out), "-models", "selected", "-pricing", pricingPath)
	var output bytes.Buffer
	if err := run(context.Background(), args, &output); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(out, "answers.json"))
	var report decisioneval.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Ledger) != 14 {
		t.Fatal("configuration selection ran another model")
	}
	for _, event := range report.Ledger {
		if event.Model != providers.LunaModel || event.Rate.InputPerMillion != "2" || event.EstimatedUSD == nil || *event.EstimatedUSD != 0.00112 {
			t.Fatalf("saved rates did not reach admission/settlement: %+v", event)
		}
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

func TestComparisonWritesFailedDecisionsAndUnknownCosts(t *testing.T) {
	root := t.TempDir()
	fixturesPath := filepath.Join(root, "failed-fixtures.json")
	var fixtures map[string]map[string]json.RawMessage
	if err := json.Unmarshal(decisioneval.FixtureAnswers, &fixtures); err != nil {
		t.Fatal(err)
	}
	fixtures[providers.LunaModel]["decision_newsworthy"] = json.RawMessage(`{"choices":[]}`)
	data, _ := json.Marshal(fixtures)
	if err := os.WriteFile(fixturesPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "comparison")
	var output bytes.Buffer
	err := run(context.Background(), append(fixtureArgs(out), "-models", "luna", "-fixtures", fixturesPath), &output)
	if err == nil || !strings.Contains(err.Error(), "3 failed calls") {
		t.Fatal("failed decisions were reported as a successful comparison", err)
	}
	data, err = os.ReadFile(filepath.Join(out, "answers.json"))
	if err != nil {
		t.Fatal("failed comparison lost raw evidence", err)
	}
	var report decisioneval.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Ledger) != 14 || len(report.Observations) != 30 {
		t.Fatal("failed comparison lost tasks or ledger rows")
	}
	for _, stats := range report.Statistics {
		if stats.Model == providers.LunaModel && stats.Task == "worth" {
			if stats.Failed != 3 || stats.UnknownCost != 3 || stats.KnownCostUSD != nil || stats.Metrics.Accuracy == nil || *stats.Metrics.Accuracy != 0 || stats.RetainedMicroUSD <= 0 {
				t.Fatalf("failed answers or charges were fabricated: %+v", stats)
			}
		}
	}
}
