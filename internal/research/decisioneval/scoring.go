package decisioneval

import (
	"math"
	"sort"

	"github.com/AntSan813/rill/internal/decisions"
	"github.com/AntSan813/rill/internal/usage"
)

type Metrics struct {
	Labeled         int      `json:"labeled"`
	TruePositive    int      `json:"true_positive"`
	TrueNegative    int      `json:"true_negative"`
	FalsePositive   int      `json:"false_positive"`
	FalseNegative   int      `json:"false_negative"`
	MissingPositive int      `json:"missing_positive"`
	MissingNegative int      `json:"missing_negative"`
	Accuracy        *float64 `json:"accuracy"`
	Precision       *float64 `json:"precision"`
	Recall          *float64 `json:"recall"`
}

type Statistics struct {
	Model               string         `json:"model"`
	Task                string         `json:"task"`
	Requests            int            `json:"requests"`
	Failed              int            `json:"failed"`
	Answers             int            `json:"answers"`
	ConfidenceAvailable int            `json:"confidence_available"`
	Confident           int            `json:"confident"`
	Metrics             Metrics        `json:"metrics"`
	MeanScore           *float64       `json:"mean_score"`
	MedianMS            *float64       `json:"median_ms"`
	P95MS               *float64       `json:"p95_ms"`
	Attempts            int            `json:"attempts"`
	KnownCostUSD        *float64       `json:"known_cost_usd"`
	UnknownCost         int            `json:"unknown_cost"`
	RetainedMicroUSD    usage.MicroUSD `json:"retained_microusd"`
}

func ratio(numerator, denominator int) *float64 {
	if denominator == 0 {
		return nil
	}
	value := float64(numerator) / float64(denominator)
	return &value
}

func (m *Metrics) add(expected *bool, answer decisions.Answer, failed bool) {
	if expected == nil {
		return
	}
	m.Labeled++
	if failed || answer.Yes == nil {
		if *expected {
			m.MissingPositive++
		} else {
			m.MissingNegative++
		}
	} else if *expected {
		if *answer.Yes {
			m.TruePositive++
		} else {
			m.FalseNegative++
		}
	} else {
		if *answer.Yes {
			m.FalsePositive++
		} else {
			m.TrueNegative++
		}
	}
}

func (m *Metrics) finish() {
	m.Accuracy = ratio(m.TruePositive+m.TrueNegative, m.Labeled)
	m.Precision = ratio(m.TruePositive, m.TruePositive+m.FalsePositive)
	m.Recall = ratio(m.TruePositive, m.TruePositive+m.FalseNegative+m.MissingPositive)
}

// Percentile uses nearest rank for p95 and the midpoint for an even median.
func Percentile(values []float64, percentile float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	ordered := append([]float64(nil), values...)
	sort.Float64s(ordered)
	index := max(0, min(len(ordered)-1, int(math.Ceil(percentile*float64(len(ordered))))-1))
	value := ordered[index]
	if percentile == 0.5 && len(ordered)%2 == 0 {
		value = (ordered[len(ordered)/2-1] + ordered[len(ordered)/2]) / 2
	}
	return &value
}

func Summarize(observations []Observation, labels map[string]Label, events []usage.Event, threshold float64) []Statistics {
	type aggregate struct {
		stats      Statistics
		latencies  []float64
		scoreTotal float64
		scores     int
		cost       usage.MicroUSD
	}
	groups := map[string]*aggregate{}
	order := []string{}
	for _, observation := range observations {
		key := observation.Model + "/" + observation.Task
		group := groups[key]
		if group == nil {
			group = &aggregate{stats: Statistics{Model: observation.Model, Task: observation.Task}}
			groups[key], order = group, append(order, key)
		}
		s := &group.stats
		s.Requests++
		failed := observation.Error != ""
		if failed {
			s.Failed++
		}
		if observation.Model != "rules" && observation.Model != "rules_full_match" {
			group.latencies = append(group.latencies, observation.LatencyMS)
		}
		if !failed {
			for _, answer := range observation.Result.Answers {
				s.Answers++
				certainty := answer.Probability
				if certainty == nil {
					certainty = answer.Confidence
				}
				if certainty != nil {
					s.ConfidenceAvailable++
					if *certainty >= threshold {
						s.Confident++
					}
				}
				if answer.Score != nil {
					group.scoreTotal += *answer.Score
					group.scores++
				}
			}
		}
		label := labels[observation.Key]
		switch observation.Task {
		case "worth":
			s.Metrics.add(label.Worth, observation.Result.Answers["worth"], failed)
		case "breaking":
			s.Metrics.add(label.Breaking, observation.Result.Answers["breaking"], failed)
		case "same_event":
			s.Metrics.add(label.SameEvent, observation.Result.Answers["same_event"], failed)
		}
	}
	stages := map[string]string{"decision_newsworthy": "worth", "decision_importance": "newsworthiness", "decision_breaking": "breaking", "decision_same_story": "same_event", "decision_topic": "topics"}
	for _, event := range events {
		group := groups[event.Model+"/"+stages[event.Stage]]
		if group == nil {
			continue
		}
		group.stats.Attempts++
		if event.EstimatedUSD == nil {
			group.stats.UnknownCost++
		} else if cost := usage.ChargeMicroUSD(event); cost != nil {
			group.cost += *cost
		}
		if charge := usage.ChargeMicroUSD(event); charge != nil {
			group.stats.RetainedMicroUSD += *charge
		}
	}
	result := []Statistics{}
	for _, key := range order {
		group := groups[key]
		s := group.stats
		s.Metrics.finish()
		s.MedianMS, s.P95MS = Percentile(group.latencies, 0.5), Percentile(group.latencies, 0.95)
		if group.scores > 0 {
			mean := group.scoreTotal / float64(group.scores)
			s.MeanScore = &mean
		}
		if s.UnknownCost < s.Attempts || s.Attempts == 0 {
			cost := group.cost.Dollars()
			s.KnownCostUSD = &cost
		}
		result = append(result, s)
	}
	return result
}
