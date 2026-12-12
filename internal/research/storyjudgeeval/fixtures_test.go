package storyjudgeeval

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/usage"
)

func TestFixturesUseExactStoryIdentityAndRejectOtherEndpoints(t *testing.T) {
	fixtures := []byte(`{"s1":{"fit":true,"weight":"segment","kind":"news","reason":"first"},"s2":{"fit":false,"weight":"skip","kind":"event_promotion","reason":"second"}}`)
	client, err := FixtureClient(fixtures, testStories())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"s2", "s1", "s2"} {
		request, _ := http.NewRequestWithContext(usage.WithScope(context.Background(), "station", id, "story_judge"), http.MethodPost, FixtureEndpoint+"/chat/completions", strings.NewReader(`{}`))
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(response.Body)
		response.Body.Close()
		var envelope struct {
			Choices []struct {
				Message struct{ Content string } `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil || len(envelope.Choices) != 1 {
			t.Fatal("invalid synthetic transport envelope", string(data), err)
		}
		want := "first"
		if id == "s2" {
			want = "second"
		}
		if !strings.Contains(envelope.Choices[0].Message.Content, want) {
			t.Fatal("fixture was selected by call order instead of story identity")
		}
	}
	for _, endpoint := range []string{"https://example.invalid/v1/chat/completions", FixtureEndpoint + "/responses"} {
		request, _ := http.NewRequestWithContext(usage.WithScope(context.Background(), "station", "s1", "story_judge"), http.MethodPost, endpoint, nil)
		if _, err := client.Do(request); err == nil {
			t.Fatal("synthetic client allowed another endpoint")
		}
	}
}

func TestFixturesRequireExactDatasetCoverage(t *testing.T) {
	for _, data := range []string{`null`, `{}`, `{"s1":{}}`, `{"s1":{},"unknown":{}}`} {
		if _, err := FixtureClient([]byte(data), testStories()); err == nil {
			t.Fatal("mismatched fixtures were accepted", data)
		}
	}
	client, err := FixtureClient(DefaultFixtures(testStories()), testStories())
	if err != nil || client.Transport == nil || !FixtureRate().Valid() {
		t.Fatal("default dry-run fixtures are unusable", err)
	}
}
