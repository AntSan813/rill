package main

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/usage"
)

func writerPolicyComparison(t *testing.T, policies ...string) string {
	t.Helper()
	comparison, _ := fixtureWriterComparison()
	raw, err := json.Marshal(comparison)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	for i, candidate := range document["writers"].([]any) {
		candidate.(map[string]any)["policy"] = policies[i]
	}
	path := filepath.Join(t.TempDir(), "comparison.json")
	writerTestJSON(t, path, document)
	return path
}

func TestWriterComparisonRejectsUnknownPolicy(t *testing.T) {
	path := writerPolicyComparison(t, "frozen", "guess")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var comparison writerComparison
	if err := json.Unmarshal(raw, &comparison); err != nil {
		t.Fatal(err)
	}
	if err := validateWriterComparison(comparison); err == nil || !strings.Contains(err.Error(), "policy") {
		t.Fatalf("unknown writer policy was accepted: %v", err)
	}
}

func TestWriterDryRunComparesFrozenAndCurrentPolicies(t *testing.T) {
	path, _ := writerTestInputs(t, 1)
	comparison := writerPolicyComparison(t, "frozen", "current")
	out := filepath.Join(t.TempDir(), "comparison")
	var output bytes.Buffer
	if err := runWriter(context.Background(), []string{"-inputs", path, "-comparison", comparison, "-out", out, "-dry-run"}, &output); err != nil {
		t.Fatal(err)
	}
	report := readWriterReport(t, out)
	if len(report.Observations) != 2 || len(report.Ledger) != 4 {
		t.Fatalf("policy variants did not run one pipeline each: %+v", report)
	}
	if report.Observations[0].MaxWords != 50 || report.Observations[1].MaxWords != 120 || report.Observations[0].SpecSHA256 == report.Observations[1].SpecSHA256 {
		t.Fatalf("current policy did not rebuild its frozen story through the production planner: %+v", report.Observations)
	}
	raw, err := os.ReadFile(filepath.Join(out, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"policy": "frozen"`, `"policy": "current"`, `"estimated_seconds":`, `"format":`, `"evidence": "thin"`, `"long_form": "not_permitted"`, `"shortlist_size":`, `"length_distribution":`, `"format_mix":`, `"estimated_cost_per_published_story_usd":`, `"estimated_cost_per_published_minute_usd":`} {
		if !bytes.Contains(raw, []byte(field)) {
			t.Errorf("report omitted %s", field)
		}
	}
}

func TestWriterCurrentPolicySkipsUnsupportedInputs(t *testing.T) {
	for name, input := range map[string]string{
		"frame":   `{"target":{"story":{"id":"frame-story"}},"max_words":50}`,
		"creator": `{"document":{"id":"authored-document"},"max_words":50}`,
	} {
		t.Run(name, func(t *testing.T) {
			path, inputs := writerTestInputs(t, 1)
			inputs.Inputs[0].Spec.Input = json.RawMessage(input)
			writerTestJSON(t, path, inputs)
			comparison := writerPolicyComparison(t, "current", "current")
			out := filepath.Join(t.TempDir(), "comparison")
			var output bytes.Buffer
			if err := runWriter(context.Background(), []string{"-inputs", path, "-comparison", comparison, "-out", out, "-dry-run"}, &output); err != nil {
				t.Fatal("unsupported inputs should be skipped without failing the comparison", err)
			}
			report := readWriterReport(t, out)
			if len(report.Observations) != 2 || len(report.Ledger) != 0 {
				t.Fatal("unsupported input dispatched a model", report)
			}
			raw, err := os.ReadFile(filepath.Join(out, "report.json"))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Count(raw, []byte(`"skip_reason": "unsupported_dialogue_input"`)) != 2 || bytes.Count(raw, []byte(`"skipped": true`)) != 2 {
				t.Fatal("inputs were not reported as skipped", string(raw))
			}
		})
	}
}

func TestWriterInputsAcceptFormatsPolicy(t *testing.T) {
	_, inputs := writerTestInputs(t, 1)
	inputs.Inputs[0].Spec.WritingEvidenceVersion = "formats-v1"
	raw, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := loadWriterInputs(raw)
	if err != nil || loaded.Inputs[0].Spec.WritingEvidenceVersion != "formats-v1" {
		t.Fatalf("read-compatible evaluator rejected a formats-v1 input: %v", err)
	}
	if !(editorial.DialogueSpec{WritingEvidenceVersion: "formats-v1"}).SupportsWritingPolicy() {
		t.Fatal("current worker does not execute the formats writing policy")
	}
}

func TestWriterFrozenFormatsPolicyExecutes(t *testing.T) {
	path, inputs := writerTestInputs(t, 1)
	inputs.Inputs[0].Spec.WritingEvidenceVersion = "formats-v1"
	writerTestJSON(t, path, inputs)
	out := filepath.Join(t.TempDir(), "comparison")
	var output bytes.Buffer
	if err := runWriter(context.Background(), []string{"-inputs", path, "-out", out, "-dry-run", "-transcripts"}, &output); err != nil {
		t.Fatal(err)
	}
	report := readWriterReport(t, out)
	if len(report.Ledger) != 4 || len(report.Observations) != 2 {
		t.Fatal("formats jobs did not dispatch one writer/reviewer per input", report)
	}
	for _, observation := range report.Observations {
		if observation.Skipped || !observation.Passed || !observation.FormatReasonPresent {
			t.Fatal("formats contract did not execute", observation)
		}
	}
	transcript, err := os.ReadFile(filepath.Join(out, "transcripts.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(transcript, []byte("Synthetic fixture format choice")) {
		t.Fatal("private transcript lost reason")
	}
	redacted, err := os.ReadFile(filepath.Join(out, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(redacted, []byte("Synthetic fixture format choice")) {
		t.Fatal("public report copied private reason")
	}
}

func TestWriterLengthFormatAndPublicationCostSummary(t *testing.T) {
	comparison, _ := fixtureWriterComparison()
	const variant = "fixture-low"
	report := writerReport{Candidates: comparison.Writers}
	for i, seconds := range []int{60, 120, 180, 240} {
		format := "two_host"
		if i%2 == 0 {
			format = "solo_reporter"
		}
		report.Observations = append(report.Observations, writerObservation{Variant: variant, Passed: true, Evidence: "rich", Weight: "segment", EstimatedSeconds: seconds, Format: format})
	}
	report.Observations = append(report.Observations,
		writerObservation{Variant: variant, Passed: true, Evidence: "thin", Weight: "mention", EstimatedSeconds: 40, Format: "two_host"},
		writerObservation{Variant: variant, Passed: false, Evidence: "rich", Weight: "segment", EstimatedSeconds: 600, Format: "two_host"},
		writerObservation{Variant: variant, Skipped: true})
	estimate, reported := 1.2, 1.0
	report.Ledger = []usage.Event{{Operation: usage.Operation{ResourceID: variant + "/a"}, EstimatedUSD: &estimate, ProviderReportedUSD: &reported}}
	report.summarize()
	stats := report.Statistics[0]
	if stats.Inputs != 7 || stats.Skipped != 1 || stats.Passed != 5 || stats.PassRate != 5.0/6 || len(stats.LengthDistribution) != 2 {
		t.Fatalf("skip and failed-script denominators are wrong: %+v", stats)
	}
	if got := stats.LengthDistribution[0]; got.Evidence != "rich" || got.Weight != "segment" || got.Published != 4 || got.MedianSeconds != 150 || got.P90Seconds != 240 {
		t.Fatalf("wrong length stratum: %+v", got)
	}
	if len(stats.FormatMix) != 2 || stats.FormatMix[0].Format != "solo_reporter" || stats.FormatMix[0].Published != 2 || stats.FormatMix[0].Share != .4 || stats.FormatMix[1].Share != .6 {
		t.Fatalf("failed script or skip polluted format mix: %+v", stats.FormatMix)
	}
	if stats.EstimatedCostPerPublishedStoryUSD == nil || math.Abs(*stats.EstimatedCostPerPublishedStoryUSD-.24) > 1e-12 || stats.EstimatedCostPerPublishedMinuteUSD == nil || math.Abs(*stats.EstimatedCostPerPublishedMinuteUSD-.1125) > 1e-12 || stats.ReportedCostPerPublishedStoryUSD == nil || *stats.ReportedCostPerPublishedStoryUSD != .2 || stats.ReportedCostPerPublishedMinuteUSD == nil || *stats.ReportedCostPerPublishedMinuteUSD != .09375 {
		t.Fatalf("wrong cost per eligible publication: %+v", stats)
	}
	report.summarize()
	if len(report.Statistics) != len(comparison.Writers) {
		t.Fatal("repeated summarization duplicated variants")
	}
	report.Ledger = append(report.Ledger, usage.Event{Operation: usage.Operation{ResourceID: variant + "/b"}})
	report.summarize()
	stats = report.Statistics[0]
	if stats.EstimatedSubtotalUSD == nil || stats.ReportedSubtotalUSD == nil || stats.EstimatedCostPerPublishedStoryUSD != nil || stats.EstimatedCostPerPublishedMinuteUSD != nil || stats.ReportedCostPerPublishedStoryUSD != nil || stats.ReportedCostPerPublishedMinuteUSD != nil {
		t.Fatal("missing attempt cost became a complete unit cost", stats)
	}
}

func TestWriterCountsMissingFormatsReasonsWithoutLeakingText(t *testing.T) {
	comparison, _ := fixtureWriterComparison()
	variant := comparison.Writers[0].ID
	report := writerReport{Candidates: comparison.Writers, Observations: []writerObservation{
		{Variant: variant, WritingPolicy: "formats-v1", Passed: true, FormatReasonPresent: false},
		{Variant: variant, WritingPolicy: "formats-v1", Passed: true, FormatReasonPresent: true},
		{Variant: variant, WritingPolicy: "formats-v1", Passed: false, FormatReasonPresent: false},
		{Variant: variant, WritingPolicy: "reporting-input-v2", Passed: true, FormatReasonPresent: false},
	}}
	report.summarize()
	if report.Statistics[0].MissingFormatReasons != 1 || report.Statistics[0].Passed != 3 {
		t.Fatal("missing reasons rejected paid scripts or were counted across legacy/rejected scripts", report.Statistics[0])
	}
}
