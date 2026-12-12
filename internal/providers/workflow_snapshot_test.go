package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

const workflowFixtureKey = "fixture-secret-never-in-workflow-snapshot"

func workflowModelConfig(attempts int) Config {
	return Config{TextProvider: "openai", SpeechProvider: "openai", TextModel: "saved-writer", SpeechModel: "saved-speech", OpenAIKey: workflowFixtureKey,
		ProviderDefinitions: map[string]ProviderDefinition{"openai": {ID: "openai", Name: "Fixture", APIType: "openai", BaseURL: "https://workflow-fixture.invalid/v1", Limits: ProviderLimits{MaxAttempts: attempts, MaxRetryWaitSeconds: 60}}}}
}

func frozenWorkflowModels(t *testing.T, value WorkflowModels) WorkflowModels {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{workflowFixtureKey, "Bearer ", "Authorization", "https://workflow-fixture.invalid"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatal("serialized workflow configuration contains credentials or transport configuration")
		}
	}
	var frozen WorkflowModels
	if err := json.Unmarshal(raw, &frozen); err != nil {
		t.Fatal(err)
	}
	return frozen
}

func TestWorkflowSnapshotUsesEffectiveBuiltinAttemptDefaults(t *testing.T) {
	config := workflowModelConfig(1)
	config.ProviderDefinitions = nil
	runtime, _ := runtimeFixture(t, config, &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
		t.Fatal("snapshot check dispatched transport")
		return nil, nil
	})}, nil, nil)
	saved := runtime.DescribeWorkflowModels(runtime.Current())
	for _, role := range domain.TextRoles() {
		if saved.Attempts[role] != 1 {
			t.Fatalf("builtin %s attempt limit changed: %d", role, saved.Attempts[role])
		}
	}
	if saved.SpeechAttempts != 1 {
		t.Fatalf("builtin speech attempt limit changed: %d", saved.SpeechAttempts)
	}
	if _, err := runtime.RestoreWorkflowModels(saved); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowSnapshotRestoresSavedRolesInstructionsAndOperationPolicies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type sent struct {
			model, instructions string
			timeout             time.Duration
		}
		var requests []sent
		reviewerAttempts := 0
		client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
			if request.Header.Get("Authorization") != "Bearer "+workflowFixtureKey {
				t.Fatal("restored transport did not resolve its server-side credential")
			}
			raw, _ := io.ReadAll(request.Body)
			var body struct {
				Model        string `json:"model"`
				Instructions string `json:"instructions"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatal(err)
			}
			deadline, ok := request.Context().Deadline()
			if !ok {
				t.Fatal("restored operation lost its request timeout")
			}
			requests = append(requests, sent{body.Model, body.Instructions, deadline.Sub(time.Now())})
			if body.Model == "saved-reviewer" {
				reviewerAttempts++
				if reviewerAttempts == 1 {
					return fixtureResponse(request, 503, `{}`), nil
				}
			}
			if body.Model == "saved-speech" {
				return fixtureResponse(request, 200, "\x00\x00"), nil
			}
			return fixtureResponse(request, 200, `{"output":[{"content":[{"type":"output_text","text":"{}"}]}]}`), nil
		})}
		runtime, state := runtimeFixture(t, workflowModelConfig(3), client, nil, nil)
		reviewer := ModelSelection{Provider: "openai", Model: "saved-reviewer"}
		roles := map[domain.AIRole]domain.RoleModelSettings{
			domain.RoleWriter:   {AdditionalInstructions: "Saved writer guidance.", Retries: &domain.RetryOverrides{MaxAttempts: retryInt(3), RequestTimeoutSeconds: retryInt(5)}},
			domain.RoleReviewer: {Model: &reviewer, AdditionalInstructions: "Saved reviewer guidance.", Retries: &domain.RetryOverrides{MaxAttempts: retryInt(2), RequestTimeoutSeconds: retryInt(7)}},
		}
		pair, err := runtime.PrepareRoleSettings(state.Text, state.Speech, roles, &domain.RetryOverrides{MaxAttempts: retryInt(2), RequestTimeoutSeconds: retryInt(9)})
		if err != nil {
			t.Fatal(err)
		}
		saved := frozenWorkflowModels(t, runtime.DescribeWorkflowModels(pair))
		next, err := runtime.PrepareRoleSettings(ModelSelection{Provider: "openai", Model: "current-writer"}, ModelSelection{Provider: "openai", Model: "current-speech"}, map[domain.AIRole]domain.RoleModelSettings{
			domain.RoleReviewer: {AdditionalInstructions: "Current replacement guidance.", Retries: &domain.RetryOverrides{MaxAttempts: retryInt(1), RequestTimeoutSeconds: retryInt(1)}},
		}, &domain.RetryOverrides{MaxAttempts: retryInt(1), RequestTimeoutSeconds: retryInt(1)})
		if err != nil {
			t.Fatal(err)
		}
		runtime.Publish(2, next, state.SpeechIdentities)
		restored, err := runtime.RestoreWorkflowModels(saved)
		if err != nil || !saved.Matches(restored) {
			t.Fatal("saved configuration did not reconstruct", err)
		}
		if len(requests) != 0 {
			t.Fatal("snapshot construction/restoration dispatched a provider request")
		}
		ctx := runtime.Pin(WithSnapshot(context.Background(), restored))
		for _, role := range []domain.AIRole{domain.RoleWriter, domain.RoleReviewer} {
			if _, err := restored.TextProviderFor(role).GenerateJSON(ctx, JSONRequest{Task: "dialogue", Instructions: "Locked editorial core.", Input: map[string]string{"story": "fixture"}}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := restored.Speech.Synthesize(ctx, SpeechRequest{Text: "A fixture line.", Voice: "marin"}); err != nil {
			t.Fatal(err)
		}
		if len(requests) != 4 || reviewerAttempts != 2 {
			t.Fatal("restored reviewer did not retain its retry allowance", requests, reviewerAttempts)
		}
		for i, request := range requests {
			model, timeout, guidance := "saved-reviewer", 7*time.Second, "Saved reviewer guidance."
			if i == 0 {
				model, timeout, guidance = "saved-writer", 5*time.Second, "Saved writer guidance."
			} else if i == 3 {
				model, timeout, guidance = "saved-speech", 9*time.Second, ""
			}
			if request.model != model || request.timeout != timeout || !strings.Contains(request.instructions, guidance) || strings.Contains(request.instructions, "Current replacement guidance.") {
				t.Fatal("an old operation adopted current model/instruction/timeout settings", request)
			}
		}
		pinned, ok := SnapshotFromContext(ctx)
		if !ok || pinned.Text.Info().Model != "saved-writer" || runtime.Current().Text.Info().Model != "current-writer" {
			t.Fatal("restoring/pinning one workflow replaced the active model settings")
		}
	})
}

func TestWorkflowSnapshotUnavailableOrChangedIdentityNeverFallsBack(t *testing.T) {
	var calls int
	client := &http.Client{Transport: attemptRoundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("fixture forbids provider transport")
	})}
	runtime, _ := runtimeFixture(t, workflowModelConfig(3), client, nil, nil)
	saved := frozenWorkflowModels(t, runtime.DescribeWorkflowModels(runtime.Current()))
	for _, scenario := range []string{"missing_credential", "changed_endpoint", "changed_saved_identity", "invalid_saved_attempts"} {
		t.Run(scenario, func(t *testing.T) {
			config := workflowModelConfig(3)
			config.TextProvider, config.SpeechProvider = "preview", "none"
			if scenario == "missing_credential" {
				config.OpenAIKey = ""
			}
			if scenario == "changed_endpoint" {
				definition := config.ProviderDefinitions["openai"]
				definition.BaseURL = "https://different-fixture.invalid/v1"
				config.ProviderDefinitions["openai"] = definition
			}
			current, _ := runtimeFixture(t, config, client, nil, nil)
			frozen := frozenWorkflowModels(t, saved)
			if scenario == "changed_saved_identity" {
				identity := frozen.Identities[domain.RoleReviewer]
				identity.Model = "other-reviewer"
				frozen.Identities[domain.RoleReviewer] = identity
			}
			if scenario == "invalid_saved_attempts" {
				frozen.Attempts[domain.RoleReviewer] = 0
			}
			if _, err := current.RestoreWorkflowModels(frozen); !errors.Is(err, ErrWorkflowConfiguration) {
				t.Fatal("unreconstructable snapshot silently used current settings", err)
			}
			if current.Current().Text.Info().Mode != "preview" {
				t.Fatal("failed restore replaced active configuration")
			}
		})
	}
	if calls != 0 {
		t.Fatal("configuration rejection dispatched a provider request", calls)
	}
}

func TestWorkflowSnapshotProviderDefaultAttemptsRemainFrozenAfterEdit(t *testing.T) {
	for _, speech := range []bool{false, true} {
		t.Run(map[bool]string{false: "reviewer", true: "speech"}[speech], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
					calls++
					return fixtureResponse(request, 503, `{}`), nil
				})}
				original, _ := runtimeFixture(t, workflowModelConfig(1), client, nil, nil)
				saved := frozenWorkflowModels(t, original.DescribeWorkflowModels(original.Current()))
				if saved.Attempts[domain.RoleReviewer] != 1 || saved.SpeechAttempts != 1 {
					t.Fatal("fixture did not capture the original provider limit", saved.Attempts, saved.SpeechAttempts)
				}
				current, _ := runtimeFixture(t, workflowModelConfig(2), client, nil, nil)
				restored, err := current.RestoreWorkflowModels(saved)
				if err != nil {
					t.Fatal(err)
				}
				ctx := WithSnapshot(context.Background(), restored)
				if speech {
					_, err = restored.Speech.Synthesize(ctx, SpeechRequest{Text: "One exact fixture.", Voice: "marin"})
				} else {
					_, err = restored.TextProviderFor(domain.RoleReviewer).GenerateJSON(ctx, JSONRequest{Task: "editorial_review"})
				}
				if !IsTransient(err) || calls != 1 {
					t.Fatal("restored adapter adopted a changed provider-default attempt limit", calls, err)
				}
				if !saved.Matches(restored) || restored.Retries[domain.RoleReviewer] != nil || restored.SpeechRetries != nil {
					t.Fatal("effective retry construction changed original inherited-policy metadata")
				}
			})
		})
	}
}
