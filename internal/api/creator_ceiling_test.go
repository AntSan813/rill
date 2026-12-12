package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
)

func TestCreatorDraftServesComputedWordCeiling(t *testing.T) {
	saved := domain.CreatorDraft{ID: "draft", WordCeiling: 1}
	view := (&Server{}).draftView(saved, httptest.NewRequest("GET", "/", nil))
	if view.WordCeiling != limits.ScriptWordCeiling || saved.WordCeiling != 1 {
		t.Fatal("draft response did not compute its read-only ceiling", view.WordCeiling, saved.WordCeiling)
	}
}

func TestCreatorDraftServesComputedTurnCeiling(t *testing.T) {
	var saved domain.CreatorDraft
	if err := json.Unmarshal([]byte(`{"id":"draft","turn_ceiling":1}`), &saved); err != nil {
		t.Fatal(err)
	}
	view := (&Server{}).draftView(saved, httptest.NewRequest("GET", "/", nil))
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		TurnCeiling int `json:"turn_ceiling"`
	}
	if err = json.Unmarshal(raw, &response); err != nil {
		t.Fatal(err)
	}
	if response.TurnCeiling != limits.MaxGeneratedScriptTurns {
		t.Fatalf("draft response has turn ceiling %d; want computed %d", response.TurnCeiling, limits.MaxGeneratedScriptTurns)
	}
	if saved.TurnCeiling != 1 {
		t.Fatal("read-only projection mutated the saved draft ceiling")
	}
}
