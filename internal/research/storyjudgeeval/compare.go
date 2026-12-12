package storyjudgeeval

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
)

type OverrideStatistics struct {
	Available             bool                     `json:"available"`
	Applicable            int                      `json:"applicable"`
	Matches               int                      `json:"matches"`
	Deviations            int                      `json:"deviations"`
	ExplainedDeviations   int                      `json:"explained_deviations"`
	Adherence             *float64                 `json:"adherence"`
	DeviationExplanations *float64                 `json:"deviation_explanations"`
	UnexplainedIDs        []string                 `json:"unexplained_ids"`
	ByKind                map[string]KindAdherence `json:"by_kind"`
}

type KindAdherence struct {
	Usual               string `json:"usual"`
	Applicable          int    `json:"applicable"`
	Matches             int    `json:"matches"`
	Deviations          int    `json:"deviations"`
	ExplainedDeviations int    `json:"explained_deviations"`
}

type ComparisonRun struct {
	AnswersSHA256     string             `json:"answers_sha256,omitempty"`
	PromptVersion     string             `json:"prompt_version"`
	RequestsSHA256    string             `json:"requests_sha256"`
	StoriesSHA256     string             `json:"stories_sha256"`
	StationSHA256     string             `json:"station_sha256,omitempty"`
	Statistics        Statistics         `json:"statistics"`
	Promotions        int                `json:"promotions"`
	PromotionsSkipped int                `json:"promotions_skipped"`
	UsuallyIDs        []string           `json:"usually_ids"`
	Overrides         OverrideStatistics `json:"overrides"`
}

type Comparison struct {
	Version           int                       `json:"version"`
	Synthetic         bool                      `json:"synthetic"`
	A                 ComparisonRun             `json:"a"`
	B                 ComparisonRun             `json:"b"`
	Stories           int                       `json:"stories"`
	PairedAnswered    int                       `json:"paired_answered"`
	WeightMatches     int                       `json:"weight_matches"`
	WeightAgreement   *float64                  `json:"weight_agreement"`
	WeightTransitions map[string]map[string]int `json:"weight_transitions"`
}

// Compare requires the same frozen reporting on both sides. Request hashes may
// differ because the prompt and station remit are the variables being measured.
func Compare(a, b Report) (Comparison, error) {
	result := Comparison{Version: 1, Synthetic: a.DryRun || b.DryRun, WeightTransitions: map[string]map[string]int{}}
	aStories, aObservations, aRatings, err := comparisonInputs(a)
	if err != nil {
		return result, fmt.Errorf("A: %w", err)
	}
	bStories, bObservations, bRatings, err := comparisonInputs(b)
	if err != nil {
		return result, fmt.Errorf("B: %w", err)
	}
	if len(aStories) != len(bStories) {
		return result, fmt.Errorf("runs have different story sets (%d in A, %d in B)", len(aStories), len(bStories))
	}
	ratings := map[string]string{}
	for id, value := range aRatings {
		ratings[id] = value
	}
	for id, value := range bRatings {
		if existing, found := ratings[id]; found && existing != value {
			return result, fmt.Errorf("runs have conflicting ratings for %q", id)
		}
		ratings[id] = value
	}
	for id, story := range aStories {
		other, exists := bStories[id]
		if !exists {
			return result, fmt.Errorf("story %q from A is missing in B", id)
		}
		if story != other {
			return result, fmt.Errorf("frozen reporting differs for story %q", id)
		}
	}
	states := append(append([]string{}, weights...), "failed")
	for _, weight := range states {
		result.WeightTransitions[weight] = map[string]int{}
		for _, other := range states {
			result.WeightTransitions[weight][other] = 0
		}
	}
	for id := range aStories {
		left, right := effectiveWeight(aObservations[id]), effectiveWeight(bObservations[id])
		result.WeightTransitions[left][right]++
		if left != "failed" && right != "failed" {
			result.PairedAnswered++
			if left == right {
				result.WeightMatches++
			}
		}
	}
	result.Stories = len(aStories)
	if result.PairedAnswered > 0 {
		value := float64(result.WeightMatches) / float64(result.PairedAnswered)
		result.WeightAgreement = &value
	}
	result.A = summarizeComparisonRun(a, ratings)
	result.B = summarizeComparisonRun(b, ratings)
	return result, nil
}

func comparisonInputs(report Report) (map[string]string, map[string]Observation, map[string]string, error) {
	if report.Version != 1 {
		return nil, nil, nil, fmt.Errorf("unsupported answers version %d", report.Version)
	}
	raw, err := json.Marshal(report.Stories)
	if err != nil {
		return nil, nil, nil, err
	}
	stories, err := LoadStories(raw)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("stories: %w", err)
	}
	byID := map[string]string{}
	for _, story := range stories {
		// Compare the reporting actually supplied to the judge, allowing JSON
		// whitespace and legacy metadata unused by multi-report stories to differ.
		raw, _ := json.Marshal(story.Domain())
		byID[story.ID] = Digest(raw)
	}
	observations := map[string]Observation{}
	for _, observation := range report.Observations {
		if _, exists := byID[observation.ID]; !exists {
			return nil, nil, nil, fmt.Errorf("observation references unknown story %q", observation.ID)
		}
		if _, exists := observations[observation.ID]; exists {
			return nil, nil, nil, fmt.Errorf("duplicate observation for story %q", observation.ID)
		}
		if observation.Error == "" && (observation.Judgment == nil || !validWeight(observation.Judgment.Weight)) {
			return nil, nil, nil, fmt.Errorf("story %q has neither a valid judgment nor an error", observation.ID)
		}
		if observation.Error == "" && !slices.Contains(domain.StoryKinds, observation.Judgment.Kind) {
			return nil, nil, nil, fmt.Errorf("story %q has an unsupported kind", observation.ID)
		}
		observations[observation.ID] = observation
	}
	if len(observations) != len(stories) {
		return nil, nil, nil, fmt.Errorf("answers require one observation per story, including failed calls")
	}
	for kind, weight := range report.JudgeAirtime {
		if !slices.Contains(domain.StoryKinds, kind) || weight != "producer" && !validWeight(weight) {
			return nil, nil, nil, fmt.Errorf("invalid compiled airtime weight for %q", kind)
		}
	}
	if report.Ratings == nil {
		return byID, observations, map[string]string{}, nil
	}
	raw, _ = json.Marshal(report.Ratings)
	ratings, err := LoadRatings(raw, stories)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("ratings: %w", err)
	}
	return byID, observations, ratings, nil
}

func effectiveWeight(observation Observation) string {
	if observation.Error != "" || observation.Judgment == nil {
		return "failed"
	}
	if !observation.Judgment.Fit {
		return "skip"
	}
	return observation.Judgment.Weight
}

func summarizeComparisonRun(report Report, ratings map[string]string) ComparisonRun {
	result := ComparisonRun{
		PromptVersion: report.PromptVersion, RequestsSHA256: report.RequestsSHA256,
		StoriesSHA256: report.StoriesSHA256, StationSHA256: report.StationSHA256,
		Statistics: Summarize(report.Observations, ratings, report.Ledger), UsuallyIDs: []string{},
		Overrides: OverrideStatistics{Available: report.JudgeAirtime != nil, UnexplainedIDs: []string{}, ByKind: map[string]KindAdherence{}},
	}
	for _, observation := range report.Observations {
		if effectiveWeight(observation) == "failed" {
			continue
		}
		judgment := observation.Judgment
		if judgment.Kind == "event_promotion" {
			result.Promotions++
			if effectiveWeight(observation) == "skip" {
				result.PromotionsSkipped++
			}
		}
		if strings.HasPrefix(judgment.Reason, "Usually") {
			result.UsuallyIDs = append(result.UsuallyIDs, observation.ID)
		}
		if !judgment.Fit {
			continue
		}
		usual := report.JudgeAirtime[judgment.Kind]
		if usual == "" || usual == "producer" {
			continue
		}
		kind := result.Overrides.ByKind[judgment.Kind]
		kind.Usual, kind.Applicable = usual, kind.Applicable+1
		result.Overrides.Applicable++
		// Override adherence measures requested weights only for judgments that
		// fit; no-fit remains a skip in ratings and transition metrics above.
		if judgment.Weight == usual {
			kind.Matches++
			result.Overrides.Matches++
		} else {
			kind.Deviations++
			result.Overrides.Deviations++
			if strings.HasPrefix(judgment.Reason, "Usually "+usual+" here;") {
				kind.ExplainedDeviations++
				result.Overrides.ExplainedDeviations++
			} else {
				result.Overrides.UnexplainedIDs = append(result.Overrides.UnexplainedIDs, observation.ID)
			}
		}
		result.Overrides.ByKind[judgment.Kind] = kind
	}
	if result.Overrides.Applicable > 0 {
		value := float64(result.Overrides.Matches+result.Overrides.ExplainedDeviations) / float64(result.Overrides.Applicable)
		result.Overrides.Adherence = &value
	}
	if result.Overrides.Deviations > 0 {
		value := float64(result.Overrides.ExplainedDeviations) / float64(result.Overrides.Deviations)
		result.Overrides.DeviationExplanations = &value
	}
	sort.Strings(result.UsuallyIDs)
	sort.Strings(result.Overrides.UnexplainedIDs)
	return result
}

func comparisonAgreement(value *float64, matches, total int) string {
	if value == nil {
		return "N/A"
	}
	return fmt.Sprintf("%.1f%% (%d/%d)", *value*100, matches, total)
}

func (comparison Comparison) Markdown() string {
	var b strings.Builder
	b.WriteString("# Story judge comparison\n\n")
	if comparison.Synthetic {
		b.WriteString("**Includes synthetic fixture judgments: agreement, adherence and costs do not measure model quality or actual spend.**\n\n")
	}
	fmt.Fprintf(&b, "Same frozen reporting verified for %d stories. Effective weight agreement: %s. Paired answered: %d; failures remain separate.\n\n", comparison.Stories, comparisonAgreement(comparison.WeightAgreement, comparison.WeightMatches, comparison.PairedAnswered), comparison.PairedAnswered)
	b.WriteString("| Run | Prompt | Agreement with ratings | Answered | Failed | False skips | Promotions skipped | Reasons starting Usually |\n| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, run := range []struct {
		name string
		data ComparisonRun
	}{{"A", comparison.A}, {"B", comparison.B}} {
		stats := run.data.Statistics
		fmt.Fprintf(&b, "| %s | %s | %s | %d | %d | %d | %d/%d | %d |\n", run.name, tableText(run.data.PromptVersion), comparisonAgreement(stats.ExactAgreement, stats.ExactMatches, stats.Labeled), stats.Answered, stats.Failed, len(stats.FalseSkips), run.data.PromotionsSkipped, run.data.Promotions, len(run.data.UsuallyIDs))
	}
	b.WriteString("\nWeight transition matrix: A in rows, B in columns. A no-fit judgment counts as skip.\n\n| A / B | Skip | Mention | Segment | Deep | Failed |\n| --- | ---: | ---: | ---: | ---: | ---: |\n")
	for _, weight := range append(append([]string{}, weights...), "failed") {
		row := comparison.WeightTransitions[weight]
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %d |\n", weight, row["skip"], row["mention"], row["segment"], row["deep"], row["failed"])
	}
	for _, run := range []struct {
		name string
		data ComparisonRun
	}{{"A", comparison.A}, {"B", comparison.B}} {
		fmt.Fprintf(&b, "\n## Run %s\n\n", run.name)
		stats := run.data.Statistics
		cost := "unknown"
		if stats.KnownCostUSD != nil {
			cost = fmt.Sprintf("$%.6f", *stats.KnownCostUSD)
		}
		fmt.Fprintf(&b, "Provider attempts: %d; known ledger cost subtotal: %s; attempts with unknown cost: %d.\n\n", stats.Attempts, cost, stats.UnknownCost)
		if len(stats.FalseSkips) > 0 {
			fmt.Fprintf(&b, "False-skip story IDs: %s.\n\n", tableText(strings.Join(stats.FalseSkips, ", ")))
		}
		if len(run.data.UsuallyIDs) > 0 {
			fmt.Fprintf(&b, "Reasons starting Usually, story IDs: %s.\n\n", tableText(strings.Join(run.data.UsuallyIDs, ", ")))
		}
		overrides := run.data.Overrides
		if !overrides.Available {
			b.WriteString("Airtime adherence: unavailable (this answers file has no compiled producer.airtime snapshot).\n")
			continue
		}
		fmt.Fprintf(&b, "Airtime adherence: %s. Deviations with the required usual-weight explanation: %s.\n\n", comparisonAgreement(overrides.Adherence, overrides.Matches+overrides.ExplainedDeviations, overrides.Applicable), comparisonAgreement(overrides.DeviationExplanations, overrides.ExplainedDeviations, overrides.Deviations))
		b.WriteString("| Kind | Usual weight | Judged | Matched | Deviated | Explained deviations |\n| --- | --- | ---: | ---: | ---: | ---: |\n")
		kinds := make([]string, 0, len(overrides.ByKind))
		for kind := range overrides.ByKind {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		for _, kind := range kinds {
			counts := overrides.ByKind[kind]
			fmt.Fprintf(&b, "| %s | %s | %d | %d | %d | %d |\n", tableText(kind), counts.Usual, counts.Applicable, counts.Matches, counts.Deviations, counts.ExplainedDeviations)
		}
		if len(overrides.UnexplainedIDs) > 0 {
			fmt.Fprintf(&b, "\nUnexplained deviation story IDs: %s.\n", tableText(strings.Join(overrides.UnexplainedIDs, ", ")))
		}
	}
	b.WriteString("\nBoth runs use the same available ratings; conflicting ratings or reporting are refused. Failed calls count as incorrect against ratings and remain separate in transitions. No-fit judgments are excluded from override adherence and deviation metrics. Fitting judgments use the requested weight, and deviations count as explained only with the prefix \"Usually <usual weight> here;\". Unset kinds (producer) are excluded. Costs retain unknown attempts and are estimates, not invoices.\n")
	return b.String()
}
