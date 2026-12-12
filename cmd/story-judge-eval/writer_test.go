package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func writerTestInputs(t *testing.T, count int) (string, writerInputs) {
	t.Helper()
	inputs := writerInputs{Version: 1, Inputs: []writerInput{}}
	for i := 0; i < count; i++ {
		id := "case-" + strings.Repeat("x", i+1)
		inputs.Inputs = append(inputs.Inputs, writerInput{ID: id, Spec: editorial.DialogueSpec{Channel: domain.DefaultChannel(), Input: json.RawMessage(`{"story":{"id":"PRIVATE-STORY-ID","sources":[{"id":"7dc91e2623da987c0af04aa8","excerpt":"PRIVATE-SOURCE-CONTENT must never be exported"}]}}`), CitationIDs: []string{"7dc91e2623da987c0af04aa8"}, MaxWords: 50, Instructions: "PRIVATE-WRITER-INSTRUCTIONS: use only supplied evidence; exact citations are metadata.", ReviewInstructions: "PRIVATE-CHECKER-INSTRUCTIONS: reject unsupported claims.", StoryID: "PRIVATE-STORY-ID", WritingEvidenceVersion: editorial.WritingPolicyVersion}})
	}
	path := filepath.Join(t.TempDir(), "private-inputs.json")
	writerTestJSON(t, path, inputs)
	return path, inputs
}
func writerTestJSON(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
func readWriterReport(t *testing.T, out string) writerReport {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(out, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"PRIVATE-SOURCE-CONTENT", "PRIVATE-STORY-ID", "PRIVATE-WRITER-INSTRUCTIONS", "PRIVATE-CHECKER-INSTRUCTIONS", "7dc91e2623da987c0af04aa8"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("redacted report exported private inputs", secret)
		}
	}
	var report writerReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestWriterDryRunPinsTwoEffortsAndCheckerAndPreservesPrivateInputs(t *testing.T) {
	path, _ := writerTestInputs(t, 2)
	out := filepath.Join(t.TempDir(), "comparison")
	var output bytes.Buffer
	if err := run(context.Background(), []string{"-mode", "writer", "-inputs", path, "-out", out, "-dry-run"}, &output); err != nil {
		t.Fatal(err)
	}
	report := readWriterReport(t, out)
	if !report.DryRun || len(report.Observations) != 4 || len(report.Ledger) != 8 || len(report.Statistics) != 2 || report.Reviewer.Effort != "low" || len(report.InputsSHA256) != 64 || len(report.ComparisonSHA256) != 64 || len(report.FixturesSHA256) != 64 {
		t.Fatalf("missing frozen settings, input hashes or attempts: %+v", report)
	}
	byCase := map[string]string{}
	for _, observation := range report.Observations {
		if !observation.Passed || observation.Words < 1 || observation.Words > observation.MaxWords || observation.VisibleOutputTokens != observation.MaxWords*2+1024 {
			t.Fatalf("invalid composition metrics: %+v", observation)
		}
		if previous := byCase[observation.InputID]; previous != "" && previous != observation.SpecSHA256 {
			t.Fatal("candidate saw a different frozen input", observation)
		}
		byCase[observation.InputID] = observation.SpecSHA256
	}
	for _, stats := range report.Statistics {
		if stats.Inputs != 2 || stats.Passed != 2 || stats.PassRate != 1 || stats.Attempts != 4 || stats.MeanPassedWords == nil || stats.MeanLatencyMS == nil || stats.EstimatedSubtotalUSD == nil || stats.ReportedSubtotalUSD == nil || stats.UnknownEstimatedCost != 0 || stats.UnknownReportedCost != 0 || *stats.EstimatedSubtotalUSD != 0.00064 || *stats.ReportedSubtotalUSD != 0.0006 {
			t.Fatalf("acceptance/cost metrics wrong: %+v", stats)
		}
	}
	for _, event := range report.Ledger {
		if event.Admission == nil || event.Admission.State != "settled" || event.Admission.PayerID != "platform" || event.Tokens == nil || event.Rate == nil || event.StationID != "writer-eval" {
			t.Fatalf("attempt bypassed ledger/admission: %+v", event)
		}
	}
	if !strings.Contains(output.String(), "synthetic") || !strings.Contains(output.String(), "100.0% (2/2)") || !strings.Contains(output.String(), "Provider reported") {
		t.Fatal("summary omitted measured metrics", output.String())
	}
	if _, err := os.Stat(filepath.Join(out, "transcripts.jsonl")); !os.IsNotExist(err) {
		t.Fatal("transcripts were written without opt-in", err)
	}
	raw, err := os.ReadFile(filepath.Join(out, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("transcripts_sha256")) || strings.Contains(output.String(), "Private transcripts.jsonl") {
		t.Fatal("default report advertises private transcripts")
	}
	db, err := store.Open(filepath.Join(out, "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stories, err := db.Stories(context.Background())
	if err != nil || len(stories) != 0 {
		t.Fatal("comparison persisted private reporting into ledger DB", stories, err)
	}
	if err := run(context.Background(), []string{"-mode=writer", "-inputs", path, "-out", out, "-dry-run"}, &output); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatal("comparison overwrote previous evidence", err)
	}
}

func TestWriterTranscriptsOptInWritesPrivateFinalDialogueAndPinsHash(t *testing.T) {
	path, _ := writerTestInputs(t, 2)
	out := filepath.Join(t.TempDir(), "comparison")
	var output bytes.Buffer
	if err := runWriter(context.Background(), []string{"-inputs", path, "-out", out, "-dry-run", "-transcripts"}, &output); err != nil {
		t.Fatal(err)
	}
	report := readWriterReport(t, out)
	transcriptPath := filepath.Join(out, "transcripts.jsonl")
	info, err := os.Stat(transcriptPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("transcripts must use mode 0600", info, err)
	}
	info, err = os.Stat(out)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("output directory must use mode 0700", info, err)
	}
	raw, err := os.ReadFile(transcriptPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"PRIVATE-SOURCE-CONTENT", "PRIVATE-STORY-ID", "PRIVATE-WRITER-INSTRUCTIONS", "PRIVATE-CHECKER-INSTRUCTIONS"} {
		if bytes.Contains(raw, []byte(private)) {
			t.Fatal("transcripts copied private inputs", private)
		}
	}
	if !bytes.HasSuffix(raw, []byte("\n")) {
		t.Fatal("transcripts must end each case with a newline")
	}
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	if len(lines) != 4 {
		t.Fatalf("got %d transcript lines, want two variants times two inputs", len(lines))
	}
	for i, line := range lines {
		var record struct {
			Variant    string             `json:"variant"`
			InputID    string             `json:"input_id"`
			SpecSHA256 string             `json:"spec_sha256"`
			Passed     bool               `json:"passed"`
			Error      string             `json:"error"`
			Words      int                `json:"words"`
			Dialogue   providers.Dialogue `json:"dialogue"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		observation := report.Observations[i]
		if record.Variant != observation.Variant || record.InputID != observation.InputID || record.SpecSHA256 != observation.SpecSHA256 || !record.Passed || record.Error != "" || record.Words != observation.Words || len(record.Dialogue.Turns) != observation.Turns || spokenWords(record.Dialogue.Turns) != observation.Words {
			t.Fatalf("transcript does not match finished case: %+v / %+v", record, observation)
		}
	}
	rawReport, err := os.ReadFile(filepath.Join(out, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pin struct {
		TranscriptsSHA256 string `json:"transcripts_sha256"`
	}
	if err := json.Unmarshal(rawReport, &pin); err != nil {
		t.Fatal(err)
	}
	if pin.TranscriptsSHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) {
		t.Fatal("report does not pin the exact private transcript bytes", pin.TranscriptsSHA256)
	}
	if !strings.Contains(output.String(), "Private transcripts.jsonl contains generated dialogue.") {
		t.Fatal("Markdown summary omitted the private transcript note", output.String())
	}
}

func TestWriterCitationNegativeControlCorrectsOnceAndRejectsRepeatedLeak(t *testing.T) {
	path, inputs := writerTestInputs(t, 1)
	comparison, _ := fixtureWriterComparison()
	fixtureData, err := defaultWriterFixtures(inputs, comparison)
	if err != nil {
		t.Fatal(err)
	}
	var fixtures map[string][]writerFixtureStep
	if err := json.Unmarshal(fixtureData, &fixtures); err != nil {
		t.Fatal(err)
	}
	for i, candidate := range comparison.Writers {
		key := candidate.ID + "/" + inputs.Inputs[0].ID
		steps := fixtures[key]
		var dialogue providers.Dialogue
		if err := json.Unmarshal(steps[0].Output, &dialogue); err != nil {
			t.Fatal(err)
		}
		dialogue.Turns[0].Text += " [7dc91e2623da987c0af04aa8]"
		bad, _ := json.Marshal(dialogue)
		revision := steps[0]
		steps[0].Output = bad
		if i == 0 {
			fixtures[key] = []writerFixtureStep{steps[0], revision, steps[1]}
		} else {
			fixtures[key] = []writerFixtureStep{steps[0], steps[0]}
		}
	}
	fixturePath := filepath.Join(t.TempDir(), "negative-controls.json")
	writerTestJSON(t, fixturePath, fixtures)
	out := filepath.Join(t.TempDir(), "comparison")
	var output bytes.Buffer
	err = runWriter(context.Background(), []string{"-inputs", path, "-out", out, "-dry-run", "-fixtures", fixturePath}, &output)
	if err == nil || !strings.Contains(err.Error(), "1 failed pipelines") {
		t.Fatal("repeated spoken ID passed or corrective branch failed", err)
	}
	report := readWriterReport(t, out)
	if len(report.Ledger) != 5 || !report.Observations[0].Passed || report.Observations[1].Passed || report.Observations[1].Error != "invalid_draft_or_provider_refusal" || report.Statistics[0].PassRate != 1 || report.Statistics[1].PassRate != 0 {
		t.Fatalf("bounded correction changed: %+v", report)
	}
	for _, event := range report.Ledger {
		if strings.HasPrefix(event.ResourceID, "fixture-none/") && (event.Stage == "editorial_review" || event.Stage == "reviewer") {
			t.Fatal("checker approved an invalid revision", event)
		}
	}
}

func TestWriterTranscriptsKeepCheckerRejectedRevision(t *testing.T) {
	path, inputs := writerTestInputs(t, 1)
	comparison, _ := fixtureWriterComparison()
	fixtureData, err := defaultWriterFixtures(inputs, comparison)
	if err != nil {
		t.Fatal(err)
	}
	var fixtures map[string][]writerFixtureStep
	if err := json.Unmarshal(fixtureData, &fixtures); err != nil {
		t.Fatal(err)
	}
	key := comparison.Writers[0].ID + "/" + inputs.Inputs[0].ID
	steps := fixtures[key]
	var revised providers.Dialogue
	if err := json.Unmarshal(steps[0].Output, &revised); err != nil {
		t.Fatal(err)
	}
	revised.Turns[0].Text = "Revised synthetic statement for private review."
	revision := steps[0]
	revision.Output, err = json.Marshal(revised)
	if err != nil {
		t.Fatal(err)
	}
	rejected := steps[1]
	rejected.Output = json.RawMessage(`{"approved":false,"issues":["PRIVATE-CHECKER-OBJECTION"]}`)
	fixtures[key] = []writerFixtureStep{steps[0], rejected, revision, rejected}
	fixturePath := filepath.Join(t.TempDir(), "rejected.json")
	writerTestJSON(t, fixturePath, fixtures)
	out := filepath.Join(t.TempDir(), "comparison")
	var output bytes.Buffer
	err = runWriter(context.Background(), []string{"-inputs", path, "-out", out, "-dry-run", "-fixtures", fixturePath, "-transcripts"}, &output)
	if err == nil || !strings.Contains(err.Error(), "1 failed pipelines") {
		t.Fatal("checker rejection should still report a failed pipeline", err)
	}
	report := readWriterReport(t, out)
	if len(report.Ledger) != 6 || report.Observations[0].Error != "review_rejected" {
		t.Fatalf("fixture did not reach the final checker rejection: %+v", report)
	}
	raw, err := os.ReadFile(filepath.Join(out, "transcripts.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	if len(lines) != 2 || bytes.Contains(raw, []byte("PRIVATE-CHECKER-OBJECTION")) {
		t.Fatal("transcripts omitted a case or copied checker objections", string(raw))
	}
	var record struct {
		Passed   bool               `json:"passed"`
		Error    string             `json:"error"`
		Dialogue providers.Dialogue `json:"dialogue"`
	}
	if err := json.Unmarshal(lines[0], &record); err != nil {
		t.Fatal(err)
	}
	if record.Passed || record.Error != "review_rejected" || len(record.Dialogue.Turns) != len(revised.Turns) || record.Dialogue.Turns[0].Text != revised.Turns[0].Text {
		t.Fatalf("checker-rejected final revision was not retained: %+v", record)
	}
}

func TestWriterTranscriptsRefuseExistingOutput(t *testing.T) {
	path, _ := writerTestInputs(t, 1)
	for _, optIn := range []bool{false, true} {
		t.Run(fmt.Sprintf("opt-in=%t", optIn), func(t *testing.T) {
			out := t.TempDir()
			transcriptPath := filepath.Join(out, "transcripts.jsonl")
			if err := os.WriteFile(transcriptPath, []byte("existing private transcript\n"), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"-inputs", path, "-out", out, "-dry-run"}
			if optIn {
				args = append(args, "-transcripts")
			}
			var output bytes.Buffer
			if err := runWriter(context.Background(), args, &output); err == nil || !strings.Contains(err.Error(), "already exists") {
				t.Fatal("existing transcripts did not refuse the run", err)
			}
			raw, err := os.ReadFile(transcriptPath)
			if err != nil || string(raw) != "existing private transcript\n" {
				t.Fatal("existing transcripts were changed", string(raw), err)
			}
			entries, err := os.ReadDir(out)
			if err != nil || len(entries) != 1 {
				t.Fatal("refused run wrote other output", entries, err)
			}
		})
	}
}

func TestWriterLiveRequiresExplicitConsentBudgetAndValidFrozenInputsBeforeLedger(t *testing.T) {
	path, inputs := writerTestInputs(t, 1)
	comparison, config := fixtureWriterComparison()
	comparisonPath := filepath.Join(t.TempDir(), "comparison.json")
	writerTestJSON(t, comparisonPath, comparison)
	invalidInputs := inputs
	invalidInputs.Inputs = append(invalidInputs.Inputs, invalidInputs.Inputs[0])
	badPath := filepath.Join(t.TempDir(), "bad-inputs.json")
	writerTestJSON(t, badPath, invalidInputs)
	for _, item := range []struct {
		name, want string
		args       []string
	}{
		{"no live flag", "explicit live flag", []string{}},
		{"both flags", "exactly one", []string{"-live", "-dry-run"}},
		{"no budget", "positive dollar", []string{"-live", "-comparison", comparisonPath}},
		{"zero budget", "positive dollar", []string{"-live", "-comparison", comparisonPath, "-budget-usd", "0"}},
		{"no comparison", "comparison file", []string{"-live", "-budget-usd", "1"}},
		{"live fixtures", "fixtures requires", []string{"-live", "-fixtures", "missing.json"}},
		{"duplicate input", "invalid frozen input", []string{"-dry-run", "-inputs", badPath}},
		{"long timeout", "ten minutes", []string{"-dry-run", "-timeout", "11m"}},
	} {
		t.Run(item.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "comparison")
			args := append([]string{"-inputs", path, "-out", out}, item.args...)
			var output bytes.Buffer
			err := runWriterWithConfig(context.Background(), args, &output, config)
			if err == nil || !strings.Contains(err.Error(), item.want) {
				t.Fatal("invalid request was accepted", err)
			}
			if _, err := os.Stat(filepath.Join(out, "usage.sqlite")); !os.IsNotExist(err) {
				t.Fatal("invalid request opened ledger", err)
			}
		})
	}
	comparison.Writers[0].Settings.Effort = "unbounded"
	writerTestJSON(t, comparisonPath, comparison)
	out := filepath.Join(t.TempDir(), "comparison")
	var output bytes.Buffer
	if err := runWriterWithConfig(context.Background(), []string{"-inputs", path, "-out", out, "-live", "-comparison", comparisonPath, "-budget-usd", "1"}, &output, config); err == nil || !strings.Contains(err.Error(), "effort") {
		t.Fatal("invalid effort reached pipeline", err)
	}
	if _, err := os.Stat(filepath.Join(out, "usage.sqlite")); !os.IsNotExist(err) {
		t.Fatal("invalid effort opened ledger")
	}
}

func TestWriterLiveAdmissionBlocksUnpricedAndExhaustedBeforeGeneration(t *testing.T) {
	path, inputs := writerTestInputs(t, 1)
	comparison, config := fixtureWriterComparison()
	comparisonPath := filepath.Join(t.TempDir(), "comparison.json")
	writerTestJSON(t, comparisonPath, comparison)
	pricesPath := filepath.Join(t.TempDir(), "prices.json")
	writerTestJSON(t, pricesPath, usage.PricingSettings{Version: 1, Rates: fixtureWriterRates(comparison)})
	for _, item := range []struct{ name, budget, pricing string }{
		{"unpriced", "1", ""}, {"exhausted", "0.000001", pricesPath},
	} {
		t.Run(item.name, func(t *testing.T) {
			fixtureData, err := defaultWriterFixtures(inputs, comparison)
			if err != nil {
				t.Fatal(err)
			}
			client, err := writerFixtureClient(fixtureData)
			if err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "comparison")
			args := []string{"-inputs", path, "-out", out, "-live", "-comparison", comparisonPath, "-budget-usd", item.budget}
			if item.pricing != "" {
				args = append(args, "-pricing", item.pricing)
			}
			var output bytes.Buffer
			err = runWriterWithClient(context.Background(), args, &output, config, client)
			if err == nil || !strings.Contains(err.Error(), "2 failed pipelines") {
				t.Fatal("unsafe attempt escaped admission", err)
			}
			report := readWriterReport(t, out)
			if len(report.Ledger) != 0 || report.Statistics[0].PassRate != 0 || report.Statistics[1].PassRate != 0 {
				t.Fatalf("blocked model recorded a dispatch: %+v", report)
			}
			if len(client.Transport.(*writerFixtureTransport).next) != 0 {
				t.Fatal("admission failure dispatched generation")
			}
		})
	}
}

func TestWriterUnknownCostsRemainUnknownAndReportedCostIsSeparate(t *testing.T) {
	comparison, _ := fixtureWriterComparison()
	zero, estimate, reported := 0.0, 0.2, 0.3
	report := writerReport{Candidates: comparison.Writers, Observations: []writerObservation{{Variant: "fixture-low", Passed: true, Words: 20, LatencyMS: 100}, {Variant: "fixture-low", Error: "failed", LatencyMS: 300}}, Ledger: []usage.Event{{Operation: usage.Operation{ResourceID: "fixture-low/a"}, EstimatedUSD: &estimate, ProviderReportedUSD: &reported}, {Operation: usage.Operation{ResourceID: "fixture-low/b"}}, {Operation: usage.Operation{ResourceID: "fixture-none/a"}, EstimatedUSD: &zero}}}
	report.summarize()
	stats := report.Statistics[0]
	if stats.PassRate != .5 || stats.MeanLatencyMS == nil || *stats.MeanLatencyMS != 200 || stats.MeanPassedWords == nil || *stats.MeanPassedWords != 20 || stats.EstimatedSubtotalUSD == nil || *stats.EstimatedSubtotalUSD != .2 || stats.ReportedSubtotalUSD == nil || *stats.ReportedSubtotalUSD != .3 || stats.UnknownEstimatedCost != 1 || stats.UnknownReportedCost != 1 {
		t.Fatalf("costs/failures collapsed to zero: %+v", stats)
	}
	if report.Statistics[1].ReportedSubtotalUSD != nil || report.Statistics[1].EstimatedSubtotalUSD == nil || *report.Statistics[1].EstimatedSubtotalUSD != 0 {
		t.Fatal("reported unknown became known zero", report.Statistics[1])
	}
}

func TestWriterLiveMetadataPreflightRejectsUnsupportedEffortBeforeLedger(t *testing.T) {
	path, inputs := writerTestInputs(t, 1)
	comparison, config := fixtureWriterComparison()
	data, err := defaultWriterFixtures(inputs, comparison)
	if err != nil {
		t.Fatal(err)
	}
	comparisonPath := filepath.Join(t.TempDir(), "comparison.json")
	pricePath := filepath.Join(t.TempDir(), "prices.json")
	writerTestJSON(t, pricePath, usage.PricingSettings{Version: 1, Rates: fixtureWriterRates(comparison)})
	for _, unsupported := range []bool{true, false} {
		comparison.Writers[0].Settings.Effort = "low"
		if unsupported {
			comparison.Writers[0].Settings.Effort = "medium"
		}
		writerTestJSON(t, comparisonPath, comparison)
		client, err := writerFixtureClient(data)
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "comparison")
		var output bytes.Buffer
		err = runWriterWithClient(context.Background(), []string{"-inputs", path, "-comparison", comparisonPath, "-out", out, "-live", "-budget-usd", "1", "-pricing", pricePath}, &output, config, client)
		if unsupported {
			if err == nil || !strings.Contains(err.Error(), "does not support medium") {
				t.Fatal("unsupported live compatible effort was accepted", err)
			}
			if _, err := os.Stat(filepath.Join(out, "usage.sqlite")); !os.IsNotExist(err) {
				t.Fatal("unsupported effort opened ledger")
			}
			if len(client.Transport.(*writerFixtureTransport).next) != 0 {
				t.Fatal("unsupported effort dispatched generation")
			}
		} else {
			if err != nil {
				t.Fatal("supported live effort could not pass metadata preflight with fixture transport", err)
			}
			report := readWriterReport(t, out)
			if report.DryRun || len(report.Ledger) != 4 || report.Statistics[0].PassRate != 1 {
				t.Fatal("supported live-shaped fixture lost measured results", report)
			}
		}
	}
}
