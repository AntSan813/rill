package storyjudgeeval

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/providers"
)

func comparisonFixture() (Report, Report) {
	a := Report{Version: 1, DryRun: true, PromptVersion: "v5", Stories: testStories(), Ratings: map[string]string{"s1": "segment", "s2": "skip"}, Observations: []Observation{judgment("s1", "segment", true), judgment("s2", "mention", true)}}
	a.Observations[1].Judgment.Kind = "event_promotion"
	raw, _ := json.Marshal(a)
	var b Report
	json.Unmarshal(raw, &b)
	b.PromptVersion = "v6"
	b.JudgeAirtime = map[string]string{"news": "mention", "event_promotion": "skip"}
	b.Observations[0].Judgment.Reason = "Usually mention here; the reported research needs context."
	b.Observations[1].Judgment.Weight = "skip"
	return a, b
}

func TestCompareMeasuresRatingsTransitionsAndOverrides(t *testing.T) {
	a, b := comparisonFixture()
	result, err := Compare(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if result.Stories != 2 || result.PairedAnswered != 2 || result.WeightMatches != 1 || result.WeightAgreement == nil || *result.WeightAgreement != 0.5 || result.WeightTransitions["mention"]["skip"] != 1 || result.A.Statistics.ExactAgreement == nil || *result.A.Statistics.ExactAgreement != 0.5 || result.B.Statistics.ExactAgreement == nil || *result.B.Statistics.ExactAgreement != 1 {
		t.Fatalf("comparison lost ratings or transitions: %+v", result)
	}
	if result.A.Overrides.Available || !result.B.Overrides.Available || result.B.Overrides.Applicable != 2 || result.B.Overrides.Matches != 1 || result.B.Overrides.Deviations != 1 || result.B.Overrides.ExplainedDeviations != 1 || result.B.Overrides.Adherence == nil || *result.B.Overrides.Adherence != 1 || result.B.Overrides.DeviationExplanations == nil || *result.B.Overrides.DeviationExplanations != 1 || result.B.PromotionsSkipped != 1 || len(result.B.UsuallyIDs) != 1 {
		t.Fatalf("override adherence did not measure the compiled contract: %+v", result.B)
	}
	for _, text := range []string{"synthetic", "Agreement with ratings", "Weight transition matrix", "50.0% (1/2)", "100.0% (2/2)", "Airtime adherence: unavailable", "Reasons starting Usually, story IDs: s1", "| event_promotion | skip | 1 | 1 | 0 | 0 |"} {
		if !strings.Contains(result.Markdown(), text) {
			t.Fatalf("comparison markdown omitted %q:\n%s", text, result.Markdown())
		}
	}
}

func TestCompareSeparatesFitFailuresAndMalformedUsuallyReasons(t *testing.T) {
	a, b := comparisonFixture()
	b.Observations[0].Judgment.Fit = false
	b.Observations[0].Judgment.Reason = "Usually mention here; no-fit should still not enter override metrics."
	a.Observations[1] = Observation{ID: "s2", Error: "malformed judgment"}
	result, err := Compare(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if result.WeightTransitions["segment"]["skip"] != 1 || result.WeightTransitions["failed"]["skip"] != 1 || result.A.Statistics.Failed != 1 || result.B.Statistics.Failed != 0 || len(result.B.Statistics.FalseSkips) != 1 || result.B.Statistics.FalseSkips[0] != "s1" || result.B.Overrides.Applicable != 1 || result.B.Overrides.Matches != 1 || result.B.Overrides.Deviations != 0 || result.B.Overrides.ExplainedDeviations != 0 || result.B.Overrides.Adherence == nil || *result.B.Overrides.Adherence != 1 || result.B.Overrides.DeviationExplanations != nil || len(result.B.Overrides.UnexplainedIDs) != 0 || len(result.B.UsuallyIDs) != 1 {
		t.Fatalf("fit/failure or usual-weight explanation was lost: %+v", result)
	}
	// No-fit judgments do not contribute to override metrics even when their
	// requested weight matches the override.
	b.JudgeAirtime["news"] = "segment"
	result, err = Compare(a, b)
	if err != nil || result.B.Overrides.Applicable != 1 || result.B.Overrides.Matches != 1 || result.B.Overrides.Deviations != 0 || result.B.Overrides.ExplainedDeviations != 0 || result.B.Overrides.Adherence == nil || *result.B.Overrides.Adherence != 1 || result.B.Overrides.DeviationExplanations != nil {
		t.Fatalf("no-fit judgment contributed to requested-weight adherence: %+v, %v", result.B, err)
	}
}

func TestCompareRequiresConfiguredUsualWeightPrefixForFittingDeviation(t *testing.T) {
	a, b := comparisonFixture()
	b.Observations[0].Judgment.Fit = true
	b.Observations[0].Judgment.Weight = "segment"
	b.Observations[0].Judgment.Reason = "Usually deep here; this does not explain the configured mention weight."
	result, err := Compare(a, b)
	if err != nil {
		t.Fatal(err)
	}
	overrides := result.B.Overrides
	if overrides.Applicable != 2 || overrides.Matches != 1 || overrides.Deviations != 1 || overrides.ExplainedDeviations != 0 || overrides.DeviationExplanations == nil || *overrides.DeviationExplanations != 0 || len(overrides.UnexplainedIDs) != 1 || overrides.UnexplainedIDs[0] != "s1" {
		t.Fatalf("fitting deviation with a mismatched usual-weight prefix was explained: %+v", overrides)
	}
}

func TestCompareUsesAvailableCommonRatingsAndKeepsUnlabeledUnknown(t *testing.T) {
	a, b := comparisonFixture()
	a.Ratings = nil
	result, err := Compare(a, b)
	if err != nil || result.A.Statistics.Labeled != 2 || result.B.Statistics.Labeled != 2 {
		t.Fatalf("comparison used unequal rating denominators: %+v, %v", result, err)
	}
	b.Ratings = nil
	b.JudgeAirtime["news"] = "producer"
	result, err = Compare(a, b)
	if err != nil || result.A.Statistics.ExactAgreement != nil || result.B.Statistics.ExactAgreement != nil || result.B.Overrides.Applicable != 1 {
		t.Fatalf("unlabeled or producer-default judgment acquired an invented target: %+v, %v", result, err)
	}
}

func TestCompareRejectsDifferentReportingRatingsAndIncompleteAnswers(t *testing.T) {
	for _, item := range []struct {
		name, message string
		change        func(*Report)
	}{
		{"different IDs", "missing in B", func(b *Report) { b.Stories[0].ID, b.Observations[0].ID = "other", "other"; delete(b.Ratings, "s1") }},
		{"different reports", "reporting differs", func(b *Report) { b.Stories[0].Summary += " Changed evidence." }},
		{"conflicting ratings", "conflicting ratings", func(b *Report) { b.Ratings["s1"] = "deep" }},
		{"missing observation", "one observation", func(b *Report) { b.Observations = b.Observations[:1] }},
		{"duplicate observation", "duplicate observation", func(b *Report) { b.Observations[1] = b.Observations[0] }},
		{"unknown observation", "unknown story", func(b *Report) { b.Observations[1].ID = "unknown" }},
		{"missing outcome", "valid judgment", func(b *Report) { b.Observations[0].Judgment = nil }},
		{"invalid weight", "valid judgment", func(b *Report) { b.Observations[0].Judgment.Weight = "bad" }},
		{"unknown kind", "unsupported kind", func(b *Report) { b.Observations[0].Judgment.Kind = "unknown" }},
		{"invalid override", "compiled airtime", func(b *Report) { b.JudgeAirtime["news"] = "bad" }},
		{"unknown override kind", "compiled airtime", func(b *Report) { b.JudgeAirtime["unknown"] = "mention" }},
	} {
		t.Run(item.name, func(t *testing.T) {
			a, b := comparisonFixture()
			item.change(&b)
			if _, err := Compare(a, b); err == nil || !strings.Contains(err.Error(), item.message) {
				t.Fatalf("incompatible comparison was accepted: %v", err)
			}
		})
	}
}

func TestRequestAirtimeReadsOnlyCompiledRequest(t *testing.T) {
	legacy := providers.JSONRequest{Input: map[string]any{"brief": "legacy"}}
	if RequestAirtime(legacy) != nil {
		t.Fatal("legacy request acquired producer overrides")
	}
	request := providers.JSONRequest{Input: map[string]any{"producer": map[string]any{"airtime": map[string]string{"policy": "deep", "news": "producer"}}}}
	airtime := RequestAirtime(request)
	if airtime["policy"] != "deep" || airtime["news"] != "producer" || len(airtime) != 2 {
		t.Fatalf("compiled producer airtime changed: %+v", airtime)
	}
}
