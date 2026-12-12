package decisioneval

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

func Digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

type Report struct {
	Version         int              `json:"version"`
	DryRun          bool             `json:"dry_run"`
	At              time.Time        `json:"at"`
	AsOf            time.Time        `json:"as_of"`
	DatasetSHA256   string           `json:"dataset_sha256"`
	LabelsSHA256    string           `json:"labels_sha256"`
	QuestionsSHA256 string           `json:"questions_sha256"`
	FixtureSHA256   string           `json:"fixture_sha256,omitempty"`
	Threshold       float64          `json:"confidence_threshold"`
	Cases           []Case           `json:"cases"`
	Labels          map[string]Label `json:"labels"`
	Observations    []Observation    `json:"observations"`
	Statistics      []Statistics     `json:"statistics"`
	Ledger          []usage.Event    `json:"ledger"`
}

func percent(value *float64) string {
	if value == nil {
		return "N/A"
	}
	return fmt.Sprintf("%.1f%%", *value*100)
}

func number(value *float64) string {
	if value == nil {
		return "N/A"
	}
	return fmt.Sprintf("%.2f", *value)
}

func taskName(task string) string {
	return map[string]string{"worth": "Worth a segment", "newsworthiness": "Newsworthiness (1–5)", "breaking": "Breaking (play next)", "topics": "Topics", "same_event": "Same event"}[task]
}

func (r Report) Markdown() string {
	var b strings.Builder
	b.WriteString("# Decision model comparison\n\n")
	if r.DryRun {
		b.WriteString("**Dry run: recorded synthetic response fixtures, with no model requests. These answers, latencies and simulated costs do not measure model quality or performance.**\n\n")
	}
	fmt.Fprintf(&b, "Observation: %s. Reporting assessed as of %s.\n\n", r.At.UTC().Format(time.RFC3339), r.AsOf.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "Dataset SHA-256: `%s`. Labels SHA-256: `%s`. Questions SHA-256: `%s`.\n\n", r.DatasetSHA256, r.LabelsSHA256, r.QuestionsSHA256)
	b.WriteString("All models receive the same reporting and task instructions. API formatting differs. Untouched items have no label. An unchecked Breaking box means no only after Worth a segment or Skip it has been selected. Conflicting or malformed labels prevent the run.\n\n")
	fmt.Fprintf(&b, "A confident answer has selected-answer probability ≥ %.2f, or vendor confidence ≥ %.2f when no answer probability exists. These measures are distinct and are not proof of calibration. Luna and Haiku currently provide neither through this API.\n\n", r.Threshold, r.Threshold)
	b.WriteString("| Model | Task | Labelled | Answers | Failed decisions | Accuracy | Precision | Recall | Confident / available | Median ms | P95 ms | Mean score | Attempts | Ledger USD (known subtotal) | Unknown costs |\n| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, s := range r.Statistics {
		cost := "N/A"
		if s.KnownCostUSD != nil {
			cost = fmt.Sprintf("$%.6f", *s.KnownCostUSD)
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %d | %s | %s | %s | %d / %d | %s | %s | %s | %d | %s | %d |\n", s.Model, taskName(s.Task), s.Metrics.Labeled, s.Answers, s.Failed, percent(s.Metrics.Accuracy), percent(s.Metrics.Precision), percent(s.Metrics.Recall), s.Confident, s.ConfidenceAvailable, number(s.MedianMS), number(s.P95MS), number(s.MeanScore), s.Attempts, cost, s.UnknownCost)
	}
	b.WriteString("\n| Model | Attempts | Ledger USD (known subtotal) | Unknown costs | Retained allowance USD |\n| --- | ---: | ---: | ---: | ---: |\n")
	models := []string{}
	totals := map[string]Statistics{}
	for _, s := range r.Statistics {
		total, ok := totals[s.Model]
		if !ok {
			models = append(models, s.Model)
		}
		total.Attempts += s.Attempts
		total.UnknownCost += s.UnknownCost
		total.RetainedMicroUSD += s.RetainedMicroUSD
		if s.KnownCostUSD != nil {
			cost := *s.KnownCostUSD
			if total.KnownCostUSD != nil {
				cost += *total.KnownCostUSD
			}
			total.KnownCostUSD = &cost
		}
		totals[s.Model] = total
	}
	for _, model := range models {
		total := totals[model]
		cost := "N/A"
		if total.KnownCostUSD != nil {
			cost = fmt.Sprintf("$%.6f", *total.KnownCostUSD)
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %d | $%.6f |\n", model, total.Attempts, cost, total.UnknownCost, total.RetainedMicroUSD.Dollars())
	}
	b.WriteString("\nAccuracy includes every labelled item: failed or missing answers are incorrect. Precision uses TP / (TP + FP); recall uses TP / (TP + FN + missing positive answers). Undefined denominators remain N/A. The supplied note has no numeric-score or topic labels, so those tasks have no measured accuracy. Topic confidence counts individual membership answers; latency and cost cover the whole topic request.\n\n")
	b.WriteString("Latency covers complete calls, including retry waits and failures. Median uses the midpoint for even samples; p95 uses nearest rank. Ledger costs use snapshotted rates and include all attempts. Unknown costs remain unknown; retained allowance costs include unresolved reservations. Reported OpenRouter costs are preserved separately in raw answers. Costs are accounting estimates, not invoices.\n\n")
	b.WriteString("The rules baseline keeps keyword topic membership, accepts every story matching a station topic, assigns constant importance 0.5 (3 on the displayed scale), and has no automatic breaking decision. Same event uses the headline overlap threshold ≥ 0.78. The additional rules_full_match row runs the actual matcher with its minimum headline length and seven-day window. Neither rule reports model confidence or network latency.\n\n")
	b.WriteString("The sample is small and pairs were selected for wording overlap. It cannot establish cross-publisher recall, semantic update quality or calibrated probabilities. Review errors and label coverage before selecting a starting model; this command never changes acquisition, matching, ranking or the selected live provider.\n")
	return b.String()
}
