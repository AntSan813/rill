package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestModelRolesValidationAndCanonicalEmpty(t *testing.T) {
	empty := map[AIRole]RoleModelSettings{}
	for _, role := range TextRoles() {
		empty[role] = RoleModelSettings{}
	}
	roles, err := NormalizeModelRoles(empty)
	if err != nil || roles != nil {
		t.Fatal("empty roles must preserve legacy no-op JSON", roles, err)
	}
	custom := ModelSelection{Provider: "openai", Model: "gpt-5.6-luna"}
	roles, err = NormalizeModelRoles(map[AIRole]RoleModelSettings{RoleWriter: {Model: &custom, AdditionalInstructions: strings.Repeat("音", 2000)}})
	if err != nil || roles[RoleWriter].Model == &custom {
		t.Fatal("valid settings must copy model pointers", err)
	}
	custom.Model = "mutated"
	if roles[RoleWriter].Model.Model != "gpt-5.6-luna" {
		t.Fatal("caller can mutate saved selection")
	}
	for _, input := range []map[AIRole]RoleModelSettings{
		{"unknown": {}}, {"speech": {}}, {RoleJudge: {AdditionalInstructions: strings.Repeat("音", 2001)}},
	} {
		if _, err := NormalizeModelRoles(input); !errors.Is(err, ErrInvalidModelInstructions) {
			t.Fatal("invalid instructions/role accepted", err)
		}
	}
	if !ValidModelSelection(ModelSelection{"anthropic", "claude-sonnet-4-5"}, true) || !ValidModelSelection(ModelSelection{"openai-compatible", "openai/gpt-5.6-luna"}, true) {
		t.Fatal("custom model IDs rejected")
	}
	for _, selection := range []ModelSelection{{"openai", "bad model"}, {"bad provider", "valid-id"}, {"anthropic", ""}} {
		if ValidModelSelection(selection, true) {
			t.Fatal("invalid selection accepted", selection)
		}
	}
	if !ValidModelSelection(ModelSelection{"gemini", "claude-haiku-4-5"}, true) {
		t.Fatal("provider ID was mistaken for its current API format")
	}
}
