package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
)

func TestCreatorHTTPReadsSavesPublishesAndCopiesRollbackCompatibleTurns(t *testing.T) {
	for _, count := range []int{limits.MaxGeneratedScriptTurns} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			f := invitedFixture(t)
			f.server.Producer.Text = unusedMeteredText{}
			speech := &segueSpeech{}
			f.server.Audio.Speech = speech
			station := originalStation(t, f, "community")
			content := originalScript("A longer authored explanation")
			content.Turns = make([]domain.Turn, count)
			for i := range content.Turns {
				content.Turns[i] = domain.Turn{HostID: station.Hosts[i%len(station.Hosts)].ID, Kind: "commentary", Text: fmt.Sprintf("Turn %d preserves the creator's supported explanation.", i+1), SourceIDs: []string{}}
			}
			draft := creatorDraftRequest(t, f, station, content)
			path := "/v1/channels/" + station.ID + "/drafts/" + draft.ID
			response := secureRequest(t, f.handler, f.aliceCookie, http.MethodGet, path, nil, http.StatusOK, nil)
			var wire struct {
				domain.CreatorDraft
				TurnCeiling int `json:"turn_ceiling"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
				t.Fatal(err)
			}
			if len(wire.Content.Turns) != count || wire.TurnCeiling != limits.MaxGeneratedScriptTurns {
				t.Fatalf("draft reader lost turns or served ceiling: %s", response.Body.String())
			}
			content.Turns[count-1].Text = "The saved final turn retains the complete authored conversation."
			response = secureRequest(t, f.handler, f.aliceCookie, http.MethodPatch, path, map[string]any{"revision": draft.Revision, "content": content}, http.StatusOK, nil)
			if err := json.Unmarshal(response.Body.Bytes(), &draft); err != nil {
				t.Fatal(err)
			}
			publication := creatorPublishRequest(t, f, station, draft, "long-authored-publication", "style", "community")
			if len(publication.Segment.Turns) != count || publication.Segment.Turns[count-1].Text != content.Turns[count-1].Text {
				t.Fatalf("publication lost the saved conversation: %+v", publication.Segment.Turns)
			}
			response = secureRequest(t, f.handler, f.aliceCookie, http.MethodPost, "/v1/channels/"+station.ID+"/drafts", map[string]any{"from_segment_id": publication.Segment.ID}, http.StatusCreated, nil)
			var copied domain.CreatorDraft
			if err := json.Unmarshal(response.Body.Bytes(), &copied); err != nil {
				t.Fatal(err)
			}
			if len(copied.Content.Turns) != count || copied.FromSegmentID != publication.Segment.ID || copied.Content.Turns[count-1].Text != content.Turns[count-1].Text {
				t.Fatalf("copy lost the immutable transcript: %+v", copied)
			}
			secureRequest(t, f.handler, f.bobCookie, http.MethodGet, "/v1/channels/"+station.ID+"/publications/"+publication.Publication.ID, nil, http.StatusOK, nil)
			if speech.calls.Load() != 0 {
				t.Fatal("creator reads and mutations dispatched speech")
			}
		})
	}
}

func TestCreatorHTTPRejectsWritesAboveRollbackTurnLimit(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	station := originalStation(t, f, "community")
	draft := creatorDraftRequest(t, f, station, originalScript("Rollback-compatible draft"))
	path := "/v1/channels/" + station.ID + "/drafts"
	for _, count := range []int{limits.MaxGeneratedScriptTurns + 1, limits.MaxScriptTurns} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			content := originalScript("An oversized authoring request")
			content.Turns = make([]domain.Turn, count)
			for i := range content.Turns {
				content.Turns[i] = domain.Turn{HostID: station.Hosts[i%len(station.Hosts)].ID, Kind: "commentary", Text: "A supported explanation."}
			}
			secureRequest(t, f.handler, f.aliceCookie, http.MethodPost, path, map[string]any{"content": content}, http.StatusUnprocessableEntity, nil)
			secureRequest(t, f.handler, f.aliceCookie, http.MethodPatch, path+"/"+draft.ID, map[string]any{"revision": draft.Revision, "content": content}, http.StatusUnprocessableEntity, nil)
			var after domain.CreatorDraft
			secureResponse := secureRequest(t, f.handler, f.aliceCookie, http.MethodGet, path+"/"+draft.ID, nil, http.StatusOK, nil)
			if err := json.Unmarshal(secureResponse.Body.Bytes(), &after); err != nil {
				t.Fatal(err)
			}
			if after.Revision != draft.Revision || domain.JSONHash(after.Content) != domain.JSONHash(draft.Content) {
				t.Fatal("rejected write changed the saved draft")
			}
		})
	}
}
