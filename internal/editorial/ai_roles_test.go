package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
)

type editorialRoleProbe struct {
	model    string
	requests []providers.JSONRequest
}

func (p *editorialRoleProbe) Info() providers.Info {
	return providers.Info{Name: "openai", Model: p.model, Mode: "generated"}
}
func (p *editorialRoleProbe) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	p.requests = append(p.requests, request)
	switch request.Task {
	case "editorial_review", "story_frame_review":
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	case "story_frame":
		return json.RawMessage(`{"group":false}`), nil
	case "transition_dialogue":
		return json.Marshal(editorial.TransitionDialogue{HostID: domain.DefaultChannel().Hosts[0].ID, Text: "From benchmarks, we turn to university research and its practical questions."})
	}
	return (providers.Preview{}).GenerateJSON(ctx, request)
}

func attachEditorialRoles(t *testing.T, p *editorial.Producer, roles map[domain.AIRole]domain.RoleModelSettings) (*providers.Runtime, map[string]*editorialRoleProbe, providers.ModelState) {
	t.Helper()
	probes := map[string]*editorialRoleProbe{}
	registry := providers.NewRegistry()
	registry.RegisterText("openai", func(c providers.Config, _ *http.Client) (providers.TextProvider, error) {
		probe := &editorialRoleProbe{model: c.TextModel}
		probes[c.TextModel] = probe
		return probe, nil
	})
	state := providers.InitialModelState(providers.Info{Name: "openai", Model: "writer-model", Mode: "generated"}, providers.DisabledSpeech{}.Info())
	state.Roles = roles
	runtime, err := providers.NewRuntime(registry, providers.Config{TextProvider: "openai", TextModel: "writer-model", SpeechProvider: "none", OpenAIKey: "fixture"}, nil, nil, nil, providers.ModelSettings{Revision: 1, Text: state.Text, Speech: state.Speech, Roles: roles}, state)
	if err != nil {
		t.Fatal(err)
	}
	p.Models = runtime
	return runtime, probes, state
}

func publishEditorialRoles(t *testing.T, runtime *providers.Runtime, state providers.ModelState, roles map[domain.AIRole]domain.RoleModelSettings) {
	t.Helper()
	pair, err := runtime.PrepareRoles(state.Text, state.Speech, roles)
	if err != nil {
		t.Fatal(err)
	}
	runtime.Publish(runtime.Current().Revision+1, pair, state.SpeechIdentities)
}

func TestDialogueUsesIndependentReviewerAndRoleInstructionCache(t *testing.T) {
	db, p := setup(t)
	importAll(t, db, source("role-dialogue", "Fictional AI researchers examine a distinct report"))
	reviewer := domain.ModelSelection{Provider: "openai", Model: "reviewer-model"}
	roles := map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {AdditionalInstructions: "Use practical examples."}, domain.RoleReviewer: {Model: &reviewer, AdditionalInstructions: "Check exact source dates."}}
	runtime, probes, state := attachEditorialRoles(t, p, roles)
	pool, err := p.ListeningPool(context.Background(), "alice", false, now)
	if err != nil || len(pool) != 1 {
		t.Fatal(pool, err)
	}
	prepared, err := p.PrepareListening(context.Background(), pool[0].CoverageID, "alice", false)
	if err != nil || prepared.Segment.Review != "model-reviewed" {
		t.Fatal(prepared.Segment, err)
	}
	if len(probes["writer-model"].requests) != 1 || len(probes["reviewer-model"].requests) != 1 || !strings.Contains(probes["writer-model"].requests[0].Instructions, "Use practical examples.") || !strings.Contains(probes["reviewer-model"].requests[0].Instructions, "Check exact source dates.") {
		t.Fatal("dialogue/review used the wrong model or prompt", probes)
	}
	storedBefore, err := db.Segment(context.Background(), prepared.Segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	roles[domain.RoleReviewer] = domain.RoleModelSettings{Model: &reviewer, AdditionalInstructions: "Changed checks for future work."}
	publishEditorialRoles(t, runtime, state, roles)
	reused, err := p.PrepareListening(context.Background(), pool[0].CoverageID, "alice", false)
	storedAfter, readErr := db.Segment(context.Background(), prepared.Segment.ID)
	if err != nil || readErr != nil || reused.Segment.ID != prepared.Segment.ID || domain.JSONHash(storedAfter) != domain.JSONHash(storedBefore) || len(probes["reviewer-model"].requests) != 1 {
		t.Fatal("role edit changed/repurchased an immutable publication", err, readErr)
	}
}

func TestGroupingRoleInstructionChangeRetriesOnlyUnapprovedAssessment(t *testing.T) {
	db, p := setup(t)
	importAll(t, db, source("role-group", "Fictional AI evaluation considers one precise question"))
	group := domain.ModelSelection{Provider: "openai", Model: "grouping-model"}
	roles := map[domain.AIRole]domain.RoleModelSettings{domain.RoleGrouping: {Model: &group, AdditionalInstructions: "Keep ambiguous relationships separate."}}
	runtime, probes, state := attachEditorialRoles(t, p, roles)
	stories, _ := db.Stories(context.Background())
	for i := 0; i < 2; i++ {
		if changed, err := p.AssessStoryline(context.Background(), stories[0].ID, "alice", false); err != nil || changed {
			t.Fatal(changed, err)
		}
	}
	if len(probes[group.Model].requests) != 1 || len(probes["writer-model"].requests) != 0 || !strings.Contains(probes[group.Model].requests[0].Instructions, "Keep ambiguous relationships separate.") {
		t.Fatal("grouping role or exact failed cache was ignored")
	}
	roles[domain.RoleGrouping] = domain.RoleModelSettings{Model: &group, AdditionalInstructions: "Changed grouping guidance."}
	publishEditorialRoles(t, runtime, state, roles)
	if changed, err := p.AssessStoryline(context.Background(), stories[0].ID, "alice", false); err != nil || changed || len(probes[group.Model].requests) != 2 {
		t.Fatal("grouping prompt change reused an obsolete failed assessment", changed, err)
	}
}

func TestSegueRolePinsPromptAndSeparatesCache(t *testing.T) {
	p := &editorial.Producer{}
	segue := domain.ModelSelection{Provider: "openai", Model: "segue-model"}
	roles := map[domain.AIRole]domain.RoleModelSettings{domain.RoleSegue: {Model: &segue, AdditionalInstructions: "Prefer direct topic turns."}}
	runtime, probes, state := attachEditorialRoles(t, p, roles)
	cast := domain.DefaultChannel().Hosts
	from := domain.Segment{ID: "from", Title: "Model benchmarks compare inference methods"}
	to := domain.Segment{ID: "to", Title: "University research explores robotics evaluation methods"}
	ctx := p.PinModels(context.Background())
	old, err := p.PlanTransitionContext(ctx, "station", from, to, cast, 0, providers.Info{Name: "speech", Mode: "generated"})
	if err != nil || old.Writer.Model != segue.Model {
		t.Fatal("wrong segue role", old, err)
	}
	roles[domain.RoleSegue] = domain.RoleModelSettings{Model: &segue, AdditionalInstructions: "Prefer grounded connections."}
	publishEditorialRoles(t, runtime, state, roles)
	next, err := p.PlanTransition("station", from, to, cast, 0, providers.Info{Name: "speech", Mode: "generated"})
	if err != nil || old.Key == next.Key {
		t.Fatal("segue prompt edit reused cache", err)
	}
	if _, err := p.WriteTransition(context.Background(), old); !errors.Is(err, editorial.ErrTransitionUnavailable) {
		t.Fatal("stale unpinned plan dispatched changed prompt", err)
	}
	if _, err := p.WriteTransition(ctx, old); err != nil {
		t.Fatal("pinned segue did not finish", err)
	}
	if len(probes[segue.Model].requests) != 1 || !strings.Contains(probes[segue.Model].requests[0].Instructions, "Prefer direct topic turns.") {
		t.Fatal("pinned segue received wrong instructions")
	}
}
