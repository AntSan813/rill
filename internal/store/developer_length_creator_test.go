package store

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

func TestDeveloperLengthCreatorGenerationPublishesRecordAndEditClearsIt(t *testing.T) {
	db, station, account, document, at, ctx := generationStoreInput(t)
	request := domain.CreatorGenerationRequest{RequestID: "length-generation", DocumentID: document.ID, DocumentRevision: 1, SettingsVersion: station.SettingsVersion}
	input, started, err := db.StartCreatorGeneration(ctx, station.ID, account.ListenerID, request, at)
	if err != nil || !started {
		t.Fatal("generation fixture did not start", err)
	}
	length := &domain.SegmentLength{Depth: "brief", EvidenceChars: len(document.Content.Markdown), WordCeiling: 180, Words: 10, Cap: "developer", Reason: fmt.Sprintf("Brief depth: 1 source, %d characters of evidence; capped at 180 words by the developer's Short only setting.", len(document.Content.Markdown))}
	content := domain.CreatorContent{GeneratedLength: length, Title: document.Content.Title, Turns: []domain.Turn{
		{HostID: station.Hosts[0].ID, Text: "The document describes a limited experiment.", Kind: "fact", SourceIDs: []string{document.ID}},
		{HostID: station.Hosts[1].ID, Text: "Its limitations remain important.", Kind: "commentary", SourceIDs: []string{document.ID}},
	}}
	completed, err := db.CompleteCreatorGeneration(auth.WithCreatorGeneration(ctx, input.Scope), station.ID, input.Generation.ID, content, domain.ProviderInfo{Name: "fixture", Mode: "generated"}, at.Add(time.Minute))
	if err != nil || completed.Draft == nil || completed.Draft.Generation == nil || !reflect.DeepEqual(completed.Draft.Generation.Length, length) {
		t.Fatal("generated draft did not freeze its length decision", completed, err)
	}
	draft := *completed.Draft
	publication, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, account.ListenerID, account.Handle, false, CreatorPublishRequest{Revision: 1, SettingsVersion: station.SettingsVersion, RequestID: "publish-length", ChangeKind: "style", Audience: "community"}, at.Add(2*time.Minute))
	if err != nil || !reflect.DeepEqual(publication.Segment.Length, length) {
		t.Fatal("generated publication lost the writer's frozen decision", publication.Segment.Length, err)
	}
	content.StoryReferences = draft.Content.StoryReferences
	content.Turns[0].Text = "The owner revised the explanation."
	saved, err := db.SaveCreatorDraft(ctx, station.ID, draft.ID, account.ListenerID, false, 1, content, at.Add(3*time.Minute))
	if err != nil || saved.Generation == nil || saved.Generation.Length != nil || saved.Review == "model-reviewed" {
		t.Fatal("human edits retained a stale generated length decision", saved.Generation, err)
	}
	edited, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, account.ListenerID, account.Handle, false, CreatorPublishRequest{Revision: 2, SettingsVersion: station.SettingsVersion, RequestID: "publish-edited-length", ChangeKind: "style", Audience: "community"}, at.Add(4*time.Minute))
	if err != nil || edited.Segment.Length != nil {
		t.Fatal("edited publication claims a generated length decision", edited.Segment.Length, err)
	}
	retry, fresh, err := db.StartCreatorGeneration(ctx, station.ID, account.ListenerID, request, at.Add(5*time.Minute))
	if err != nil || fresh || retry.Generation.Draft == nil || !reflect.DeepEqual(retry.Generation.Draft.Generation.Length, length) {
		t.Fatal("human edit rewrote the exact generation receipt", retry.Generation, err)
	}
	old, err := db.Segment(ctx, publication.Segment.ID)
	if err != nil || !reflect.DeepEqual(old.Length, length) {
		t.Fatal("human edit changed already published length evidence", old.Length, err)
	}
}

func TestDeveloperLengthCreatorContentCannotSubmitWritingDecision(t *testing.T) {
	content := domain.CreatorContent{Title: "Authored text", GeneratedLength: &domain.SegmentLength{Depth: "brief", WordCeiling: 180}}
	raw, err := json.Marshal(content)
	if err != nil || strings.Contains(string(raw), `"length"`) || strings.Contains(string(raw), `"generated_length"`) {
		t.Fatal("server-only length escaped into editable content", string(raw), err)
	}
	for _, field := range []string{"length", "generated_length", "GeneratedLength"} {
		var supplied domain.CreatorContent
		if err = json.Unmarshal([]byte(`{"title":"Authored text","`+field+`":{"depth":"deep","word_ceiling":1500}}`), &supplied); err != nil || supplied.GeneratedLength != nil {
			t.Fatal("client supplied its own generation decision", field, supplied.GeneratedLength, err)
		}
	}
}
