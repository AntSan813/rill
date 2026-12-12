package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

type roleProbe struct {
	model    string
	requests []JSONRequest
	scopes   []usage.Operation
}

func (p *roleProbe) Info() Info { return Info{Name: "openai", Model: p.model, Mode: "generated"} }
func (p *roleProbe) GenerateJSON(ctx context.Context, request JSONRequest) (json.RawMessage, error) {
	p.requests = append(p.requests, request)
	p.scopes = append(p.scopes, usage.Scope(ctx))
	return json.RawMessage(`{}`), nil
}

func TestRoleModelsShareAdaptersAndPinInstructions(t *testing.T) {
	registry := NewRegistry()
	builds := map[string]int{}
	probes := map[string]*roleProbe{}
	registry.RegisterText("openai", func(c Config, _ *http.Client) (TextProvider, error) {
		builds[c.TextModel]++
		p := &roleProbe{model: c.TextModel}
		probes[c.TextModel] = p
		return p, nil
	})
	state := InitialModelState(Info{Name: "openai", Model: "default-model", Mode: "generated"}, DisabledSpeech{}.Info())
	custom := ModelSelection{Provider: "openai", Model: "gpt-5.6-luna"}
	state.Roles = map[domain.AIRole]domain.RoleModelSettings{
		domain.RoleReviewer: {Model: &custom, AdditionalInstructions: "Check exact dates."},
		domain.RoleMatcher:  {Model: &custom, AdditionalInstructions: "Prefer separate events when uncertain."},
	}
	settings := ModelSettings{Revision: 1, Text: state.Text, Speech: state.Speech, Roles: state.Roles}
	runtime, err := NewRuntime(registry, Config{TextProvider: "openai", TextModel: "default-model", SpeechProvider: "none", OpenAIKey: "fixture"}, nil, nil, nil, settings, state)
	if err != nil {
		t.Fatal(err)
	}
	pinned := runtime.Pin(usage.WithScope(context.Background(), "station", "report", ""))
	old, _ := SnapshotFromContext(pinned)
	if old.TextProviderFor(domain.RoleWriter) != old.Text || old.TextProviderFor(domain.RoleGrouping) != old.Text {
		t.Fatal("default roles do not share the default adapter")
	}
	for _, role := range []domain.AIRole{domain.RoleReviewer, domain.RoleMatcher} {
		if _, err := old.TextProviderFor(role).GenerateJSON(pinned, JSONRequest{Task: string(role), Instructions: "LOCKED CORE", Schema: json.RawMessage(`{"type":"object"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	probe := probes[custom.Model]
	if builds[custom.Model] != 1 || builds["default-model"] != 1 || len(probe.requests) != 2 {
		t.Fatal("roles rebuilt/shared the wrong adapter", builds, probe.requests)
	}
	for i, role := range []domain.AIRole{domain.RoleReviewer, domain.RoleMatcher} {
		request := probe.requests[i]
		if !strings.Contains(request.Instructions, "LOCKED CORE\n\n"+AdditionalInstructionBoundary) || !strings.Contains(request.Instructions, state.Roles[role].AdditionalInstructions) || probe.scopes[i].StationID != "station" || probe.scopes[i].ResourceID != "report" || probe.scopes[i].Stage != string(role) {
			t.Fatal("role lost locked prompt, additions or scope", request, probe.scopes[i])
		}
		if role == domain.RoleMatcher && !strings.HasPrefix(request.Instructions, MatcherCoreInstructions) {
			t.Fatal("matcher getter omitted the locked decision core")
		}
	}
	if UsageTrackingAvailable(old.TextProviderFor(domain.RoleMatcher)) || AdmissionAvailable(old.TextProviderFor(domain.RoleMatcher)) {
		t.Fatal("wrapper advertised capabilities the underlying adapter lacks")
	}
	if _, err := old.TextProviderFor(domain.RoleJudge).GenerateJSON(pinned, JSONRequest{Instructions: "Judge task"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(probes["default-model"].requests[0].Instructions, JudgeCoreInstructions) {
		t.Fatal("judge getter omitted the locked decision core")
	}
	next, err := runtime.PrepareRoles(state.Text, state.Speech, map[domain.AIRole]domain.RoleModelSettings{domain.RoleReviewer: {AdditionalInstructions: "New review guidance."}})
	if err != nil {
		t.Fatal(err)
	}
	runtime.Publish(2, next, state.SpeechIdentities)
	again, _ := SnapshotFromContext(runtime.Pin(pinned))
	if again.Revision != 1 || again.AdditionalInstructions[domain.RoleReviewer] != "Check exact dates." || runtime.Current().TextProviderFor(domain.RoleReviewer).Info().Model != "default-model" {
		t.Fatal("save changed a pinned job or follow-default resolution")
	}
	if _, err := again.TextProviderFor(domain.RoleReviewer).GenerateJSON(pinned, JSONRequest{Instructions: "LOCKED CORE"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(probe.requests[2].Instructions, "Check exact dates.") || strings.Contains(probe.requests[2].Instructions, "New review guidance.") {
		t.Fatal("old job received new instructions")
	}
	if builds[custom.Model] != 1 || builds["default-model"] != 1 {
		t.Fatal("settings saves rebuilt cached text adapters", builds)
	}
}

func TestRoleSettingsUnavailableAdapterDoesNotDispatch(t *testing.T) {
	runtime, state := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none"}, nil, nil, nil)
	missing := ModelSelection{Provider: "anthropic", Model: "claude-haiku-4-5"}
	if _, err := runtime.PrepareRoles(state.Text, state.Speech, map[domain.AIRole]domain.RoleModelSettings{domain.RoleJudge: {Model: &missing}}); !errors.Is(err, ErrModelNotReady) {
		t.Fatal("missing configured key accepted", err)
	}
	if runtime.Current().Revision != 1 {
		t.Fatal("failed prepare changed active settings")
	}
}

func TestOperationEffortPinsAcrossSavesAndWorkflowReplay(t *testing.T) {
	registry := NewRegistry()
	probe := &roleProbe{model: "gpt-5.6-luna"}
	registry.RegisterText("openai", func(Config, *http.Client) (TextProvider, error) { return probe, nil })
	state := InitialModelState(probe.Info(), DisabledSpeech{}.Info())
	state.Roles = map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: "low"}, domain.RoleReviewer: {Effort: "high"}}
	settings := ModelSettings{Revision: 1, Text: state.Text, Speech: state.Speech, Roles: state.Roles}
	runtime, err := NewRuntime(registry, Config{TextProvider: "openai", TextModel: probe.model, SpeechProvider: "none", OpenAIKey: "fixture"}, nil, nil, nil, settings, state)
	if err != nil {
		t.Fatal(err)
	}
	pinned := runtime.Pin(context.Background())
	old, _ := SnapshotFromContext(pinned)
	frozen := frozenWorkflowModels(t, runtime.DescribeWorkflowModels(old))
	next, err := runtime.PrepareRoles(state.Text, state.Speech, map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: "high"}})
	if err != nil {
		t.Fatal(err)
	}
	runtime.Publish(2, next, state.SpeechIdentities)
	restored, err := runtime.RestoreWorkflowModels(frozen)
	if err != nil || !frozen.Matches(restored) {
		t.Fatal("effort did not replay", err)
	}
	for _, pair := range []Snapshot{old, restored, runtime.Current()} {
		if _, err := pair.TextProviderFor(domain.RoleWriter).GenerateJSON(pinned, JSONRequest{}); err != nil {
			t.Fatal(err)
		}
		if _, err := pair.TextProviderFor(domain.RoleReviewer).GenerateJSON(pinned, JSONRequest{}); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []string{"low", "high", "low", "high", "high", ""} {
		if probe.requests[i].Effort != want {
			t.Fatalf("request %d adopted wrong effort: got %q want %q", i, probe.requests[i].Effort, want)
		}
	}
	corrupt := frozenWorkflowModels(t, frozen)
	role := corrupt.Roles[domain.RoleWriter]
	role.Effort = "high"
	corrupt.Roles[domain.RoleWriter] = role
	if frozen.Matches(next) || frozen.Matches(Snapshot{Text: old.Text, Speech: old.Speech, Roles: old.Roles, AdditionalInstructions: old.AdditionalInstructions, Retries: old.Retries}) {
		t.Fatal("workflow compatibility ignored lost effort")
	}
	if _, err := runtime.RestoreWorkflowModels(corrupt); err != nil {
		t.Fatal("valid frozen high effort cannot restore", err)
	}
}
