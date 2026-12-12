package domain

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestProviderEntryModelSelections(t *testing.T) {
	for _, provider := range []string{"deepseek", "openrouter", "research-2"} {
		if !ValidModelSelection(ModelSelection{Provider: provider, Model: "owner/model-v2"}, true) {
			t.Fatalf("provider entry %q cannot select a model", provider)
		}
		if !ValidModelIdentity(ProviderInfo{Name: provider, Model: "custom-voice", Mode: "generated", Namespace: Hash("https://fixture.example/v1")}, false) {
			t.Fatalf("provider entry %q cannot preserve an exact speech identity", provider)
		}
	}
	for _, provider := range []string{"", "UPPER", "has space", "has/slash", "-leading", "trailing-", "none", "preview"} {
		if ValidModelSelection(ModelSelection{Provider: provider, Model: "model"}, true) {
			t.Fatalf("invalid provider entry %q accepted", provider)
		}
	}
}

func TestOperationRetriesValidationAndCopy(t *testing.T) {
	attempts, timeout := 2, 40
	roles, err := NormalizeModelRoles(map[AIRole]RoleModelSettings{
		RoleWriter:   {Retries: &RetryOverrides{MaxAttempts: &attempts, RequestTimeoutSeconds: &timeout}},
		RoleReviewer: {Retries: &RetryOverrides{}},
	})
	if err != nil || len(roles) != 1 || roles[RoleWriter].Retries == nil {
		t.Fatal("retry-only overrides must survive, empty overrides must disappear", roles, err)
	}
	attempts, timeout = 9, 600
	if *roles[RoleWriter].Retries.MaxAttempts != 2 || *roles[RoleWriter].Retries.RequestTimeoutSeconds != 40 {
		t.Fatal("caller can mutate normalized retries")
	}
	for _, value := range []int{0, -1, 11} {
		if _, err := NormalizeRetryOverrides(&RetryOverrides{MaxAttempts: &value}); !errors.Is(err, ErrInvalidModelRetries) {
			t.Fatal("invalid attempts accepted", value, err)
		}
	}
	for _, value := range []int{0, -1, 601} {
		if _, err := NormalizeModelRoles(map[AIRole]RoleModelSettings{RoleWriter: {Retries: &RetryOverrides{RequestTimeoutSeconds: &value}}}); !errors.Is(err, ErrInvalidModelRetries) {
			t.Fatal("invalid timeout accepted", value, err)
		}
	}
	legacy, _ := json.Marshal(ModelState{Text: ModelSelection{Provider: "preview"}, Speech: ModelSelection{Provider: "none"}})
	var decoded map[string]any
	if json.Unmarshal(legacy, &decoded) != nil || decoded["speech_retries"] != nil || decoded["roles"] != nil {
		t.Fatal("empty overrides change legacy JSON", string(legacy))
	}
}

func TestOperationEffortAdditiveNormalization(t *testing.T) {
	for _, effort := range []string{"none", "low", "medium", "high"} {
		roles, err := NormalizeModelRoles(map[AIRole]RoleModelSettings{RoleWriter: {Effort: effort}})
		if err != nil || roles[RoleWriter].Effort != effort {
			t.Fatalf("effort-only override lost: %s: %v %v", effort, roles, err)
		}
		encoded, _ := json.Marshal(roles)
		var restored map[AIRole]RoleModelSettings
		if json.Unmarshal(encoded, &restored) != nil || restored[RoleWriter].Effort != effort {
			t.Fatalf("effort did not round-trip: %s", encoded)
		}
	}
	for _, effort := range []string{"", "default"} {
		roles, err := NormalizeModelRoles(map[AIRole]RoleModelSettings{RoleWriter: {Effort: effort}})
		if err != nil || len(roles) != 0 {
			t.Fatal("default must preserve legacy no-op settings", roles, err)
		}
	}
	for _, effort := range []string{"max", "LOW", " low", "disabled"} {
		if _, err := NormalizeModelRoles(map[AIRole]RoleModelSettings{RoleWriter: {Effort: effort}}); !errors.Is(err, ErrInvalidModelEffort) {
			t.Fatalf("unknown effort accepted: %q: %v", effort, err)
		}
	}
}
