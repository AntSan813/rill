package usage

import "sort"

type Totals struct {
	Requests           int     `json:"requests"`
	Retries            int     `json:"retries"`
	FailedRequests     int     `json:"failed_requests"`
	AdmissionCharges   int     `json:"admission_charges"`
	UnresolvedAttempts int     `json:"unresolved_attempts"`
	UnadmittedRequests int     `json:"unadmitted_requests"`
	UnknownUsage       int     `json:"unknown_usage"`
	UnpricedRequests   int     `json:"unpriced_requests"`
	EstimatedUSD       float64 `json:"estimated_usd"`
	InputTokens        int64   `json:"input_tokens"`
	OutputTokens       int64   `json:"output_tokens"`
	CachedInputTokens  int64   `json:"cached_input_tokens"`
	ThinkingTokens     int64   `json:"thinking_tokens"`
}

func (totals *Totals) add(event Event) {
	totals.Requests++
	if event.Admission == nil {
		totals.UnadmittedRequests++
	} else {
		totals.AdmissionCharges++
		if event.Admission.State != "settled" {
			totals.UnresolvedAttempts++
		}
	}
	if event.Attempt > 1 {
		totals.Retries++
	}
	if event.Outcome != "response" && event.Outcome != "reserved" {
		totals.FailedRequests++
	}
	if event.Tokens == nil {
		totals.UnknownUsage++
	} else {
		totals.InputTokens += event.Tokens.Input
		totals.OutputTokens += event.Tokens.Output
		totals.CachedInputTokens += event.Tokens.CachedInput
		totals.ThinkingTokens += event.Tokens.Thinking
	}
	if event.EstimatedUSD == nil {
		totals.UnpricedRequests++
	} else {
		totals.EstimatedUSD += *event.EstimatedUSD
	}
}

type ModelSummary struct {
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	Namespace string `json:"namespace"`
	Totals
}
type StageSummary struct {
	Stage string `json:"stage"`
	Totals
}
type Summary struct {
	Total  Totals         `json:"total"`
	Models []ModelSummary `json:"models"`
	Stages []StageSummary `json:"stages"`
}

func Summarize(events []Event) Summary {
	result := Summary{Models: []ModelSummary{}, Stages: []StageSummary{}}
	models := map[string]*ModelSummary{}
	stages := map[string]*StageSummary{}
	for _, event := range events {
		result.Total.add(event)
		key := (Rate{Provider: event.Provider, Model: event.Model, Namespace: event.Namespace}).Key()
		if models[key] == nil {
			models[key] = &ModelSummary{Provider: event.Provider, Model: event.Model, Namespace: event.Namespace}
		}
		models[key].add(event)
		if stages[event.Stage] == nil {
			stages[event.Stage] = &StageSummary{Stage: event.Stage}
		}
		stages[event.Stage].add(event)
	}
	for _, model := range models {
		result.Models = append(result.Models, *model)
	}
	for _, stage := range stages {
		result.Stages = append(result.Stages, *stage)
	}
	sort.Slice(result.Models, func(i, j int) bool {
		a, b := result.Models[i], result.Models[j]
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.Namespace < b.Namespace
	})
	sort.Slice(result.Stages, func(i, j int) bool { return result.Stages[i].Stage < result.Stages[j].Stage })
	return result
}
