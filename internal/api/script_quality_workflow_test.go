package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

type scriptQualityWorkflowTransport struct {
	t    *testing.T
	base *finitePreparationTransport
	mu   sync.Mutex

	rejectFirstReview bool
	draftAtCeiling    bool
	draftOverrun      bool
	revisionOverrun   bool
	cutOverrun        bool
	narrateDraft      bool
	narrateRevision   bool

	writes, corrections, cuts, reviews int
	maxWords                           int
	cutInstructions                    string
	reviewedWords                      []int
}

func scriptQualityWorkflowWords(dialogue providers.Dialogue) int {
	count := 0
	for _, turn := range dialogue.Turns {
		count += len(strings.Fields(turn.Text))
	}
	return count
}

func scriptQualityWorkflowDialogue(draft providers.Dialogue, words int, narrate bool) providers.Dialogue {
	text := ""
	if narrate {
		text = "The full article was not available to us. "
	}
	// The per-turn text cap must not obscure the total word-budget boundary.
	draft.Turns[0].Text = text + strings.TrimSpace(strings.Repeat("news ", words/2-len(strings.Fields(text))))
	draft.Turns[1].Text = strings.TrimSpace(strings.Repeat("news ", words-words/2))
	return draft
}

func (f *scriptQualityWorkflowTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	stage := usage.Scope(request.Context()).Stage
	if stage != "dialogue" && stage != "editorial_review" {
		return f.base.RoundTrip(request)
	}
	var payload struct {
		Contents          []struct{ Parts []struct{ Text string } }
		SystemInstruction struct{ Parts []struct{ Text string } }
	}
	if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || len(payload.Contents) != 1 || len(payload.Contents[0].Parts) != 1 || len(payload.SystemInstruction.Parts) != 1 {
		return nil, fmt.Errorf("invalid local script-quality fixture input")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	input := json.RawMessage(payload.Contents[0].Parts[0].Text)
	var raw json.RawMessage
	if stage == "editorial_review" {
		instructions := payload.SystemInstruction.Parts[0].Text
		if !strings.Contains(instructions, "Length is enforced separately; never reject or comment on length or word count.") {
			f.t.Error("Temporal reviewer request omitted the length-exclusion rule")
		}
		for _, forbidden := range []string{"max_words", "Advisory writing target", "hard ceiling"} {
			if strings.Contains(instructions, forbidden) || strings.Contains(string(input), forbidden) {
				f.t.Errorf("Temporal reviewer request contains writer length guidance %q", forbidden)
			}
		}
		var review struct {
			Dialogue providers.Dialogue `json:"dialogue"`
		}
		if err := json.Unmarshal(input, &review); err != nil {
			return nil, err
		}
		f.reviews++
		f.reviewedWords = append(f.reviewedWords, scriptQualityWorkflowWords(review.Dialogue))
		raw = json.RawMessage(`{"approved":true,"issues":[]}`)
		if f.rejectFirstReview && f.reviews == 1 {
			raw = json.RawMessage(`{"approved":false,"issues":["Fixture objection: remove an unsupported measurement."]}`)
		}
	} else {
		f.writes++
		var correction struct {
			Brief      json.RawMessage    `json:"brief"`
			Draft      providers.Dialogue `json:"draft"`
			DraftWords int                `json:"draft_words"`
			MaxWords   int                `json:"max_words"`
		}
		if err := json.Unmarshal(input, &correction); err != nil {
			return nil, err
		}
		var dialogue providers.Dialogue
		switch {
		case correction.DraftWords > 0:
			f.cuts++
			f.cutInstructions = payload.SystemInstruction.Parts[0].Text
			words := correction.MaxWords * 92 / 100
			if f.cutOverrun {
				words = correction.MaxWords + 1
			}
			dialogue = scriptQualityWorkflowDialogue(correction.Draft, words, false)
		case len(correction.Brief) > 0:
			f.corrections++
			words := correction.MaxWords - 1
			if f.revisionOverrun {
				words = correction.MaxWords + 30
			}
			dialogue = scriptQualityWorkflowDialogue(correction.Draft, words, f.narrateRevision)
		default:
			var brief providers.Brief
			if err := json.Unmarshal(input, &brief); err != nil || len(brief.Channel.Hosts) < 2 || len(brief.Story.Sources) == 0 || brief.MaxWords < 80 {
				return nil, fmt.Errorf("missing local script-quality writing brief")
			}
			f.maxWords = brief.MaxWords
			words := 80
			if f.draftAtCeiling {
				words = brief.MaxWords
			}
			if f.draftOverrun {
				words = brief.MaxWords + 1
			}
			dialogue = scriptQualityWorkflowDialogue(providers.Dialogue{Format: domain.FormatDiscussion, Turns: []domain.Turn{
				{HostID: brief.Channel.Hosts[0].ID, Kind: "fact", SourceIDs: []string{brief.Story.Sources[0].ID}},
				{HostID: brief.Channel.Hosts[1].ID, Kind: "commentary", SourceIDs: []string{}},
			}}, words, f.narrateDraft)
		}
		var err error
		raw, err = json.Marshal(dialogue)
		if err != nil {
			return nil, err
		}
	}
	data, err := json.Marshal(map[string]any{
		"candidates":    []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]string{"text": string(raw)}}}}},
		"usageMetadata": map[string]int{"promptTokenCount": 5, "candidatesTokenCount": 4},
	})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data)), Request: request}, nil
}

func scriptQualityWorkflowFixture(t *testing.T, fixture *scriptQualityWorkflowTransport) (*api.Server, http.Handler, domain.WorkflowOperation, string) {
	t.Helper()
	fixture.t = t
	s, handler := setup(t, testSpeech{})
	base, gate, _ := finitePreparationFixture(t, s, 20)
	base.finishReview()
	base.finishSpeech()
	fixture.base = base
	text, _, err := providers.NewRegistry().Build(providers.Config{TextProvider: "gemini", SpeechProvider: "gemini", TextModel: "gemini-local-fixture", SpeechModel: "gemini-local-fixture-tts", GeminiKey: "local-fixture-only", GeminiBaseURL: "https://local-fixture.example"}, &http.Client{Transport: fixture})
	if err != nil {
		t.Fatal(err)
	}
	providers.RecordUsage(text, s.Store)
	if err := providers.ConfigureAdmission(text, gate); err != nil {
		t.Fatal(err)
	}
	s.Producer.Text = text
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{connected: true}
	path := "/v1/listeners/alice/stations/ai-tech"
	selection := readSelection(t, request(t, handler, "POST", path+"/selection", editorial.ListeningOptions{}, http.StatusOK).Body.Bytes())
	if selection.Selected == nil {
		t.Fatal("local script-quality fixture has no selected story")
	}
	var pending preparationEnvelope
	response := request(t, handler, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID}, http.StatusAccepted)
	if err := json.Unmarshal(response.Body.Bytes(), &pending); err != nil {
		t.Fatal(err)
	}
	operation, err := s.Store.Workflow(context.Background(), pending.Preparation.ID)
	if err != nil {
		t.Fatal(err)
	}
	return s, handler, operation, pending.Preparation.StatusURL
}

func scriptQualityWorkflowComposition(t *testing.T, server *api.Server, operation domain.WorkflowOperation) string {
	t.Helper()
	parent, err := server.Store.Workflow(context.Background(), operation.ID)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		CompositionID string `json:"composition_id"`
	}
	if json.Unmarshal(parent.Result, &result) != nil || result.CompositionID == "" {
		t.Fatal("missing saved script-quality composition")
	}
	return result.CompositionID
}

func TestScriptQualityWorkflowCutsOnlyOverlongDraft(t *testing.T) {
	for _, overrun := range []bool{false, true} {
		name := "exact ceiling needs no cut"
		if overrun {
			name = "one word over ceiling is cut"
		}
		t.Run(name, func(t *testing.T) {
			fixture := &scriptQualityWorkflowTransport{draftAtCeiling: true, draftOverrun: overrun}
			server, handler, operation, statusURL := scriptQualityWorkflowFixture(t, fixture)
			if result := runStationWorkflow(t, server, operation); result.Code != "" || result.State != "ready" {
				t.Fatalf("bounded first draft did not finish: %+v", result)
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			wantCuts, wantWords := 0, fixture.maxWords
			if overrun {
				wantCuts, wantWords = 1, fixture.maxWords*92/100
			}
			if fixture.cuts != wantCuts || fixture.corrections != 0 || fixture.writes != 1+wantCuts || fixture.reviews != 1 || fixture.reviewedWords[0] != wantWords {
				t.Fatalf("initial-draft cut boundary was wrong: writes=%d corrections=%d cuts=%d reviewed=%v", fixture.writes, fixture.corrections, fixture.cuts, fixture.reviewedWords)
			}
			if overrun && !strings.Contains(fixture.cutInstructions, fmt.Sprintf("aim for about %d", wantWords)) {
				t.Fatalf("initial cut did not aim for 92%%: %s", fixture.cutInstructions)
			}
			prepared := finitePreparedResult(t, request(t, handler, "GET", statusURL, nil, http.StatusOK))
			if scriptQualityWorkflowWords(providers.Dialogue{Turns: prepared.Segment.Turns}) != wantWords {
				t.Fatal("initial cut was not used in the publication")
			}
		})
	}
}

func TestScriptQualityWorkflowCutsCorrectiveRevisionBeforeReReview(t *testing.T) {
	for _, test := range []struct {
		name                        string
		revisionOverrun, cutOverrun bool
		wantCuts, wantReviews       int
		wantCode                    string
	}{
		{name: "overrun cut once", revisionOverrun: true, wantCuts: 1, wantReviews: 2},
		{name: "under ceiling needs no cut", wantReviews: 2},
		{name: "still over after one cut fails", revisionOverrun: true, cutOverrun: true, wantCuts: 1, wantReviews: 1, wantCode: "dialogue_invalid"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := &scriptQualityWorkflowTransport{rejectFirstReview: true, revisionOverrun: test.revisionOverrun, cutOverrun: test.cutOverrun}
			server, handler, operation, statusURL := scriptQualityWorkflowFixture(t, fixture)
			result := runStationWorkflow(t, server, operation)
			if result.Code != test.wantCode || test.wantCode == "" && result.State != "ready" {
				t.Fatalf("wrong workflow outcome: %+v", result)
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if fixture.corrections != 1 || fixture.cuts != test.wantCuts || fixture.writes != 2+test.wantCuts || fixture.reviews != test.wantReviews {
				t.Fatalf("correction was missing, uncut or repeated: writes=%d corrections=%d cuts=%d reviews=%d", fixture.writes, fixture.corrections, fixture.cuts, fixture.reviews)
			}
			if test.wantCuts > 0 && !strings.Contains(fixture.cutInstructions, fmt.Sprintf("aim for about %d", fixture.maxWords*92/100)) {
				t.Fatalf("cut did not target 92%% of %d: %s", fixture.maxWords, fixture.cutInstructions)
			}
			if test.wantCode != "" {
				if fixture.base.speech.Load() != 0 {
					t.Fatal("invalid overrun was recorded")
				}
				return
			}
			prepared := finitePreparedResult(t, request(t, handler, "GET", statusURL, nil, http.StatusOK))
			wantWords := fixture.maxWords - 1
			if test.wantCuts > 0 {
				wantWords = fixture.maxWords * 92 / 100
			}
			if fixture.reviewedWords[1] != wantWords || scriptQualityWorkflowWords(providers.Dialogue{Turns: prepared.Segment.Turns}) != wantWords || fixture.base.speech.Load() != 1 {
				t.Fatalf("re-review/publication did not use the bounded correction: reviewed=%v segment=%d speech=%d", fixture.reviewedWords, scriptQualityWorkflowWords(providers.Dialogue{Turns: prepared.Segment.Turns}), fixture.base.speech.Load())
			}
			composition := scriptQualityWorkflowComposition(t, server, operation)
			revision, err := server.Store.WorkflowStage(context.Background(), composition, "revision")
			if err != nil || revision.Status != "done" {
				t.Fatalf("corrected script was not retained in the existing revision stage: %+v %v", revision, err)
			}
			if revision.Attempts != 1+test.wantCuts {
				t.Fatalf("revision and cut did not retain their separate admitted attempts: %+v", revision)
			}
			var saved providers.Dialogue
			if json.Unmarshal(revision.Output, &saved) != nil || scriptQualityWorkflowWords(saved) != wantWords {
				t.Fatal("revision receipt retained the uncut script")
			}
		})
	}
}

func TestScriptQualityWorkflowSourceNarrationGetsOneCorrection(t *testing.T) {
	for _, test := range []struct {
		name                          string
		narrateDraft, narrateRevision bool
		wantCorrections, wantReviews  int
		wantCode                      string
	}{
		{name: "approved narration is corrected", narrateDraft: true, wantCorrections: 1, wantReviews: 2},
		{name: "clean approved script is not revised", wantReviews: 1},
		{name: "persistent narration is rejected after one correction", narrateDraft: true, narrateRevision: true, wantCorrections: 1, wantReviews: 2, wantCode: "editorial_review_rejected"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := &scriptQualityWorkflowTransport{narrateDraft: test.narrateDraft, narrateRevision: test.narrateRevision}
			server, handler, operation, statusURL := scriptQualityWorkflowFixture(t, fixture)
			result := runStationWorkflow(t, server, operation)
			if result.Code != test.wantCode || test.wantCode == "" && result.State != "ready" {
				t.Fatalf("wrong workflow outcome: %+v", result)
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if fixture.corrections != test.wantCorrections || fixture.cuts != 0 || fixture.writes != 1+test.wantCorrections || fixture.reviews != test.wantReviews {
				t.Fatalf("sourcing check did not use exactly one corrective branch: writes=%d corrections=%d cuts=%d reviews=%d", fixture.writes, fixture.corrections, fixture.cuts, fixture.reviews)
			}
			composition := scriptQualityWorkflowComposition(t, server, operation)
			record, err := server.Store.WorkflowStage(context.Background(), composition, "review")
			if err != nil {
				t.Fatal(err)
			}
			review, err := editorial.DecodeDialogueReview(record.Output)
			if err != nil || review.Passed() == test.narrateDraft {
				t.Fatalf("deterministic sourcing finding did not survive in the private review receipt: %s %v", record.Output, err)
			}
			if test.wantCode != "" {
				if fixture.base.speech.Load() != 0 {
					t.Fatal("uncorrected sourcing narration was recorded")
				}
				return
			}
			prepared := finitePreparedResult(t, request(t, handler, "GET", statusURL, nil, http.StatusOK))
			for _, turn := range prepared.Segment.Turns {
				if strings.Contains(strings.ToLower(turn.Text), "full article") {
					t.Fatal("sourcing narration was published")
				}
			}
		})
	}
}
