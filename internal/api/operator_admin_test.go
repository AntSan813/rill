package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

func TestOperatorAdministratorAdvertisingAndAccountActors(t *testing.T) {
	s, client, _ := operatorFixture(t)
	ctx := context.Background()
	s.Auth.Now = func() time.Time { return now }
	adsPath := "/v1/admin/settings/advertising"
	initial := decodeAdvertising(t, operatorRequest(t, client, "GET", adsPath, nil, 200))
	policy := configuredAdvertising(advertising.CompletedSegments)
	operatorRequest(t, client, "PUT", adsPath, advertisingUpdate(initial.Revision, policy), 200)
	operatorRequest(t, client, "PUT", adsPath, advertisingUpdate(initial.Revision, policy), 409)
	operatorRequest(t, client, "GET", adsPath+"/revisions", nil, 200)
	ads, err := s.Store.AdvertisingRevisions(ctx)
	if err != nil || len(ads) != 1 || ads[0].ActorID != auth.OperatorID {
		t.Fatal("advertising actor missing", ads, err)
	}
	issue := func(email string) auth.InvitationDelivery {
		t.Helper()
		w := operatorRequest(t, client, "POST", "/v1/admin/invitations", map[string]any{"email": email, "duration_days": 30, "expires_in_hours": 24, "delivery": "copy"}, 201)
		var result auth.InvitationDelivery
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.AcceptanceURL == "" {
			t.Fatal("missing copy invitation", w.Body.String(), err)
		}
		return result
	}
	invite := issue("operator-fixture@example.invalid")
	invitePath := "/v1/admin/invitations/" + invite.Invitation.ID
	operatorRequest(t, client, "POST", invitePath+"/reissue", map[string]any{"revision": invite.Invitation.Revision, "tier": "studio", "duration_days": 30, "expires_in_hours": 48, "delivery": "copy"}, 200)
	operatorRequest(t, client, "POST", invitePath+"/revoke", map[string]any{"revision": invite.Invitation.Revision + 1}, 200)
	active := issue("operator-active@example.invalid")
	acceptAccountInvite(t, s.Handler(), active, "operator-fixture-listener")
	id := active.Account.AccountID
	accountPath := "/v1/admin/accounts/" + id
	operatorRequest(t, client, "PUT", accountPath+"/grant", map[string]any{"revision": 1, "tier": "creator", "duration_days": 7}, 200)
	operatorRequest(t, client, "POST", accountPath+"/grant/extend", map[string]any{"revision": 2, "duration_days": 7}, 200)
	operatorRequest(t, client, "POST", accountPath+"/grant/revoke", map[string]any{"revision": 3}, 200)
	for _, action := range []string{"password-reset", "sessions/revoke", "suspend", "resume", "revoke"} {
		account, err := s.Store.Account(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		body := map[string]any{"revision": account.Revision}
		if action == "password-reset" {
			body["delivery"] = "copy"
		} else if action == "revoke" {
			body = map[string]any{}
		}
		operatorRequest(t, client, "POST", accountPath+"/"+action, body, 200)
	}
	for _, path := range []string{"/v1/admin/accounts", "/v1/admin/invitations", "/v1/admin/account-actions"} {
		operatorRequest(t, client, "GET", path, nil, 200)
	}
	actions, err := s.Store.AccountActions(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, action := range actions {
		if action.Action == "invitation_accept" {
			continue // The invited person accepts through their browser, outside the socket.
		}
		if action.ActorID != auth.OperatorID {
			t.Fatalf("lost operator actor: %+v", action)
		}
		counts[action.Action]++
	}
	for _, action := range []string{"invitation_create", "invitation_reissue", "invitation_revoke", "grant_assign", "grant_extend", "grant_revoke", "password_reset_issue", "revoke_sessions", "suspend", "resume"} {
		if counts[action] == 0 {
			t.Fatal("missing audited mutation", action, counts)
		}
	}
	if _, err := s.Store.Account(ctx, auth.OperatorID); err != auth.ErrAccountNotFound {
		t.Fatal("operator unexpectedly acquired a person account", err)
	}
}

func TestOperatorAdministratorFeedbackAndCommunityStation(t *testing.T) {
	f := invitedFixture(t)
	station := originalStation(t, f, "community")
	publication := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("Operator review fixture")), "operator-feedback-publication", "style", "community")
	report := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/channels/"+station.ID+"/feedback", domain.FeedbackInput{RequestID: "operator-report", SegmentID: publication.Segment.ID, Category: "content", Text: "Please check this claim"}, 200, nil)
	var receipt domain.FeedbackReceipt
	if err := json.Unmarshal(report.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	client := operatorClient(t, f.server.Handler())
	path := "/v1/channels/" + station.ID
	read := operatorRequest(t, client, "GET", path, nil, 200)
	if !strings.Contains(read.Body.String(), `"can_edit":true`) {
		t.Fatal("operator lost existing administrator community access", read.Body.String())
	}
	operatorRequest(t, client, "PATCH", path, map[string]any{"settings_version": station.SettingsVersion, "description": "Reviewed by an operator"}, 200)
	operatorRequest(t, client, "GET", path+"/owner-insights", nil, 200)
	policy, _ := f.server.Store.ProductionPolicy(context.Background())
	operatorRequest(t, client, "PATCH", path+"/production-budget", map[string]any{"version": policy.Version, "budget_microusd": 0}, 200)
	operatorRequest(t, client, "GET", "/v1/admin/feedback", nil, 200)
	feedbackPath := "/v1/admin/feedback/" + receipt.ID
	operatorRequest(t, client, "GET", feedbackPath, nil, 200)
	operatorRequest(t, client, "PATCH", feedbackPath, map[string]any{"revision": 1, "status": "resolved"}, 200)
	operatorRequest(t, client, "PATCH", feedbackPath, map[string]any{"revision": 1, "status": "open"}, 409)
	stored, err := f.server.Store.FeedbackReport(context.Background(), receipt.ID)
	if err != nil || stored.Status != "resolved" || stored.Revision != 2 {
		t.Fatal("operator triage did not persist", stored, err)
	}
	// Private resources retain the same indistinguishable refusal as browser administrators.
	operatorRequest(t, client, "GET", "/v1/channels/"+f.station.ID, nil, 404)
	operatorRequest(t, client, "GET", "/v1/channels/"+station.ID+"/drafts", nil, 200)
	// Local fixture speech exercises the long-operation access recheck without a cookie.
	operatorRequest(t, client, "POST", "/v1/segments/"+publication.Segment.ID+"/audio", map[string]any{}, 200)
}

func TestOperatorGlobalViewsMatchAdministrator(t *testing.T) {
	s, client, _ := operatorFixture(t)
	ctx := context.Background()
	admin, err := s.Auth.CreateAccount(ctx, "operator-parity-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, s, s.Handler(), admin)
	owner, err := s.Auth.CreateAccount(ctx, "operator-parity-owner", "listener", "person")
	if err != nil {
		t.Fatal(err)
	}
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "private-model-compatibility", owner.ListenerID, "private"
	channel.Hosts[0].Voice = "INCOMPATIBLE PRIVATE VOICE"
	if _, err := s.Store.CreateChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.RecordUsage(ctx, usage.Event{Operation: usage.Operation{Provider: "fixture", Model: "fixture", StationID: channel.ID, ResourceID: "PRIVATE JOB"}, At: now, Attempt: 1, Outcome: "fixture"}); err != nil {
		t.Fatal(err)
	}
	source := saveArticleSource(t, s.Store, "Private acquisition failure", "private-parity.example", owner.ListenerID, "public", nil)
	topics, _ := s.Store.Topics(ctx)
	if _, err := s.Store.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topics[0].ID, IntervalMinutes: 15, Enabled: true}, 0, now); err != nil {
		t.Fatal(err)
	}
	s.Connectors = acquisition.Registry{"rss": operatorConnector{fetch: func(context.Context, domain.Source, time.Time) ([]domain.Article, error) {
		return nil, errors.New("Fictional acquisition failure")
	}}}
	s.SyncNews(ctx)
	if len(s.NewsStatus().FeedErrors) == 0 {
		t.Fatal("fixture has no acquisition failure")
	}
	for _, path := range []string{modelSettingsPath, "/v1/usage", "/v1/admin/pipeline"} {
		invited := secureRequest(t, s.Handler(), cookie, "GET", path, nil, 200, nil)
		socket := operatorRequest(t, client, "GET", path, nil, 200)
		if invited.Body.String() != socket.Body.String() {
			t.Fatalf("operator and administrator views differ for %s:\nadmin: %s\noperator: %s", path, invited.Body, socket.Body)
		}
	}
}

func TestOperatorLegacyListenerCollisionCannotReadOrCopyPrivatePublication(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	station, _ := f.server.Store.Channel(ctx, f.station.ID)
	station.OwnerID = auth.OperatorID // A preexisting legacy listener, not the socket identity.
	if _, err := f.server.Store.SaveChannel(ctx, station, station.SettingsVersion); err != nil {
		t.Fatal(err)
	}
	target := originalStation(t, f, "community")
	client := operatorClient(t, f.server.Handler())
	t.Run("owner-insights", func(t *testing.T) {
		operatorRequest(t, client, "GET", "/v1/channels/"+station.ID+"/owner-insights", nil, 404)
	})
	t.Run("feedback", func(t *testing.T) {
		operatorRequest(t, client, "POST", "/v1/channels/"+station.ID+"/feedback", domain.FeedbackInput{RequestID: "collision-feedback", SegmentID: f.segment.ID, Category: "content", Text: "Must not access private content"}, 404)
	})
	t.Run("copy", func(t *testing.T) {
		operatorRequest(t, client, "POST", "/v1/channels/"+target.ID+"/drafts", map[string]any{"from_segment_id": f.segment.ID}, 404)
	})
	for _, path := range []string{"/v1/stories", "/v1/stories/" + f.segment.StoryID} {
		t.Run(path, func(t *testing.T) {
			response := operatorRequest(t, client, "GET", path, nil, 200)
			if strings.Contains(response.Body.String(), f.segment.ID) {
				t.Fatal("operator borrowed a colliding listener's private transcript", response.Body.String())
			}
		})
	}
}

func TestOperatorCannotBorrowLegacyListenerFollowUpHistory(t *testing.T) {
	s, _ := setup(t, testSpeech{})
	ctx := context.Background()
	sources, _ := stationCatalog(t, s)
	report := domain.Article{URL: "https://example.com/operator-frame-cached", Publisher: sources[0].Name, Title: "Fictional AI control measured outcome", Excerpt: "A fictional control blocks one measured misuse.", PublishedAt: now.Add(-time.Hour)}
	importStationReports(t, s, sources[0], []domain.Article{report})
	d1 := cachedFrameTarget(t, s, false)
	first := freezeCachedFrame(t, s, d1, domain.ExplanationFull, nil)
	association, err := s.Store.StationCoverage(ctx, d1.Coverage.StationID, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.CompletePublication(ctx, auth.OperatorID, auth.OperatorID, false, domain.ExactCompletion{CompletionID: "legacy-operator-baseline", StationID: association.StationID, PublicationID: association.PublicationID, SegmentID: first.ID, Coverage: association.Coverage}, now); err != nil {
		t.Fatal(err)
	}
	report.Excerpt, report.PublishedAt = "The fictional control now limits access after an independently reported bypass.", now.Add(-time.Minute)
	importStationReports(t, s, sources[0], []domain.Article{report})
	d2 := cachedFrameTarget(t, s, true)
	follow := freezeCachedFrame(t, s, d2, domain.ExplanationFollowUp, &d1)
	s.Auth, err = auth.New(s.Store, secureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Auth.Close)
	target := domain.DefaultChannel()
	target.ID, target.OwnerID, target.Visibility = "operator-copy-target", "alice", "community"
	target.PublicationMode, target.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	target.SourceIDs, target.TopicIDs = []string{}, []string{}
	if _, err := s.Store.CreateChannel(ctx, target); err != nil {
		t.Fatal(err)
	}
	client := operatorClient(t, s.Handler())
	operatorRequest(t, client, "GET", "/v1/segments/"+first.ID, nil, 200)
	t.Run("transcript", func(t *testing.T) { operatorRequest(t, client, "GET", "/v1/segments/"+follow.ID, nil, 404) })
	t.Run("copy", func(t *testing.T) {
		operatorRequest(t, client, "POST", "/v1/channels/"+target.ID+"/drafts", map[string]any{"from_segment_id": follow.ID}, 404)
	})
}

func TestOperatorFrameProductionUsesSocketAuthority(t *testing.T) {
	s, _, _ := operatorFixture(t)
	station := s.Producer.SnapshotChannel()
	client := operatorClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := s.Store.CheckFrameProduction(r.Context(), station.ID, station.SettingsVersion, "", true); err != nil {
			t.Error("socket administrator could not pass production dispatch", err)
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
	}))
	operatorRequest(t, client, "POST", "/dispatch-check", nil, 204)
}
