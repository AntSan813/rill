package storyjudgeeval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

const FixtureModel = "synthetic-story-judge"
const FixtureEndpoint = "https://synthetic.invalid/v1"

// Every default answer is identical so a dry run cannot masquerade as judging
// these headlines or secretly borrow the human ratings.
func DefaultFixtures(stories []Story) []byte {
	fixtures := map[string]json.RawMessage{}
	for _, story := range stories {
		fixtures[story.ID] = json.RawMessage(`{"fit":true,"weight":"segment","kind":"news","reason":"Synthetic fixture judgment; no model assessed this story."}`)
	}
	data, _ := json.Marshal(fixtures)
	return data
}

func FixtureConfig() providers.Config {
	return providers.Config{TextProvider: "openai-compatible", TextModel: FixtureModel, CompatibleBaseURL: FixtureEndpoint, CompatibleKey: "synthetic-fixture", SpeechProvider: "none"}
}

func FixtureRate() usage.Rate {
	return usage.Rate{Provider: "openai-compatible", Model: FixtureModel, Namespace: domain.Hash(FixtureEndpoint), InputPerMillion: "1", OutputPerMillion: "1", CachedInputPerMillion: "1", Source: "Synthetic fixture rate; not an actual provider price"}
}

type fixtureTransport struct {
	answers map[string]json.RawMessage
}

func FixtureClient(data []byte, stories []Story) (*http.Client, error) {
	var fixtures map[string]json.RawMessage
	if err := json.Unmarshal(data, &fixtures); err != nil {
		return nil, err
	}
	if len(fixtures) != len(stories) {
		return nil, fmt.Errorf("fixtures must contain one judgment for each story ID")
	}
	for _, story := range stories {
		if _, ok := fixtures[story.ID]; !ok {
			return nil, fmt.Errorf("missing fixture for story %q", story.ID)
		}
	}
	return &http.Client{Transport: fixtureTransport{answers: fixtures}}, nil
}

func (transport fixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.String() != FixtureEndpoint+"/chat/completions" || request.Method != http.MethodPost {
		return nil, fmt.Errorf("fixture transport rejects this endpoint")
	}
	answer, ok := transport.answers[usage.Scope(request.Context()).ResourceID]
	if !ok {
		return nil, fmt.Errorf("fixture transport rejects an unknown story")
	}
	data, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": string(answer)}}},
		"usage":   map[string]int{"prompt_tokens": 120, "completion_tokens": 40},
	})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(data)), Request: request}, nil
}
