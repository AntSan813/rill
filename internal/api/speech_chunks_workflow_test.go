package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/testsuite"
)

type chunkRetryTransport struct {
	fallback  http.RoundTripper
	calls     atomic.Int32
	failThird bool
}

func (f *chunkRetryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if scope := usage.Scope(r.Context()); scope.Stage == "speech" || scope.Stage == "story_audio" {
		attempt := f.calls.Add(1)
		if f.failThird && attempt == 3 {
			return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"closed fixture retry"}}`)), Request: r}, nil
		}
	}
	return f.fallback.RoundTrip(r)
}

// Exercise real durable stage admission, not just the PCM transport. Each
// chunk and retry must reserve a separate attempt from the saved allowance.
func TestDurableChunkedSpeechAdmission(t *testing.T) {
	for _, tc := range []struct {
		name               string
		words              []int
		retry              bool
		calls, maxAttempts int
	}{
		{"four chunks", []int{400, 400, 400, 300}, false, 4, 12},
		{"third chunk retries", []int{500, 500, 500}, true, 4, 9},
		{"existing short request", []int{220, 220}, false, 1, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, h := setup(t, testSpeech{})
			f, gate, _ := finitePreparationFixture(t, s, 20)
			f.finishReview()
			f.finishSpeech()
			transport := &chunkRetryTransport{fallback: f, failThird: tc.retry}
			_, speech, err := providers.NewRegistry().Build(providers.Config{TextProvider: "gemini", SpeechProvider: "gemini", TextModel: "gemini-local-fixture", SpeechModel: "gemini-local-fixture-tts", GeminiKey: "local-fixture-only", GeminiBaseURL: "https://local-fixture.example"}, &http.Client{Transport: transport})
			if err != nil {
				t.Fatal(err)
			}
			providers.RecordUsage(speech, s.Store)
			if err := providers.ConfigureAdmission(speech, gate); err != nil {
				t.Fatal(err)
			}
			s.Audio.Speech = speech
			importFinitePreparationReport(t, s)
			stories, err := s.Store.Stories(ctx)
			if err != nil || len(stories) != 1 {
				t.Fatal("missing fixture story", err)
			}
			station := s.Producer.SnapshotChannel()
			story := stories[0]
			segment := domain.Segment{ID: "prepared-long-script", CacheKey: "prepared-long-script", ChannelID: station.ID, StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: story.Development(), Title: story.Title, Mode: "new", Sources: story.Sources, Hosts: station.Hosts, CreatedAt: now, Writer: "fixture", Review: "model-reviewed", WritingEvidenceVersion: "reporting-input-v2"}
			for i, count := range tc.words {
				segment.Turns = append(segment.Turns, domain.Turn{HostID: station.Hosts[i%2].ID, Text: strings.Repeat(string(rune('a'+i))+" ", count), Kind: "commentary"})
			}
			show := domain.Show{ID: "prepared-long-show", ChannelID: station.ID, Hosts: station.Hosts, CreatedAt: now, Items: []domain.ShowItem{{StoryID: story.ID, SegmentID: segment.ID}}}
			if err := s.Store.Publish(ctx, show, []domain.Segment{segment}); err != nil {
				t.Fatal(err)
			}
			s.Workflows = &fixtureWorkflows{}
			path := "/v1/listeners/alice/stations/ai-tech"
			selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
			if selected == nil || !selected.ScriptReady {
				t.Fatal("existing v2 publication was not reused", selected)
			}
			var pending preparationEnvelope
			if err := json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, 202).Body.Bytes(), &pending); err != nil {
				t.Fatal(err)
			}
			operation, err := s.Store.Workflow(ctx, pending.Preparation.ID)
			if err != nil {
				t.Fatal(err)
			}
			run := func() workflows.StepResult {
				var suite testsuite.WorkflowTestSuite
				env := suite.NewTestWorkflowEnvironment()
				// The real closed Gemini transport retains its 10–20-second retry delay.
				env.SetTestTimeout(time.Minute)
				s.RegisterWorkflows(env)
				env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
				if err := env.GetWorkflowError(); err != nil {
					t.Fatal(err)
				}
				var result workflows.StepResult
				if err := env.GetWorkflowResult(&result); err != nil {
					t.Fatal(err)
				}
				return result
			}
			if result := run(); result.State != "ready" || result.Code != "" {
				t.Fatalf("chunked recording failed stage admission: %+v (transport calls %d)", result, transport.calls.Load())
			}
			stage, err := s.Store.WorkflowStage(ctx, operation.ID, "recording")
			if err != nil || stage.MaxAttempts != tc.maxAttempts || stage.Attempts != tc.calls || int(transport.calls.Load()) != tc.calls {
				t.Fatal("wrong chunk/retry allowance", stage, transport.calls.Load(), err)
			}
			if f.dialogue.Load() != 0 || f.review.Load() != 0 {
				t.Fatal("new length policy rewrote a prepared v2 publication")
			}
			before := transport.calls.Load()
			if result := run(); result.State != "ready" || transport.calls.Load() != before {
				t.Fatal("workflow replay repurchased completed chunks", result)
			}
		})
	}
}
