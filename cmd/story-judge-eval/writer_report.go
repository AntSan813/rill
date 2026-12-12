package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

type writerObservation struct {
	Variant             string `json:"variant"`
	Policy              string `json:"policy"`
	InputID             string `json:"input_id"`
	SpecSHA256          string `json:"spec_sha256"`
	MaxWords            int    `json:"max_words"`
	VisibleOutputTokens int    `json:"visible_output_tokens"`
	Passed              bool   `json:"passed"`
	Words               int    `json:"words"`
	EstimatedSeconds    int    `json:"estimated_seconds"`
	Format              string `json:"format"`
	WritingPolicy       string `json:"writing_policy"`
	FormatReasonPresent bool   `json:"format_reason_present"`
	Evidence            string `json:"evidence"`
	Weight              string `json:"weight"`
	LongForm            string `json:"long_form"`
	ShortlistSize       int    `json:"shortlist_size"`
	Turns               int    `json:"turns"`
	LatencyMS           int64  `json:"latency_ms"`
	Error               string `json:"error,omitempty"`
	Skipped             bool   `json:"skipped,omitempty"`
	SkipReason          string `json:"skip_reason,omitempty"`
}

type writerStatistics struct {
	Variant                            string                   `json:"variant"`
	Inputs                             int                      `json:"inputs"`
	Skipped                            int                      `json:"skipped"`
	Passed                             int                      `json:"passed"`
	MissingFormatReasons               int                      `json:"missing_format_reasons"`
	PassRate                           float64                  `json:"pass_rate"`
	MeanPassedWords                    *float64                 `json:"mean_passed_words"`
	MeanLatencyMS                      *float64                 `json:"mean_latency_ms"`
	Attempts                           int                      `json:"attempts"`
	EstimatedSubtotalUSD               *float64                 `json:"estimated_subtotal_usd"`
	UnknownEstimatedCost               int                      `json:"unknown_estimated_cost"`
	ReportedSubtotalUSD                *float64                 `json:"provider_reported_subtotal_usd"`
	UnknownReportedCost                int                      `json:"unknown_provider_reported_cost"`
	LengthDistribution                 []writerLengthStatistics `json:"length_distribution"`
	FormatMix                          []writerFormatStatistics `json:"format_mix"`
	EstimatedCostPerPublishedStoryUSD  *float64                 `json:"estimated_cost_per_published_story_usd"`
	EstimatedCostPerPublishedMinuteUSD *float64                 `json:"estimated_cost_per_published_minute_usd"`
	ReportedCostPerPublishedStoryUSD   *float64                 `json:"provider_reported_cost_per_published_story_usd"`
	ReportedCostPerPublishedMinuteUSD  *float64                 `json:"provider_reported_cost_per_published_minute_usd"`
}

type writerLengthStatistics struct {
	Evidence      string  `json:"evidence"`
	Weight        string  `json:"weight"`
	Published     int     `json:"published"`
	MedianSeconds float64 `json:"median_seconds"`
	P90Seconds    float64 `json:"p90_seconds"`
}

type writerFormatStatistics struct {
	Format    string  `json:"format"`
	Published int     `json:"published"`
	Share     float64 `json:"share"`
}

type writerReport struct {
	Version           int                      `json:"version"`
	DryRun            bool                     `json:"dry_run"`
	At                time.Time                `json:"at"`
	InputsSHA256      string                   `json:"inputs_sha256"`
	ComparisonSHA256  string                   `json:"comparison_sha256"`
	FixturesSHA256    string                   `json:"fixtures_sha256,omitempty"`
	TranscriptsSHA256 string                   `json:"transcripts_sha256,omitempty"`
	Reviewer          domain.RoleModelSettings `json:"reviewer"`
	Candidates        []writerCandidate        `json:"candidates"`
	Observations      []writerObservation      `json:"observations"`
	Statistics        []writerStatistics       `json:"statistics"`
	Ledger            []usage.Event            `json:"ledger"`
}

func (report *writerReport) summarize() {
	report.Statistics = nil
	for _, candidate := range report.Candidates {
		stats := writerStatistics{Variant: candidate.ID, LengthDistribution: []writerLengthStatistics{}, FormatMix: []writerFormatStatistics{}}
		words, latency, estimate, reported := 0.0, 0.0, 0.0, 0.0
		publishedSeconds := 0
		lengths := map[[2]string][]int{}
		formats := map[string]int{}
		knownEstimates, knownReported := 0, 0
		for _, observation := range report.Observations {
			if observation.Variant != candidate.ID {
				continue
			}
			stats.Inputs++
			if observation.Skipped {
				stats.Skipped++
				continue
			}
			latency += float64(observation.LatencyMS)
			if observation.Passed {
				stats.Passed++
				words += float64(observation.Words)
				publishedSeconds += observation.EstimatedSeconds
				lengthKey := [2]string{observation.Evidence, observation.Weight}
				lengths[lengthKey] = append(lengths[lengthKey], observation.EstimatedSeconds)
				formats[observation.Format]++
				if observation.WritingPolicy == "formats-v1" && !observation.FormatReasonPresent {
					stats.MissingFormatReasons++
				}
			}
		}
		if attempted := stats.Inputs - stats.Skipped; attempted > 0 {
			stats.PassRate = float64(stats.Passed) / float64(attempted)
			value := latency / float64(attempted)
			stats.MeanLatencyMS = &value
		}
		if stats.Passed > 0 {
			value := words / float64(stats.Passed)
			stats.MeanPassedWords = &value
		}
		for _, event := range report.Ledger {
			if !strings.HasPrefix(event.ResourceID, candidate.ID+"/") {
				continue
			}
			stats.Attempts++
			if event.EstimatedUSD == nil {
				stats.UnknownEstimatedCost++
			} else {
				estimate += *event.EstimatedUSD
				knownEstimates++
			}
			if event.ProviderReportedUSD == nil {
				stats.UnknownReportedCost++
			} else {
				reported += *event.ProviderReportedUSD
				knownReported++
			}
		}
		if knownEstimates > 0 {
			stats.EstimatedSubtotalUSD = &estimate
		}
		if knownReported > 0 {
			stats.ReportedSubtotalUSD = &reported
		}
		// Partial subtotals remain visible above; a unit cost needs the full
		// comparison cost, including attempts on scripts that did not pass.
		unitCosts := func(total float64, known, unknown int) (*float64, *float64) {
			if known == 0 || unknown > 0 || stats.Passed == 0 {
				return nil, nil
			}
			perStory := total / float64(stats.Passed)
			if publishedSeconds == 0 {
				return &perStory, nil
			}
			perMinute := total * 60 / float64(publishedSeconds)
			return &perStory, &perMinute
		}
		stats.EstimatedCostPerPublishedStoryUSD, stats.EstimatedCostPerPublishedMinuteUSD = unitCosts(estimate, knownEstimates, stats.UnknownEstimatedCost)
		stats.ReportedCostPerPublishedStoryUSD, stats.ReportedCostPerPublishedMinuteUSD = unitCosts(reported, knownReported, stats.UnknownReportedCost)
		for key, seconds := range lengths {
			sort.Ints(seconds)
			median := float64(seconds[len(seconds)/2])
			if len(seconds)%2 == 0 {
				median = (float64(seconds[len(seconds)/2-1]) + median) / 2
			}
			stats.LengthDistribution = append(stats.LengthDistribution, writerLengthStatistics{Evidence: key[0], Weight: key[1], Published: len(seconds), MedianSeconds: median, P90Seconds: float64(seconds[int(math.Ceil(.9*float64(len(seconds))))-1])})
		}
		sort.Slice(stats.LengthDistribution, func(i, j int) bool {
			left, right := stats.LengthDistribution[i], stats.LengthDistribution[j]
			if left.Evidence != right.Evidence {
				return left.Evidence < right.Evidence
			}
			return left.Weight < right.Weight
		})
		for format, count := range formats {
			stats.FormatMix = append(stats.FormatMix, writerFormatStatistics{Format: format, Published: count, Share: float64(count) / float64(stats.Passed)})
		}
		sort.Slice(stats.FormatMix, func(i, j int) bool { return stats.FormatMix[i].Format < stats.FormatMix[j].Format })
		report.Statistics = append(report.Statistics, stats)
	}
}

func (report writerReport) markdown() string {
	var text strings.Builder
	text.WriteString("# Writer A/B comparison\n\n")
	if report.DryRun {
		text.WriteString("**Dry run: synthetic responses and simulated usage through a closed local transport. These results do not measure model quality or actual spend.**\n\n")
	}
	fmt.Fprintf(&text, "Observation: %s. Fixed checker: %s / %s; effort %s.\n\n", report.At.UTC().Format(time.RFC3339), report.Reviewer.Model.Provider, report.Reviewer.Model.Model, effortLabel(report.Reviewer.Effort))
	text.WriteString("| Writer variant | Policy | Model / effort | Passed | Skipped | Mean words (passed) | Mean pipeline latency | Attempts | Estimated subtotal / unknown | Provider reported subtotal / unknown |\n| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | --- | --- |\n")
	for i, stats := range report.Statistics {
		candidate := report.Candidates[i]
		fmt.Fprintf(&text, "| %s | %s | %s / %s / %s | %.1f%% (%d/%d) | %d | %s | %s | %d | %s / %d | %s / %d |\n", stats.Variant, candidate.policy(), candidate.Settings.Model.Provider, candidate.Settings.Model.Model, effortLabel(candidate.Settings.Effort), stats.PassRate*100, stats.Passed, stats.Inputs-stats.Skipped, stats.Skipped, decimal(stats.MeanPassedWords, "%.1f"), decimal(stats.MeanLatencyMS, "%.0f ms"), stats.Attempts, decimal(stats.EstimatedSubtotalUSD, "$%.6f"), stats.UnknownEstimatedCost, decimal(stats.ReportedSubtotalUSD, "$%.6f"), stats.UnknownReportedCost)
	}
	text.WriteString("\n| Writer variant | Evidence | Weight | Passed | Median seconds | 90th percentile seconds |\n| --- | --- | --- | ---: | ---: | ---: |\n")
	for _, stats := range report.Statistics {
		for _, length := range stats.LengthDistribution {
			fmt.Fprintf(&text, "| %s | %s | %s | %d | %.1f | %.1f |\n", stats.Variant, length.Evidence, length.Weight, length.Published, length.MedianSeconds, length.P90Seconds)
		}
	}
	text.WriteString("\n| Writer variant | Format | Passed | Share |\n| --- | --- | ---: | ---: |\n")
	for _, stats := range report.Statistics {
		for _, mix := range stats.FormatMix {
			fmt.Fprintf(&text, "| %s | %s | %d | %.1f%% |\n", stats.Variant, mix.Format, mix.Published, mix.Share*100)
		}
	}
	text.WriteString("\n| Writer variant | Estimated cost / published story | Estimated cost / published minute | Provider reported cost / published story | Provider reported cost / published minute |\n| --- | ---: | ---: | ---: | ---: |\n")
	for _, stats := range report.Statistics {
		fmt.Fprintf(&text, "| %s | %s | %s | %s | %s |\n", stats.Variant, decimal(stats.EstimatedCostPerPublishedStoryUSD, "$%.6f"), decimal(stats.EstimatedCostPerPublishedMinuteUSD, "$%.6f"), decimal(stats.ReportedCostPerPublishedStoryUSD, "$%.6f"), decimal(stats.ReportedCostPerPublishedMinuteUSD, "$%.6f"))
	}
	text.WriteString("\nPass rate is the production validator/checker's final acceptance after the shared bounded cut and at most one correction. Failures count against the denominator; unsupported inputs are skipped. Length measures spoken words at 150 words per minute; the transport separately allocates thinking tokens. Median averages the middle pair; the 90th percentile uses nearest rank. Length distributions and format mix include passed scripts. Latency includes writer, checker, correction, transport retries and local validation. Cost subtotals include all attempts; missing costs remain unknown. Unit costs include failed attempts and are unknown if any attempt cost is missing. Published means a script passed this isolated pipeline; no station is updated. Provider reported cost and computed estimates are separate and are not invoices.\n\nEach variant starts from the same frozen evidence revision and cast with a fixed checker selection. Frozen policy keeps the stored writer contract; current policy rebuilds it through the production builder. Reports contain hashes, opaque case IDs and metrics; evidence, generated speech and review bodies remain private inputs and are not exported. Acceptance by a model checker does not establish factual accuracy or natural voice quality; blind human review and listening remain separate.\n")
	if report.TranscriptsSHA256 != "" {
		text.WriteString("\nPrivate transcripts.jsonl contains generated dialogue.\n")
	}
	return text.String()
}
func decimal(value *float64, format string) string {
	if value == nil {
		return "unknown"
	}
	return fmt.Sprintf(format, *value)
}
func effortLabel(effort string) string {
	if effort == "" {
		return "default"
	}
	return effort
}
