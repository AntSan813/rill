package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
)

type onboardingView struct {
	domain.Onboarding
	Topics    []domain.Topic             `json:"topics"`
	Stations  []domain.OnboardingStation `json:"stations"`
	CanCreate bool                       `json:"can_create"`
}

func readOnboarding(t *testing.T, w *httptest.ResponseRecorder) onboardingView {
	t.Helper()
	var value onboardingView
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestOnboardingLocalReadsAndActionsNeverProduceOrChangePlaybackPreferences(t *testing.T) {
	speech := &catalogSpeech{}
	s, h := setup(t, speech)
	_, topics := stationCatalog(t, s)
	show := importedShow(t, s, h)
	s.Producer.Text = unusedMeteredText{}
	path := "/v1/listeners/local-onboarding/onboarding"
	preferences := actorRequest(t, h, "local-onboarding", "GET", "/v1/listeners/local-onboarding/preferences", nil, 200).Body.String()
	initial := readOnboarding(t, actorRequest(t, h, "local-onboarding", "GET", path, nil, 200))
	if initial.Listening.Revision != 0 || initial.Creation.Revision != 0 || initial.Listening.Status != domain.OnboardingNotStarted || !initial.CanCreate || len(initial.Topics) == 0 || len(initial.Stations) == 0 {
		t.Fatal("read did not return independent untouched guidance and real catalog", initial)
	}
	actorRequest(t, h, "other-listener", "GET", path, nil, 403)
	started := readOnboarding(t, actorRequest(t, h, "local-onboarding", "POST", path+"/listening", domain.OnboardingUpdate{Action: "start"}, 200))
	choices := domain.ListeningOnboardingChoices{TopicIDs: []string{topics["Research"].ID}, StationID: "ai-tech"}
	saved := readOnboarding(t, actorRequest(t, h, "local-onboarding", "POST", path+"/listening", domain.OnboardingUpdate{Revision: started.Listening.Revision, Action: "save", Listening: &choices}, 200))
	if len(saved.Stations[0].MatchedTopicIDs) == 0 || saved.Stations[0].MatchedTopicIDs[0] != topics["Research"].ID || saved.Creation.Revision != 0 {
		t.Fatal("interests did not map to the real station or started creation", saved)
	}
	actorRequest(t, h, "local-onboarding", "POST", path+"/listening", domain.OnboardingUpdate{Revision: 1, Action: "dismiss"}, 409)
	dismissed := readOnboarding(t, actorRequest(t, h, "local-onboarding", "POST", path+"/listening", domain.OnboardingUpdate{Revision: 2, Action: "dismiss"}, 200))
	revisited := readOnboarding(t, actorRequest(t, h, "local-onboarding", "POST", path+"/listening", domain.OnboardingUpdate{Revision: 3, Action: "start"}, 200))
	if domain.JSONHash(dismissed.Onboarding) != domain.JSONHash(revisited.Onboarding) {
		t.Fatal("revisiting the page restarted dismissed guidance")
	}
	resumed := readOnboarding(t, actorRequest(t, h, "local-onboarding", "POST", path+"/listening", domain.OnboardingUpdate{Revision: 3, Action: "resume"}, 200))
	complete := domain.OnboardingUpdate{Revision: resumed.Listening.Revision, Action: "complete"}
	completed := readOnboarding(t, actorRequest(t, h, "local-onboarding", "POST", path+"/listening", complete, 200))
	retried := readOnboarding(t, actorRequest(t, h, "local-onboarding", "POST", path+"/listening", complete, 200))
	if completed.Listening.Status != domain.OnboardingCompleted || domain.JSONHash(completed.Onboarding) != domain.JSONHash(retried.Onboarding) {
		t.Fatal("repeated completion changed setup", completed, retried)
	}
	if speech.calls.Load() != 0 {
		t.Fatal("setup synthesized speech")
	}
	current, err := s.Store.LatestShow(context.Background(), "ai-tech")
	if err != nil || current.ID != show.ID {
		t.Fatal("onboarding changed active immutable playout", err)
	}
	if after := actorRequest(t, h, "local-onboarding", "GET", "/v1/listeners/local-onboarding/preferences", nil, 200).Body.String(); after != preferences {
		t.Fatal("saving interests changed favorites or playback preferences")
	}
	actorRequest(t, h, "local-onboarding", "POST", path+"/invented", domain.OnboardingUpdate{Action: "start"}, 404)
}

func TestOnboardingInvitedIdentityOriginPlanExpiryAndAccountSwitch(t *testing.T) {
	f := invitedFixture(t)
	free, cookie := planAccount(t, f, "onboarding-free", plans.Free)
	f.server.Producer.Text = unusedMeteredText{}
	speech := &catalogSpeech{}
	f.server.Audio.Speech = speech
	path := "/v1/listeners/" + free.ListenerID + "/onboarding"
	spoof := map[string]string{"X-FinalFM-Listener": free.ListenerID, "X-FinalFM-Admin": "true"}
	secureRequest(t, f.handler, nil, "GET", path+"?listener="+free.ListenerID, nil, 401, spoof)
	secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 403, spoof)
	secureRequest(t, f.handler, f.bobCookie, "POST", path+"/listening", domain.OnboardingUpdate{Action: "start"}, 403, spoof)
	initial := readOnboarding(t, secureRequest(t, f.handler, cookie, "GET", path, nil, 200, spoof))
	if initial.CanCreate || initial.Creation.Revision != 0 || strings.Contains(secureRequest(t, f.handler, cookie, "GET", path, nil, 200, nil).Body.String(), f.station.Name) {
		t.Fatal("Free setup had creation access or leaked a private starter station")
	}
	for _, origin := range []string{"", "https://attacker.example", "null"} {
		secureRequest(t, f.handler, cookie, "POST", path+"/listening", domain.OnboardingUpdate{Action: "start"}, 403, map[string]string{"Origin": origin})
	}
	duplicate := httptest.NewRequest("POST", secureOrigin+path+"/listening", strings.NewReader(`{"revision":0,"action":"start"}`))
	duplicate.AddCookie(cookie)
	duplicate.Header.Set("Content-Type", "application/json")
	duplicate.Header.Add("Origin", secureOrigin)
	duplicate.Header.Add("Origin", secureOrigin)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, duplicate)
	if w.Code != http.StatusForbidden {
		t.Fatal("duplicate origins bypassed onboarding mutation protection", w.Code)
	}
	secureRequest(t, f.handler, cookie, "POST", path+"/creation", domain.OnboardingUpdate{Action: "start"}, 403, spoof)
	started := readOnboarding(t, secureRequest(t, f.handler, cookie, "POST", path+"/listening", domain.OnboardingUpdate{Action: "start"}, 200, nil))
	choices := domain.ListeningOnboardingChoices{StationID: "ai-tech"}
	listening := readOnboarding(t, secureRequest(t, f.handler, cookie, "POST", path+"/listening", domain.OnboardingUpdate{Revision: started.Listening.Revision, Action: "complete", Listening: &choices}, 200, nil))
	// A second browser session sees the same durable identity and progress.
	secondCookie := loginCookie(t, f.server, f.handler, free)
	second := readOnboarding(t, secureRequest(t, f.handler, secondCookie, "GET", path, nil, 200, nil))
	if domain.JSONHash(second.Onboarding) != domain.JSONHash(listening.Onboarding) {
		t.Fatal("another device lost account progress")
	}
	// A successor account cannot deliver a previous account's pending update.
	secureRequest(t, f.handler, f.bobCookie, "POST", path+"/listening", domain.OnboardingUpdate{Revision: listening.Listening.Revision, Action: "save", Listening: &choices}, 403, spoof)
	bob := readOnboarding(t, secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/listeners/"+f.bob.ListenerID+"/onboarding", nil, 200, nil))
	if bob.Listening.Status != domain.OnboardingNotStarted {
		t.Fatal("account switching copied prior setup")
	}
	// Provision an administrator through the operator service rather than
	// trusting a request-supplied role.
	admin, err := f.server.Auth.CreateAccount(context.Background(), "onboarding-operator", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.server.Store.ChangeAccountGrant(context.Background(), admin.AccountID, free.AccountID, "assign", 0, plans.Creator, time.Hour, "onboarding-api-grant", now); err != nil {
		t.Fatal(err)
	}
	creator := readOnboarding(t, secureRequest(t, f.handler, cookie, "POST", path+"/creation", domain.OnboardingUpdate{Action: "start"}, 200, nil))
	creation := creator.Creation.Choices
	creation.Name, creation.Purpose = "My later creator setup", "A useful first station"
	creator = readOnboarding(t, secureRequest(t, f.handler, cookie, "POST", path+"/creation", domain.OnboardingUpdate{Revision: 1, Action: "save", Creation: &creation}, 200, nil))
	f.server.Now = func() time.Time { return now.Add(time.Hour) }
	expired := readOnboarding(t, secureRequest(t, f.handler, cookie, "GET", path, nil, 200, nil))
	if expired.CanCreate || domain.JSONHash(expired.Onboarding) != domain.JSONHash(creator.Onboarding) || expired.Listening.Status != domain.OnboardingCompleted {
		t.Fatal("grant expiry lost progress or resurfaced listening")
	}
	for _, action := range []string{"start", "save", "resume", "complete"} {
		secureRequest(t, f.handler, cookie, "POST", path+"/creation", domain.OnboardingUpdate{Revision: creator.Creation.Revision, Action: action}, 403, nil)
	}
	dismissed := readOnboarding(t, secureRequest(t, f.handler, cookie, "POST", path+"/creation", domain.OnboardingUpdate{Revision: creator.Creation.Revision, Action: "dismiss"}, 200, nil))
	if domain.JSONHash(dismissed.Creation.Choices) != domain.JSONHash(creation) || speech.calls.Load() != 0 {
		t.Fatal("downgrade dismissal lost saved choices or called speech")
	}
}

func TestOnboardingCreatorCompletionUsesExistingOwnedDraftAndProviderCatalog(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	speech := &catalogSpeech{}
	f.server.Audio.Speech = speech
	path := "/v1/listeners/" + f.alice.ListenerID + "/onboarding"
	started := readOnboarding(t, secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/creation", domain.OnboardingUpdate{Action: "start"}, 200, nil))
	creation := started.Creation.Choices
	creation.Name, creation.Purpose = "My first guided station", "Explain a current project"
	invalid := creation
	invalid.Hosts = append([]domain.Host{}, creation.Hosts...)
	invalid.Hosts[0].Voice = "absent-provider-voice"
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/creation", domain.OnboardingUpdate{Revision: 1, Action: "save", Creation: &invalid}, 400, nil)
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/creation", domain.OnboardingUpdate{Revision: 1, Action: "complete", Creation: &creation}, 400, nil)
	stationResponse := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels", map[string]any{"name": creation.Name, "description": creation.Purpose, "visibility": creation.Visibility, "publication_mode": "manual", "source_mode": creation.SourceMode, "topic_ids": creation.TopicIDs, "source_ids": creation.SourceIDs}, 201, nil)
	var station domain.Channel
	if err := json.Unmarshal(stationResponse.Body.Bytes(), &station); err != nil {
		t.Fatal(err)
	}
	creation.StationID = station.ID
	stationSaved := readOnboarding(t, secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/creation", domain.OnboardingUpdate{Revision: 1, Action: "save", Creation: &creation}, 200, nil))
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/creation", domain.OnboardingUpdate{Revision: stationSaved.Creation.Revision, Action: "complete"}, 400, nil)
	draftResponse := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/drafts", map[string]any{"content": domain.CreatorContent{Title: "My first saved draft", Context: "Private authored work"}}, 201, nil)
	var draft domain.CreatorDraft
	if err := json.Unmarshal(draftResponse.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	creation.DraftID = draft.ID
	complete := domain.OnboardingUpdate{Revision: stationSaved.Creation.Revision, Action: "complete", Creation: &creation}
	completed := readOnboarding(t, secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/creation", complete, 200, nil))
	retried := readOnboarding(t, secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/creation", complete, 200, nil))
	if completed.Creation.Status != domain.OnboardingCompleted || completed.Listening.Status != domain.OnboardingNotStarted || domain.JSONHash(completed.Onboarding) != domain.JSONHash(retried.Onboarding) {
		t.Fatal("first draft completion was not exact and independent", completed, retried)
	}
	bobPath := "/v1/listeners/" + f.bob.ListenerID + "/onboarding/creation"
	secureRequest(t, f.handler, f.bobCookie, "POST", bobPath, domain.OnboardingUpdate{Action: "start", Creation: &creation}, 404, nil)
	badDraft := creation
	badDraft.DraftID = "missing-draft"
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/creation", domain.OnboardingUpdate{Revision: completed.Creation.Revision, Action: "save", Creation: &badDraft}, 404, nil)
	if _, err := f.server.Store.LatestShow(context.Background(), station.ID); err == nil || speech.calls.Load() != 0 {
		t.Fatal("guided station or draft state produced a publication or recording")
	}
}
