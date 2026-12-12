package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestOperationRetrySettingsAPIPreservesAndClearsOverrides(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	attachModelRuntime(t, s, providers.Config{TextProvider: "preview", SpeechProvider: "none"}, nil)
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	attempts, timeout := 4, 95
	body := modelUpdate(1, providers.ModelSelection{Provider: "preview"}, providers.ModelSelection{Provider: "none"}, false).(map[string]any)
	body["roles"] = map[domain.AIRole]domain.RoleModelSettings{domain.RoleReviewer: {Retries: &domain.RetryOverrides{MaxAttempts: &attempts}}}
	body["speech_retries"] = domain.RetryOverrides{RequestTimeoutSeconds: &timeout}
	saved := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 200, admin))
	if saved.Settings.SpeechRetries == nil || *saved.Settings.SpeechRetries.RequestTimeoutSeconds != 95 || saved.Settings.Roles[domain.RoleReviewer].Retries == nil || *saved.Settings.Roles[domain.RoleReviewer].Retries.MaxAttempts != 4 {
		t.Fatal("save omitted retry overrides", saved.Settings)
	}
	kept := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, modelUpdate(saved.Settings.Revision, saved.Settings.Text, saved.Settings.Speech, false), 200, admin))
	if kept.Settings.SpeechRetries == nil || kept.Settings.Revision != saved.Settings.Revision || kept.Settings.Roles[domain.RoleReviewer].Retries == nil {
		t.Fatal("legacy save cleared overrides or created a no-op revision", kept.Settings)
	}
	body = modelUpdate(kept.Settings.Revision, kept.Settings.Text, kept.Settings.Speech, false).(map[string]any)
	body["speech_retries"] = map[string]any{}
	body["roles"] = map[string]any{}
	cleared := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 200, admin))
	if cleared.Settings.SpeechRetries != nil || len(cleared.Settings.Roles) != 0 || cleared.Settings.Revision != saved.Settings.Revision+1 {
		t.Fatal("explicit clear did not restore provider defaults", cleared.Settings)
	}
	for _, invalid := range []any{map[string]any{"max_attempts": 0}, map[string]any{"request_timeout_seconds": 601}, "bad"} {
		body["revision"] = cleared.Settings.Revision
		body["speech_retries"] = invalid
		bad := secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 400, admin)
		if !strings.Contains(bad.Body.String(), "invalid_retries") {
			t.Fatal("invalid retry policy did not return a plain typed error", bad.Body.String())
		}
	}
	settings, _, err := s.Store.ModelSettings(context.Background())
	if err != nil || settings.Revision != cleared.Settings.Revision {
		t.Fatal("invalid retries changed settings", settings, err)
	}
	read := secureRequest(t, h, nil, "GET", modelSettingsPath, nil, 200, admin)
	var spend struct {
		OperationSpend []struct {
			Operation string `json:"operation"`
			Spent     int64  `json:"spent_microusd"`
		} `json:"operation_spend"`
	}
	if json.Unmarshal(read.Body.Bytes(), &spend) != nil || len(spend.OperationSpend) != 8 {
		t.Fatal("AI page omitted the eight ledger spend rows", read.Body.String())
	}
}

func TestOperationEffortSettingsValidateBeforeSaveAndPreservePinnedJobs(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	calls := 0
	client := &http.Client{Transport: productionTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("fixture forbids provider calls")
	})}
	runtime := attachModelRuntime(t, s, providers.Config{TextProvider: "anthropic", SpeechProvider: "none", AnthropicKey: "fixture"}, client)
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	pinned := runtime.Pin(context.Background())
	body := modelUpdate(1, providers.ModelSelection{Provider: "anthropic", Model: providers.DefaultAnthropicTextModel}, providers.ModelSelection{Provider: "none"}, false).(map[string]any)
	body["roles"] = map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: "low"}, domain.RoleReviewer: {Effort: "high"}}
	saved := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 200, admin))
	if saved.Settings.Roles[domain.RoleWriter].Effort != "low" || saved.Settings.Roles[domain.RoleReviewer].Effort != "high" || saved.Settings.Revision != 2 {
		t.Fatal("effort-only settings did not persist", saved.Settings)
	}
	old, _ := providers.SnapshotFromContext(pinned)
	if old.Efforts[domain.RoleWriter] != "" || runtime.Current().Efforts[domain.RoleWriter] != "low" {
		t.Fatal("save replaced already pinned effort", old, runtime.Current())
	}
	for _, effort := range []string{"unsupported", "LOW"} {
		body["revision"] = saved.Settings.Revision
		body["roles"] = map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: effort}}
		bad := secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 400, admin)
		if !strings.Contains(bad.Body.String(), "unsupported_effort") {
			t.Fatal("invalid effort did not return typed error", bad.Body.String())
		}
	}
	opus := providers.ModelSelection{Provider: "anthropic", Model: "claude-opus-5-5"}
	body["roles"] = map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Model: &opus, Effort: "none"}}
	bad := secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 400, admin)
	if !strings.Contains(bad.Body.String(), "unsupported_effort") || !strings.Contains(bad.Body.String(), "always on") {
		t.Fatal("unsupported native combination silently accepted", bad.Body.String())
	}
	settings, _, err := s.Store.ModelSettings(context.Background())
	if err != nil || settings.Revision != saved.Settings.Revision || settings.Roles[domain.RoleWriter].Effort != "low" || calls != 0 {
		t.Fatal("invalid saves mutated settings or dispatched a provider", settings, calls, err)
	}
	body["roles"] = map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: "default"}}
	cleared := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 200, admin))
	if len(cleared.Settings.Roles) != 0 {
		t.Fatal("default did not clear overrides", cleared.Settings)
	}
	// A normalized default save is a legacy no-op and must not add an audit revision.
	body["revision"] = cleared.Settings.Revision
	noOp := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 200, admin))
	if noOp.Settings.Revision != cleared.Settings.Revision || calls != 0 {
		t.Fatal("default save was not a provider-free no-op", noOp.Settings, calls)
	}
}
