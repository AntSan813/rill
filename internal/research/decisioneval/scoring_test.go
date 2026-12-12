package decisioneval

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/decisions"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

func ptr[T any](value T) *T { return &value }

func TestScoringArithmeticConfidenceFailuresAndUnknownCost(t *testing.T) {
	labels := map[string]Label{"S01": {Worth: ptr(true)}, "S02": {Worth: ptr(false)}, "S03": {Worth: ptr(true)}, "S04": {Worth: ptr(true)}, "S05": {Worth: ptr(false)}}
	observations := []Observation{}
	for i, value := range []bool{true, true, false, false, false, true} {
		key := []string{"S01", "S02", "S03", "S04", "S05", "S06"}[i]
		answer := decisions.Answer{Kind: decisions.YesNo, Yes: ptr(value), Probability: ptr(0.9)}
		if i == 2 {
			answer.Probability, answer.Confidence = nil, ptr(0.5)
		}
		if i == 4 {
			answer.Probability = nil
		}
		item := Observation{Model: "fixture", Key: key, Task: "worth", Stage: "decision_newsworthy", LatencyMS: float64(i+1) * 10, Result: decisions.Result{Answers: map[string]decisions.Answer{"worth": answer}}}
		if i == 3 {
			item.Error = "malformed answer"
		}
		observations = append(observations, item)
	}
	events := []usage.Event{
		{Operation: usage.Operation{Model: "fixture", Stage: "decision_newsworthy"}, Attempt: 1, EstimatedUSD: ptr(0.000011), Admission: &usage.Admission{ChargedMicroUSD: ptr(usage.MicroUSD(11))}},
		{Operation: usage.Operation{Model: "fixture", Stage: "decision_newsworthy"}, Attempt: 2, Admission: &usage.Admission{ChargedMicroUSD: ptr(usage.MicroUSD(100))}},
		{Operation: usage.Operation{Model: "another", Stage: "decision_newsworthy"}, EstimatedUSD: ptr(20.0)},
	}
	stats := Summarize(observations, labels, events, 0.8)
	if len(stats) != 1 {
		t.Fatal(stats)
	}
	s := stats[0]
	if s.Metrics.Labeled != 5 || s.Metrics.TruePositive != 1 || s.Metrics.TrueNegative != 1 || s.Metrics.FalsePositive != 1 || s.Metrics.FalseNegative != 1 || s.Metrics.MissingPositive != 1 || s.Metrics.Accuracy == nil || *s.Metrics.Accuracy != 0.4 || *s.Metrics.Precision != 0.5 || math.Abs(*s.Metrics.Recall-1.0/3) > 1e-12 {
		t.Fatalf("incorrect confusion matrix: %+v", s.Metrics)
	}
	if s.Answers != 5 || s.Failed != 1 || s.ConfidenceAvailable != 4 || s.Confident != 3 || *s.MedianMS != 35 || *s.P95MS != 60 || s.Attempts != 2 || s.UnknownCost != 1 || s.KnownCostUSD == nil || *s.KnownCostUSD != 0.000011 || s.RetainedMicroUSD != 111 {
		t.Fatalf("incorrect operational arithmetic: %+v", s)
	}
	if observations[0].LatencyMS != 10 {
		t.Fatal("percentile mutated observations")
	}
	stats = Summarize([]Observation{{Model: "fixture", Task: "same_event", Result: decisions.Result{Answers: map[string]decisions.Answer{}}}}, nil, []usage.Event{{Operation: usage.Operation{Model: "fixture", Stage: "decision_same_story"}}}, 0.8)
	if stats[0].Metrics.Accuracy != nil || stats[0].Metrics.Precision != nil || stats[0].Metrics.Recall != nil || stats[0].KnownCostUSD != nil || stats[0].UnknownCost != 1 {
		t.Fatal("unlabelled or unknown costs became zero")
	}
}

func TestFrozenCasesRulesAndNoTopicGold(t *testing.T) {
	data, err := os.ReadFile("testdata/dataset.json")
	if err != nil {
		t.Fatal(err)
	}
	d, err := LoadDataset(data)
	if err != nil {
		t.Fatal(err)
	}
	topics := []domain.Topic{{Name: "Technology", Enabled: true}, {Name: "AI", Enabled: true, Keywords: []string{"ai"}}}
	at := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	cases := Cases(d, topics, at)
	if len(cases) != 14 {
		t.Fatal("missing decision task", len(cases))
	}
	for _, item := range cases {
		if err := item.Request.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	rules := Rules(d, topics)
	stats := Summarize(rules, nil, nil, 0.8)
	if len(stats) != 6 || *stats[1].MeanScore != 3 || stats[0].Metrics.Accuracy != nil || stats[3].Metrics.Accuracy != nil || stats[0].MedianMS != nil {
		t.Fatal("baseline or unlabelled tasks were misrepresented", stats)
	}
	var baseline, full *bool
	for _, observation := range rules {
		if observation.Key == "P01" && observation.Model == "rules" {
			baseline = observation.Result.Answers["same_event"].Yes
		}
		if observation.Key == "P01" && observation.Model == "rules_full_match" {
			full = observation.Result.Answers["same_event"].Yes
		}
	}
	if baseline == nil || !*baseline || full == nil || !*full {
		t.Fatal("baseline stopped matching identical long headlines")
	}
	d.Pairs[0].A.Title, d.Pairs[0].B.Title = "TypeScript 5.9.3", "TypeScript 5.9"
	for _, observation := range Rules(d, topics) {
		if observation.Key != "P01" {
			continue
		}
		if observation.Model == "rules" && !*observation.Result.Answers["same_event"].Yes {
			t.Fatal("threshold baseline added live matching guards")
		}
		if observation.Model == "rules_full_match" && *observation.Result.Answers["same_event"].Yes {
			t.Fatal("full matcher lost its minimum-token guard")
		}
	}
}

func TestFixtureTransportUsesBothAdaptersAndCannotReachNetwork(t *testing.T) {
	client, err := FixtureClient(FixtureAnswers)
	if err != nil {
		t.Fatal(err)
	}
	d := Dataset{Stories: []Story{{Key: "S01", Title: "Synthetic news"}}, Pairs: []Pair{{Key: "P01", A: Story{Title: "Synthetic news"}, B: Story{Title: "Synthetic news"}}}}
	topics := []domain.Topic{}
	for _, name := range domain.DefaultChannel().Labels {
		topics = append(topics, domain.Topic{Name: name, Enabled: true})
	}
	cases := Cases(d, topics, time.Now())
	for _, model := range []string{providers.JevModel, providers.LunaModel, providers.HaikuModel} {
		p, err := providers.NewDecisionProvider(providers.DecisionConfig{Model: model, Key: "fixture"}, client)
		if err != nil {
			t.Fatal(err)
		}
		results := Run(context.Background(), p, "ai-tech", cases, time.Second)
		if len(results) != 5 {
			t.Fatal("fixture omitted a task")
		}
		for _, result := range results {
			if result.Error != "" || result.Result.Usage == nil {
				t.Fatal(result)
			}
		}
	}
	request, _ := http.NewRequest(http.MethodPost, "https://example.com/unexpected", strings.NewReader(`{}`))
	if _, err := client.Do(request); err == nil {
		t.Fatal("fixture transport allowed an unsupported endpoint")
	}
}

func TestReportDisclosesSyntheticResultsMissingGoldAndUnknownCosts(t *testing.T) {
	r := Report{DryRun: true, Threshold: 0.8, Statistics: []Statistics{{Model: "fixture", Task: "topics", UnknownCost: 1}}}
	text := r.Markdown()
	for _, expected := range []string{"Dry run", "no model requests", "no numeric-score or topic labels", "N/A", "Unknown costs", "seven-day window"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("report omitted %s", expected)
		}
	}
	encoded, _ := json.Marshal(r)
	if !strings.Contains(string(encoded), `"known_cost_usd":null`) {
		t.Fatal("unknown JSON cost became zero")
	}
}

func TestDatasetRejectsDuplicateAndInvalidKeys(t *testing.T) {
	for _, data := range []string{`{}`, `{"stories":[{"key":"S01","title":"A"},{"key":"S01","title":"B"}],"pairs":[{"key":"P01","a":{"title":"A"},"b":{"title":"B"}}]}`, `{"stories":[{"key":"P01","title":"A"}],"pairs":[{"key":"P01","a":{"title":"A"},"b":{"title":"B"}}]}`} {
		if _, err := LoadDataset([]byte(data)); err == nil {
			t.Fatal("invalid dataset was accepted")
		}
	}
	if ValidateLabels(Dataset{}, map[string]Label{"S01": {}}) == nil {
		t.Fatal("mismatched labels were accepted")
	}
}
