package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/research/storyjudgeeval"
	"github.com/AntSan813/rill/internal/usage"
)

func fixtureWriterComparison() (writerComparison, providers.Config) {
	role := func(model, effort string) domain.RoleModelSettings {
		return domain.RoleModelSettings{Model: &domain.ModelSelection{Provider: "openai-compatible", Model: model}, Effort: effort}
	}
	return writerComparison{Version: 1, Reviewer: role("synthetic-checker", "low"), Writers: []writerCandidate{{ID: "fixture-low", Settings: role("synthetic-writer-low", "low")}, {ID: "fixture-none", Settings: role("synthetic-writer-none", "none")}}}, storyjudgeeval.FixtureConfig()
}

func fixtureWriterRates(comparison writerComparison) []usage.Rate {
	selections := []domain.RoleModelSettings{comparison.Reviewer}
	for _, candidate := range comparison.Writers {
		selections = append(selections, candidate.Settings)
	}
	rates := []usage.Rate{}
	for _, role := range selections {
		rates = append(rates, usage.Rate{Provider: role.Model.Provider, Model: role.Model.Model, Namespace: domain.Hash(storyjudgeeval.FixtureEndpoint), InputPerMillion: "1", OutputPerMillion: "1", CachedInputPerMillion: "1", Source: "Synthetic writer comparison fixture; not an actual provider price"})
	}
	return rates
}

type writerFixtureStep struct {
	Model  string          `json:"model"`
	Task   string          `json:"task"`
	Effort string          `json:"effort"`
	Output json.RawMessage `json:"output"`
}

type writerFixtureTransport struct {
	steps map[string][]writerFixtureStep
	next  map[string]int
}

func defaultWriterFixtures(inputs writerInputs, comparison writerComparison) ([]byte, error) {
	fixtures := map[string][]writerFixtureStep{}
	for _, candidate := range comparison.Writers {
		for _, input := range inputs.Inputs {
			spec, err := writerPolicySpec(candidate, input.Spec)
			if writerSkipReason(err) != "" {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("fixture writer input: %w", err)
			}
			policy := spec.Channel.CurationSettings()
			dialogue := providers.Dialogue{Format: policy.AllowedFormats[0], Turns: []domain.Turn{{HostID: spec.Channel.Hosts[0].ID, Text: "Synthetic fixture statement. No model assessed this evidence.", Kind: "fact", SourceIDs: []string{spec.CitationIDs[0]}}, {HostID: spec.Channel.Hosts[1].ID, Text: "This synthetic dialogue tests only the pipeline.", Kind: "commentary", SourceIDs: []string{}}}}
			if dialogue.Format == domain.FormatExplainer || dialogue.Format == domain.FormatQuickTake {
				for i := range dialogue.Turns {
					dialogue.Turns[i].HostID = spec.Channel.Narrator().ID
				}
			}
			if spec.WritingEvidenceVersion == "formats-v1" {
				dialogue.FormatReason = "Synthetic fixture format choice; no quality assessment."
			}
			raw, err := json.Marshal(dialogue)
			if err != nil {
				return nil, err
			}
			fixtures[candidate.ID+"/"+input.ID] = []writerFixtureStep{{Model: candidate.Settings.Model.Model, Task: "dialogue", Effort: candidate.Settings.Effort, Output: raw}, {Model: comparison.Reviewer.Model.Model, Task: "editorial_review", Effort: comparison.Reviewer.Effort, Output: json.RawMessage(`{"approved":true,"issues":[]}`)}}
		}
	}
	return json.Marshal(fixtures)
}

func writerFixtureClient(data []byte) (*http.Client, error) {
	var fixtures map[string][]writerFixtureStep
	if err := json.Unmarshal(data, &fixtures); err != nil {
		return nil, err
	}
	if fixtures == nil {
		return nil, fmt.Errorf("writer fixtures must contain an object of response sequences")
	}
	for key, steps := range fixtures {
		if key == "" || len(steps) == 0 {
			return nil, fmt.Errorf("writer fixtures need nonempty resource keys and responses")
		}
		for _, step := range steps {
			if step.Model == "" || step.Task == "" || !json.Valid(step.Output) {
				return nil, fmt.Errorf("invalid writer fixture response")
			}
		}
	}
	return &http.Client{Transport: &writerFixtureTransport{steps: fixtures, next: map[string]int{}}}, nil
}

func (transport *writerFixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method == http.MethodGet && request.URL.String() == storyjudgeeval.FixtureEndpoint+"/models" {
		models := []any{}
		seen := map[string]bool{}
		for _, steps := range transport.steps {
			for _, step := range steps {
				if !seen[step.Model] {
					seen[step.Model] = true
					models = append(models, map[string]any{"id": step.Model, "supported_parameters": []string{"structured_outputs", "reasoning"}, "architecture": map[string]any{"output_modalities": []string{"text"}}, "reasoning": map[string]any{"supported_efforts": []string{"low", "high", "none"}}})
				}
			}
		}
		body, err := json.Marshal(map[string]any{"data": models})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body)), Request: request}, nil
	}
	if request.Method != http.MethodPost || request.URL.String() != storyjudgeeval.FixtureEndpoint+"/chat/completions" {
		return nil, fmt.Errorf("closed writer fixture rejects endpoint")
	}
	key := usage.Scope(request.Context()).ResourceID
	index := transport.next[key]
	steps := transport.steps[key]
	if index >= len(steps) {
		return nil, fmt.Errorf("closed writer fixture rejects unexpected request")
	}
	var payload struct {
		Model     string `json:"model"`
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		ResponseFormat struct {
			Schema struct {
				Name string `json:"name"`
			} `json:"json_schema"`
		} `json:"response_format"`
		MaxTokens int `json:"max_tokens"`
	}
	if json.NewDecoder(request.Body).Decode(&payload) != nil {
		return nil, fmt.Errorf("invalid fixture request")
	}
	step := steps[index]
	if payload.Model != step.Model || payload.ResponseFormat.Schema.Name != step.Task || payload.Reasoning.Effort != step.Effort || payload.MaxTokens <= 0 {
		return nil, fmt.Errorf("closed writer fixture rejects a model, task, effort or output-budget mismatch")
	}
	transport.next[key]++
	body, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": string(step.Output)}}}, "usage": map[string]any{"prompt_tokens": 120, "completion_tokens": 40, "cost": 0.00015}})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body)), Request: request}, nil
}
