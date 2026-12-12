package api

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
)

// recordingPolicySpeech uses the actual durable transport reservation before
// each local response, so a changed rendering policy cannot hide overspending.
type recordingPolicySpeech struct {
	db       *store.Store
	at       time.Time
	requests []providers.DialogueSpeechRequest
}

func (*recordingPolicySpeech) Info() providers.Info {
	return providers.Info{Name: "recording-policy-fixture", Model: "fixture", Namespace: "fixture", Mode: "generated"}
}

func (*recordingPolicySpeech) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	return providers.Audio{}, errors.New("expected dialogue rendering")
}

func (speech *recordingPolicySpeech) reserve(ctx context.Context) error {
	info := speech.Info()
	scope := usage.Scope(ctx)
	_, err := speech.db.ReserveAttempt(ctx, usage.Operation{StationID: scope.StationID, ResourceID: scope.ResourceID, Stage: scope.Stage, Provider: info.Name, Model: info.Model, Namespace: info.Namespace, RequestTokens: &usage.Tokens{Input: 1, Output: 1}}, 1, speech.at, false, usage.Running{})
	return err
}

func (speech *recordingPolicySpeech) SynthesizeDialogue(ctx context.Context, request providers.DialogueSpeechRequest) (providers.Audio, error) {
	if err := speech.reserve(ctx); err != nil {
		return providers.Audio{}, err
	}
	speech.requests = append(speech.requests, request)
	return providers.Audio{PCM: make([]byte, 320), SampleRate: 16000, Channels: 1}, nil
}

func workflowRecordingFixture(t *testing.T) (*Server, domain.WorkflowOperation, domain.Segment, *recordingPolicySpeech) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "recording.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	speech := &recordingPolicySpeech{db: db, at: at}
	policy, err := db.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Stopped = false
	budget := usage.MicroUSD(1_000_000)
	policy.Limits = &usage.ProductionLimits{PeriodStart: at.Add(-time.Hour), PeriodEnd: at.Add(time.Hour), BudgetMicroUSD: &budget, ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: &budget, ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
	if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	pricing, err := db.PricingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	info := speech.Info()
	pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "1", Source: "local fixture"})
	if _, err := db.SavePricing(ctx, pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(ctx, []domain.Article{{URL: "https://example.com/legacy-recording", Publisher: "Local fixture", Title: "A fictional reporting fixture", Excerpt: "Reporting for the local recording fixture.", PublishedAt: at}}, at); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal("missing recording story fixture", err)
	}
	segment := domain.Segment{ID: "legacy-recording-segment", StoryID: stories[0].ID, StoryVersion: 1, CacheKey: "legacy-recording-script", Hosts: channel.Hosts}
	for i := range 3 {
		segment.Turns = append(segment.Turns, domain.Turn{HostID: channel.Hosts[i%len(channel.Hosts)].ID, Text: strings.TrimSpace(strings.Repeat([]string{"first ", "second ", "third "}[i], 350))})
	}
	show := domain.Show{ID: "legacy-recording-show", ChannelID: channel.ID, Hosts: channel.Hosts, CreatedAt: at, Items: []domain.ShowItem{{SegmentID: segment.ID, Position: 0}}}
	if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	server := &Server{Store: db, Producer: &editorial.Producer{Store: db, Text: providers.Preview{}, Channel: channel}, Audio: &audio.Manager{Dir: t.TempDir(), Speech: speech}}
	input := stationWorkflowInput{Actor: stationProductionActor(channel), SettingsVersion: channel.SettingsVersion, Models: server.currentWorkflowModels(ctx, server.Producer)}
	input.Models.SpeechAttempts = 3
	operation, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "legacy-recording-operation", Kind: "station_preparation", StationID: channel.ID, ResourceID: segment.StoryID, CreatedAt: at, Deadline: at.Add(time.Hour), Input: workflowJSON(input)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetWorkflowState(ctx, operation.ID, "running", "recording", "", workflowJSON(stationWorkflowResult{SegmentID: segment.ID}), at); err != nil {
		t.Fatal(err)
	}
	return server, operation, segment, speech
}

func TestWorkflowRecordingResumesLegacyPartiallyConsumedAllowance(t *testing.T) {
	ctx := context.Background()
	server, operation, segment, speech := workflowRecordingFixture(t)
	db, at := server.Store, speech.at
	info := speech.Info()
	legacyInput := workflowJSON(map[string]string{"segment_id": segment.ID, "speech": info.Fingerprint()})
	if _, _, err := db.EnsureWorkflowStage(ctx, domain.WorkflowStage{OperationID: operation.ID, Name: "recording", Input: legacyInput, MaxAttempts: 3}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.ClaimWorkflowStage(ctx, operation.ID, "recording", "old-worker", at); err != nil {
		t.Fatal(err)
	}
	oldAttempt := usage.WithScope(usage.WithWorkflowStage(ctx, operation.ID, "recording", "old-worker"), operation.StationID, segment.StoryID, "story_audio")
	if err := speech.reserve(oldAttempt); err != nil {
		t.Fatal(err)
	}
	if err := db.RetryWorkflowStage(ctx, operation.ID, "recording", "old-worker", "provider_busy", at); err != nil {
		t.Fatal(err)
	}
	result, err := server.recordWorkflowPublication(ctx, workflows.OperationRef{ID: operation.ID})
	if err != nil || result.State != "recorded" {
		t.Fatalf("legacy stage could not finish inside its frozen allowance: %+v %v", result, err)
	}
	stage, err := db.WorkflowStage(ctx, operation.ID, "recording")
	if err != nil || stage.Status != "done" || stage.MaxAttempts != 3 || stage.Attempts != 2 || stage.RenderingPolicy != "" || string(stage.Input) != string(legacyInput) {
		t.Fatalf("legacy stage policy or allowance changed: %+v %v", stage, err)
	}
	if len(speech.requests) != 1 || len(speech.requests[0].Turns) != 3 {
		t.Fatalf("legacy stage resumed with chunked speech: %+v", speech.requests)
	}
}

func TestWorkflowRecordingPinsChunkingAndAllowanceForNewStages(t *testing.T) {
	ctx := context.Background()
	server, operation, segment, speech := workflowRecordingFixture(t)
	result, err := server.recordWorkflowPublication(ctx, workflows.OperationRef{ID: operation.ID})
	if err != nil || result.State != "recorded" {
		t.Fatalf("new chunked stage could not finish: %+v %v", result, err)
	}
	stage, err := server.Store.WorkflowStage(ctx, operation.ID, "recording")
	if err != nil {
		t.Fatal(err)
	}
	if stage.RenderingPolicy != string(audio.DialogueChunksV1) || stage.MaxAttempts != 9 || stage.Attempts != 3 || stage.Status != "done" {
		t.Fatalf("new stage failed to pin matching chunking and allowance: %+v", stage)
	}
	if len(speech.requests) != 3 {
		t.Fatalf("new stage made %d requests; want three turn-aligned chunks", len(speech.requests))
	}
	for i, request := range speech.requests {
		if len(request.Turns) != 1 || !reflect.DeepEqual(request.Turns[0], segment.Turns[i]) {
			t.Fatalf("new stage's chunk %d changed the immutable script: %+v", i, request)
		}
	}
	if result, err := server.recordWorkflowPublication(ctx, workflows.OperationRef{ID: operation.ID}); err != nil || result.State != "recorded" || len(speech.requests) != 3 {
		t.Fatal("replayed recording stage did not reuse its saved result", result, err, len(speech.requests))
	}
	// Pre-release workers pin precisely these two input fields. A newly saved
	// rendering policy must not make their existing strict input check fail.
	legacyInput := workflowJSON(map[string]string{"segment_id": segment.ID, "speech": speech.Info().Fingerprint()})
	retained, created, err := server.Store.EnsureWorkflowStage(ctx, domain.WorkflowStage{OperationID: operation.ID, Name: "recording", Input: legacyInput, MaxAttempts: 3})
	if err != nil || created || retained.MaxAttempts != 9 || retained.Attempts != 3 || retained.RenderingPolicy != stage.RenderingPolicy || retained.Status != "done" {
		t.Fatal("legacy worker rejected a new stage or reset its frozen allowance", retained, created, err)
	}
}
