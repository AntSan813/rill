package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestStoryMatchingTransportLeavesRetriesToReceipt(t *testing.T) {
	for _, status := range []int{200, 429, 500, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			provider := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body struct {
					MaxTokens int `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.MaxTokens != domain.StoryMatchOutputTokens {
					t.Error("matching output allocation changed", body, err)
				}
				w.WriteHeader(status)
				w.Write([]byte(`{"stop_reason":"max_tokens","content":[]}`))
			})
			provider.model = DefaultAnthropicTextModel
			attempts := domain.StoryMatchTransportAttempts + 1
			matcher := withRoleSettings(provider, domain.RoleMatcher, domain.RoleModelSettings{Effort: "none", Retries: &domain.RetryOverrides{MaxAttempts: &attempts}})
			_, err := matcher.GenerateJSON(context.Background(), JSONRequest{Task: "story_matching", Instructions: "Return a fixture.", Input: "fixture", Schema: json.RawMessage(`{"type":"object"}`), MaxOutputTokens: domain.StoryMatchOutputTokens})
			if calls != domain.StoryMatchTransportAttempts {
				t.Fatal("transport bought retries before receipt routing", calls, err)
			}
			if status == 200 {
				var limit *OutputLimitError
				if !errors.As(err, &limit) || limit.OutputTokens != domain.StoryMatchOutputTokens {
					t.Fatal("output limit was hidden or grew past the matching ceiling", err)
				}
			} else if !IsTransient(err) {
				t.Fatal("transient HTTP failure was hidden", err)
			}
		})
	}
}
