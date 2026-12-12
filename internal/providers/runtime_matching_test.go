package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestAnthropicMatcherSavedEffortNoneAndOutputCeiling(t *testing.T) {
	provider := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model     string         `json:"model"`
			System    string         `json:"system"`
			Thinking  map[string]any `json:"thinking"`
			MaxTokens int            `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Model != DefaultAnthropicTextModel || body.MaxTokens != domain.StoryMatchOutputTokens || len(body.Thinking) != 1 || body.Thinking["type"] != "disabled" || !strings.HasPrefix(body.System, MatcherCoreInstructions+"\n\n") {
			t.Errorf("matcher lost saved effort, core prompt or output ceiling: %+v", body)
		}
		w.Write([]byte(anthropicSuccess))
	})
	provider.model = DefaultAnthropicTextModel
	matcher := withRoleSettings(provider, domain.RoleMatcher, domain.RoleModelSettings{Effort: "none"})
	_, err := matcher.GenerateJSON(context.Background(), JSONRequest{Task: "story_matching", Instructions: "Return a fixture.", Input: "fixture", Schema: json.RawMessage(`{"type":"object"}`), MaxOutputTokens: domain.StoryMatchOutputTokens, Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
}
