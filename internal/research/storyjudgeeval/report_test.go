package storyjudgeeval

import (
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

func judgment(id, weight string, fit bool) Observation {
	return Observation{ID: id, Judgment: &domain.StoryJudgment{Fit: fit, Weight: weight, Kind: "news", Reason: "Fixture"}}
}

func TestSummaryMeasuresEffectiveWeightAndFailedLabels(t *testing.T) {
	observations := []Observation{
		judgment("correct", "skip", true),
		judgment("minor", "segment", true),
		judgment("off-brief", "deep", false),
		judgment("undervalued", "skip", true),
		{ID: "failed", Error: "provider failed"},
		judgment("unlabelled", "deep", true),
	}
	ratings := map[string]string{"correct": "skip", "minor": "mention", "off-brief": "segment", "undervalued": "deep", "failed": "segment"}
	stats := Summarize(observations, ratings, nil)
	if stats.Labeled != 5 || stats.Answered != 5 || stats.Failed != 1 || stats.ExactMatches != 1 || stats.ExactAgreement == nil || *stats.ExactAgreement != 0.2 {
		t.Fatalf("agreement excluded failures or included unlabelled stories: %+v", stats)
	}
	if len(stats.FalseSkips) != 2 || stats.FalseSkips[0] != "off-brief" || stats.FalseSkips[1] != "undervalued" || stats.ConfusionMatrix["segment"]["skip"] != 1 || stats.ConfusionMatrix["segment"]["failed"] != 1 || stats.ConfusionMatrix["mention"]["segment"] != 1 {
		t.Fatalf("false skips or confusion matrix changed: %+v", stats)
	}
}

func TestSummaryKeepsUnknownCostsSeparateFromKnownAndRetained(t *testing.T) {
	known := 0.00012
	charge := usage.MicroUSD(120)
	retained := usage.MicroUSD(300)
	ledger := []usage.Event{
		{EstimatedUSD: &known, Admission: &usage.Admission{ChargedMicroUSD: &charge}},
		{Admission: &usage.Admission{ChargedMicroUSD: &retained}},
		{},
	}
	stats := Summarize(nil, nil, ledger)
	if stats.Attempts != 3 || stats.UnknownCost != 2 || stats.KnownCostUSD == nil || *stats.KnownCostUSD != known || stats.RetainedMicroUSD != 420 || stats.ExactAgreement != nil {
		t.Fatalf("unknown cost became zero or a retained charge became realized cost: %+v", stats)
	}
	stats = Summarize(nil, nil, ledger[1:])
	if stats.KnownCostUSD != nil || stats.UnknownCost != 2 || stats.RetainedMicroUSD != 300 {
		t.Fatalf("all-unknown costs acquired a zero subtotal: %+v", stats)
	}
}

func TestReportIncludesEveryStoryAndSyntheticQualification(t *testing.T) {
	stories := testStories()
	stories[0].Title = "Research | report"
	observations := []Observation{judgment("s1", "segment", false), {ID: "s2", Model: "fake", Error: "No response"}}
	report := Report{DryRun: true, Stories: stories, Observations: observations, Ratings: map[string]string{"s1": "segment"}, Statistics: Summarize(observations, map[string]string{"s1": "segment"}, nil)}
	markdown := report.Markdown()
	for _, text := range []string{"synthetic", "do not measure model quality", "Research \\| report", "No response", "| segment | 1 | 0 | 0 | 0 | 0 |", "Exact agreement: 0.0% (0/1)", "False skips: 1", "False-skip story IDs: s1", "unlabelled", "Attempts with unknown cost: 0"} {
		if !strings.Contains(markdown, text) {
			t.Fatalf("report omitted %q:\n%s", text, markdown)
		}
	}
}
