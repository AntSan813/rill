package decisioneval

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// These synthetic envelopes record protocol shapes, not reviewed model speech
// or real decisions about any dataset item.
//
//go:embed testdata/answers.json
var FixtureAnswers []byte

type fixtureTransport struct {
	answers map[string]map[string]json.RawMessage
}

func FixtureClient(data []byte) (*http.Client, error) {
	var answers map[string]map[string]json.RawMessage
	if err := json.Unmarshal(data, &answers); err != nil {
		return nil, err
	}
	if len(answers) == 0 {
		return nil, fmt.Errorf("fixture answers are empty")
	}
	return &http.Client{Transport: fixtureTransport{answers: answers}}, nil
}

func (f fixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	data, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Model     string                     `json:"model"`
		Questions map[string]json.RawMessage `json:"questions"`
		Format    struct {
			Schema struct {
				Name string `json:"name"`
			} `json:"json_schema"`
		} `json:"response_format"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return nil, fmt.Errorf("invalid fixture request")
	}
	stage := payload.Format.Schema.Name
	if request.URL.Path == "/api/alpha/decisions" {
		for key := range payload.Questions {
			switch key {
			case "worth":
				stage = "decision_newsworthy"
			case "newsworthiness":
				stage = "decision_importance"
			case "breaking":
				stage = "decision_breaking"
			case "same_event":
				stage = "decision_same_story"
			default:
				if strings.HasPrefix(key, "topic_") {
					stage = "decision_topic"
				}
			}
		}
	} else if request.URL.Path != "/api/v1/chat/completions" {
		return nil, fmt.Errorf("fixture transport rejects this endpoint")
	}
	answer := f.answers[payload.Model][stage]
	if len(answer) == 0 {
		return nil, fmt.Errorf("missing fixture for model and task")
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(answer)), Request: request}, nil
}
