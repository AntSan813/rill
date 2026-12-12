package storyjudgeeval

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

var weights = []string{"skip", "mention", "segment", "deep"}

type Statistics struct {
	Labeled          int                       `json:"labeled"`
	Answered         int                       `json:"answered"`
	Failed           int                       `json:"failed"`
	ExactMatches     int                       `json:"exact_matches"`
	ExactAgreement   *float64                  `json:"exact_agreement"`
	FalseSkips       []string                  `json:"false_skips"`
	ConfusionMatrix  map[string]map[string]int `json:"confusion_matrix"`
	Attempts         int                       `json:"attempts"`
	KnownCostUSD     *float64                  `json:"known_cost_usd"`
	UnknownCost      int                       `json:"unknown_cost"`
	RetainedMicroUSD usage.MicroUSD            `json:"retained_microusd"`
}

func Summarize(observations []Observation, ratings map[string]string, ledger []usage.Event) Statistics {
	stats := Statistics{FalseSkips: []string{}, ConfusionMatrix: map[string]map[string]int{}}
	for _, expected := range weights {
		stats.ConfusionMatrix[expected] = map[string]int{"skip": 0, "mention": 0, "segment": 0, "deep": 0, "failed": 0}
	}
	for _, observation := range observations {
		predicted := "failed"
		if observation.Error == "" && observation.Judgment != nil {
			stats.Answered++
			predicted = observation.Judgment.Weight
			if !observation.Judgment.Fit {
				predicted = "skip"
			}
		} else {
			stats.Failed++
		}
		expected, labeled := ratings[observation.ID]
		if !labeled {
			continue
		}
		stats.Labeled++
		stats.ConfusionMatrix[expected][predicted]++
		if predicted == expected {
			stats.ExactMatches++
		}
		if (expected == "segment" || expected == "deep") && predicted == "skip" {
			stats.FalseSkips = append(stats.FalseSkips, observation.ID)
		}
	}
	if stats.Labeled > 0 {
		value := float64(stats.ExactMatches) / float64(stats.Labeled)
		stats.ExactAgreement = &value
	}
	var knownCost usage.MicroUSD
	for _, event := range ledger {
		stats.Attempts++
		if event.EstimatedUSD == nil {
			stats.UnknownCost++
		} else if cost := usage.ChargeMicroUSD(event); cost != nil {
			knownCost += *cost
		}
		if cost := usage.ChargeMicroUSD(event); cost != nil {
			stats.RetainedMicroUSD += *cost
		}
	}
	if stats.UnknownCost < stats.Attempts || stats.Attempts == 0 {
		value := knownCost.Dollars()
		stats.KnownCostUSD = &value
	}
	return stats
}

func Digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

type Report struct {
	Version        int               `json:"version"`
	DryRun         bool              `json:"dry_run"`
	At             time.Time         `json:"at"`
	Brief          string            `json:"brief"`
	Station        *Station          `json:"station,omitempty"`
	StationSHA256  string            `json:"station_sha256,omitempty"`
	JudgeAirtime   map[string]string `json:"judge_airtime,omitempty"`
	PromptVersion  string            `json:"prompt_version"`
	Prompt         string            `json:"prompt"`
	Provider       providers.Info    `json:"provider"`
	StoriesSHA256  string            `json:"stories_sha256"`
	RatingsSHA256  string            `json:"ratings_sha256,omitempty"`
	RequestsSHA256 string            `json:"requests_sha256"`
	FixturesSHA256 string            `json:"fixtures_sha256,omitempty"`
	Stories        []Story           `json:"stories"`
	Ratings        map[string]string `json:"ratings"`
	Observations   []Observation     `json:"observations"`
	Statistics     Statistics        `json:"statistics"`
	Ledger         []usage.Event     `json:"ledger"`
}

// RequestAirtime freezes the compiled judge contract rather than reading the
// brief through a second consumer. V5 inputs have no producer and return nil.
func RequestAirtime(request providers.JSONRequest) map[string]string {
	raw, err := json.Marshal(request.Input)
	if err != nil {
		return nil
	}
	var input struct {
		Producer struct {
			Airtime map[string]string `json:"airtime"`
		} `json:"producer"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return nil
	}
	return input.Producer.Airtime
}

func tableText(value string) string {
	return strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ").Replace(value)
}

func (report Report) Markdown() string {
	var b strings.Builder
	b.WriteString("# Story judge evaluation\n\n")
	if report.DryRun {
		b.WriteString("**Dry run: synthetic fixture judgments and simulated usage, with no model requests. Agreement and costs do not measure model quality or actual spend.**\n\n")
	}
	fmt.Fprintf(&b, "Observation: %s. Provider: %s. Model: %s. Prompt version: %s.\n\n", report.At.UTC().Format(time.RFC3339), report.Provider.Name, report.Provider.Model, report.PromptVersion)
	fmt.Fprintf(&b, "Station brief: %s\n\n", report.Brief)
	b.WriteString("| Story ID | Title | Human rating | Fit | Weight | Kind | Model | Reason or error |\n| --- | --- | --- | --- | --- | --- | --- | --- |\n")
	byID := map[string]Observation{}
	for _, observation := range report.Observations {
		byID[observation.ID] = observation
	}
	for _, story := range report.Stories {
		observation := byID[story.ID]
		fit, weight, kind, reason := "unknown", "failed", "unknown", observation.Error
		if observation.Judgment != nil && observation.Error == "" {
			fit = fmt.Sprint(observation.Judgment.Fit)
			weight, kind, reason = observation.Judgment.Weight, observation.Judgment.Kind, observation.Judgment.Reason
		}
		rating := report.Ratings[story.ID]
		if rating == "" {
			rating = "unlabelled"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s |\n", tableText(story.ID), tableText(story.Title), rating, fit, weight, kind, tableText(observation.Model), tableText(reason))
	}
	stats := report.Statistics
	b.WriteString("\nConfusion matrix: human rating in rows; effective predicted weight in columns. A no-fit judgment counts as skip.\n\n| Human / predicted | Skip | Mention | Segment | Deep | Failed |\n| --- | ---: | ---: | ---: | ---: | ---: |\n")
	for _, weight := range weights {
		row := stats.ConfusionMatrix[weight]
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %d |\n", weight, row["skip"], row["mention"], row["segment"], row["deep"], row["failed"])
	}
	agreement := "N/A (no human ratings)"
	if stats.ExactAgreement != nil {
		agreement = fmt.Sprintf("%.1f%% (%d/%d)", *stats.ExactAgreement*100, stats.ExactMatches, stats.Labeled)
	}
	fmt.Fprintf(&b, "\nExact agreement: %s. Answered: %d. Failed: %d. False skips: %d.\n", agreement, stats.Answered, stats.Failed, len(stats.FalseSkips))
	if len(stats.FalseSkips) > 0 {
		fmt.Fprintf(&b, "\nFalse-skip story IDs: %s.\n", strings.Join(stats.FalseSkips, ", "))
	}
	cost := "unknown"
	if stats.KnownCostUSD != nil {
		cost = fmt.Sprintf("$%.6f", *stats.KnownCostUSD)
	}
	fmt.Fprintf(&b, "\nProvider attempts: %d. Known ledger cost subtotal: %s. Attempts with unknown cost: %d. Retained allowance charge: $%.6f.\n\n", stats.Attempts, cost, stats.UnknownCost, stats.RetainedMicroUSD.Dollars())
	b.WriteString("Unlabelled stories do not affect agreement. Failed labelled calls count as incorrect and remain separate from skipped stories. False skips are human segment/deep ratings judged skip or no fit. Costs include retries and use snapshotted rates; unknown usage remains unknown and unresolved reservations retain their charge. These estimates are not invoices.\n")
	return b.String()
}
