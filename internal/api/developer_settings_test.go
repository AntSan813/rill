package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
)

const developerSettingsPath = "/v1/admin/settings/developer"

func decodeDeveloper(t *testing.T, response *httptest.ResponseRecorder) domain.DeveloperSettings {
	t.Helper()
	var value domain.DeveloperSettings
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestDeveloperSettingsAPIRequiresAdministratorOriginAndCurrentRevision(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	admin, err := f.server.Auth.CreateAccount(ctx, "developer-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	for _, path := range []string{developerSettingsPath, developerSettingsPath + "/revisions"} {
		secureRequest(t, f.handler, nil, "GET", path, nil, 401, nil)
		secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 403, map[string]string{"X-FinalFM-Admin": "true"})
	}
	initial := secureRequest(t, f.handler, cookie, "GET", developerSettingsPath, nil, 200, nil)
	if decodeDeveloper(t, initial) != domain.DefaultDeveloperSettings() || initial.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("defaults or privacy changed", initial.Body.String())
	}
	patch := map[string]any{"revision": 1, "prepare_stories": "ahead_of_time", "preparation_depth": 0, "story_length": "short", "show_story_details": false}
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", developerSettingsPath, patch, 403, nil)
	for _, origin := range []string{"", "https://foreign.example"} {
		secureRequest(t, f.handler, cookie, "PATCH", developerSettingsPath, patch, 403, map[string]string{"Origin": origin})
	}
	for _, invalid := range []map[string]any{
		{"revision": 1, "preparation_depth": 3}, {"revision": 1, "preparation_depth": -1}, {"revision": 1, "preparation_depth": 1.5},
		{"revision": 1, "prepare_stories": "always"}, {"revision": 1, "story_length": "infinite"}, {"revision": 1, "unexpected": true},
	} {
		secureRequest(t, f.handler, cookie, "PATCH", developerSettingsPath, invalid, 400, nil)
	}
	saved := decodeDeveloper(t, secureRequest(t, f.handler, cookie, "PATCH", developerSettingsPath, patch, 200, nil))
	if saved.Revision != 2 || saved.PrepareStories != "ahead_of_time" || saved.PreparationDepth != 0 || saved.StoryLength != "short" || saved.ShowStoryDetails {
		t.Fatal("lost settings", saved)
	}
	conflict := secureRequest(t, f.handler, cookie, "PATCH", developerSettingsPath, patch, 409, nil)
	if !strings.Contains(conflict.Body.String(), "settings_changed") {
		t.Fatal(conflict.Body.String())
	}
	value := decodeDeveloper(t, secureRequest(t, f.handler, cookie, "PATCH", developerSettingsPath, map[string]any{"revision": 2, "preparation_depth": 1}, 200, nil))
	if value.PreparationDepth != 1 || value.PrepareStories != saved.PrepareStories || value.ShowStoryDetails {
		t.Fatal("PATCH replaced omitted fields", value)
	}
	history, err := f.server.Store.DeveloperSettingsRevisions(ctx)
	if err != nil || len(history) != 2 || history[0].ActorID != admin.AccountID || history[0].PreparationDepth != 1 {
		t.Fatal("lost admin audit", history, err)
	}
}

func TestDeveloperSettingsLocalAndOperatorSocketShareRevisionedPolicy(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	request(t, h, "GET", developerSettingsPath, nil, 403)
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	value := decodeDeveloper(t, secureRequest(t, h, nil, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "show_story_details": false}, 200, articleAdminHeaders))
	if value.ShowStoryDetails || value.Revision != 2 {
		t.Fatal(value)
	}
	operator, client, _ := operatorFixture(t)
	initial := decodeDeveloper(t, operatorRequest(t, client, "GET", developerSettingsPath, nil, 200))
	if initial != domain.DefaultDeveloperSettings() {
		t.Fatal(initial)
	}
	saved := decodeDeveloper(t, operatorRequest(t, client, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "preparation_depth": 1}, 200))
	if saved.Revision != 2 || saved.PreparationDepth != 1 {
		t.Fatal(saved)
	}
	operatorRequest(t, client, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "preparation_depth": 0}, 409)
	operatorRequest(t, client, "GET", developerSettingsPath+"/revisions", nil, 200)
	history, err := operator.Store.DeveloperSettingsRevisions(context.Background())
	if err != nil || len(history) != 1 || history[0].ActorID != auth.OperatorID {
		t.Fatal("socket lost operator audit", history, err)
	}
}

func TestDeveloperPreparationDepthControlsSelectionAndExactAheadAdmission(t *testing.T) {
	for depth := 0; depth <= 2; depth++ {
		t.Run(fmt.Sprint(depth), func(t *testing.T) {
			s, h := setup(t, &stationSpeech{})
			writer := &countingWriter{}
			s.Producer.Text = writer
			articles := []domain.Article{}
			for _, title := range []string{"Atlas model weights", "Robot navigation research", "Chip factory expansion", "Compiler energy measurements"} {
				articles = append(articles, domain.Article{URL: "https://example.com/" + domain.Hash(title), Title: title, Publisher: "Example", Labels: []string{"AI"}, PublishedAt: now})
			}
			request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": articles}, 200)
			if _, err := s.Store.SaveDeveloperSettings(context.Background(), domain.DeveloperSettingsPatch{Revision: 1, PreparationDepth: &depth}, "", true, now); err != nil {
				t.Fatal(err)
			}
			path := "/v1/listeners/alice/stations/ai-tech/"
			initial := readSelection(t, request(t, h, "GET", path+"selection", nil, 200).Body.Bytes())
			if initial.PreparationDepth != depth {
				t.Fatal("selection ignored setting", initial.PreparationDepth, depth)
			}
			var active editorial.ListeningPrepared
			if err := json.Unmarshal(request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": initial.Selected.CoverageID}, 200).Body.Bytes(), &active); err != nil {
				t.Fatal(err)
			}
			options := editorial.ListeningOptions{ActivePublicationID: active.Candidate.PublicationID}
			selection := readSelection(t, request(t, h, "POST", path+"selection", options, 200).Body.Bytes())
			candidates := append([]editorial.ListeningCandidate{*selection.Selected}, selection.Upcoming...)
			// Check the rejected window before requests change readiness and
			// expose another ranked production target in the current projection.
			for _, candidate := range candidates[depth:] {
				request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": candidate.CoverageID, "selection": options, "ahead": true}, 409)
			}
			for _, candidate := range candidates[:depth] {
				request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": candidate.CoverageID, "selection": options, "ahead": true}, 200)
			}
			if writer.calls.Load() != int32(1+depth) {
				t.Fatal("ahead window ignored depth", writer.calls.Load(), depth)
			}
			// The boundary remains an explicit selected intent even at depth zero.
			request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID, "selection": options}, 200)
			request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID, "ahead": true}, 409)
		})
	}
}
