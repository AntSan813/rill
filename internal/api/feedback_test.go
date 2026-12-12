package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestFeedbackInvitedAnchorReceiptWithdrawalAndAdminTriage(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	speech := &segueSpeech{}
	f.server.Audio.Speech = speech
	station := originalStation(t, f, "community")
	content := originalScript("PRIVATE TRANSCRIPT TITLE SENTINEL")
	content.Context = "PRIVATE CONTEXT SENTINEL"
	publication := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, content), "feedback-publish", "style", "community")
	path := "/v1/channels/" + station.ID + "/feedback"
	input := domain.FeedbackInput{RequestID: "listener-report", SegmentID: publication.Segment.ID, Category: "content", Text: "  Please inspect the claim in the first turn.  "}
	secureRequest(t, f.handler, nil, "POST", path, input, 401, map[string]string{"X-FinalFM-Listener": f.bob.ListenerID})
	privateInput := input
	privateInput.SegmentID = f.segment.ID
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/channels/"+f.station.ID+"/feedback", privateInput, 404, nil)
	w := secureRequest(t, f.handler, f.bobCookie, "POST", path, input, 200, nil)
	var receipt domain.FeedbackReceipt
	if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || receipt.StationID != station.ID || receipt.SegmentID != publication.Segment.ID {
		t.Fatal("exact receipt", receipt, err)
	}
	var receiptFields map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &receiptFields); err != nil || len(receiptFields) != 4 || strings.Contains(w.Body.String(), "PRIVATE") || strings.Contains(w.Body.String(), input.Text) {
		t.Fatal("receipt contains publication or submitted text", w.Body.String(), err)
	}
	changed := input
	changed.Category = "audio"
	conflict := secureRequest(t, f.handler, f.bobCookie, "POST", path, changed, 409, nil)
	if !strings.Contains(conflict.Body.String(), "feedback_request_changed") {
		t.Fatal("report conflict has no precise code")
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/admin/feedback", nil, 403, map[string]string{"X-FinalFM-Admin": "true"})
	operator, err := f.server.Auth.CreateAccount(context.Background(), "feedback-operator", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := loginCookie(t, f.server, f.handler, operator)
	w = secureRequest(t, f.handler, adminCookie, "GET", "/v1/admin/feedback", nil, 200, nil)
	var reports []domain.FeedbackReport
	if err := json.Unmarshal(w.Body.Bytes(), &reports); err != nil || len(reports) != 1 || reports[0].PublicationID != publication.Publication.ID || reports[0].ScriptRevision != publication.Publication.ScriptRevision || reports[0].Text != strings.TrimSpace(input.Text) {
		t.Fatal("triage lost exact anchor/user text", reports, err)
	}
	if strings.Contains(w.Body.String(), "PRIVATE") || strings.Contains(w.Body.String(), f.bob.AccountID) || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("general triage copied private content or account", w.Body.String())
	}
	detail := secureRequest(t, f.handler, adminCookie, "GET", "/v1/admin/feedback/"+receipt.ID, nil, 200, nil)
	if !strings.Contains(detail.Body.String(), "observed_at") || !strings.Contains(detail.Body.String(), "segment_usage") || strings.Contains(detail.Body.String(), "PRIVATE") {
		t.Fatal("current operational context missing or private", detail.Body.String())
	}
	secureRequest(t, f.handler, adminCookie, "PATCH", "/v1/admin/feedback/"+receipt.ID, map[string]any{"revision": 1, "status": "resolved"}, 200, nil)
	stale := secureRequest(t, f.handler, adminCookie, "PATCH", "/v1/admin/feedback/"+receipt.ID, map[string]any{"revision": 1, "status": "open"}, 409, nil)
	if !strings.Contains(stale.Body.String(), "feedback_changed") {
		t.Fatal("triage stale write has no precise code")
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/publications/"+publication.Publication.ID+"/withdraw", map[string]any{}, 200, nil)
	retried := secureRequest(t, f.handler, f.bobCookie, "POST", path, input, 200, nil)
	if retried.Body.String() != wReceiptJSON(t, receipt) {
		t.Fatal("completed receipt retry changed after withdrawal", retried.Body.String())
	}
	newInput := input
	newInput.RequestID = "new-after-withdrawal"
	secureRequest(t, f.handler, f.bobCookie, "POST", path, newInput, 404, nil)
	secureRequest(t, f.handler, adminCookie, "GET", "/v1/admin/feedback/"+receipt.ID, nil, 200, nil)
	if speech.calls.Load() != 0 {
		t.Fatal("feedback/triage requested provider speech")
	}
}

func wReceiptJSON(t *testing.T, value domain.FeedbackReceipt) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data) + "\n"
}

func TestOwnerInsightsInvitedHeartbeatsPinProvenanceAndExcludeSelfTests(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	station := originalStation(t, f, "community")
	publication := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("Owner totals fixture")), "totals-publish", "style", "community")
	at := now
	f.server.Now = func() time.Time { return at }
	input := func(ms int64) map[string]any {
		return map[string]any{"station_id": station.ID, "listened_ms": ms, "segments": []map[string]any{{"segment_id": publication.Segment.ID, "listened_ms": ms}}, "ended": false}
	}
	bobPath := "/v1/listeners/" + f.bob.ListenerID + "/sessions/"
	// A preexisting unclaimed prototype session remains unknown when an
	// authenticated request with that listener later adds cumulative activity.
	old := store.ListeningHeartbeat{StationID: &station.ID, Segments: []store.ListeningSegment{{SegmentID: publication.Segment.ID}}}
	if _, err := f.server.Store.RecordListening(context.Background(), f.bob.ListenerID, "legacy-session", old, at); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", bobPath+"legacy-session", input(1000), 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "POST", bobPath+"authenticated-session", input(0), 200, nil)
	at = at.Add(time.Minute)
	for range 2 {
		secureRequest(t, f.handler, f.bobCookie, "POST", bobPath+"authenticated-session", input(60000), 200, nil)
	}
	spoof := input(0)
	spoof["authenticated_account_id"] = f.alice.AccountID
	secureRequest(t, f.handler, f.bobCookie, "POST", bobPath+"spoof", spoof, 400, nil)
	if err := f.server.Store.SetAccountTestTraffic(context.Background(), f.bob.AccountID, true); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", bobPath+"test-session", input(0), 200, nil)
	if err := f.server.Store.SetAccountTestTraffic(context.Background(), f.bob.AccountID, false); err != nil {
		t.Fatal(err)
	}
	at = at.Add(5 * time.Second)
	secureRequest(t, f.handler, f.bobCookie, "POST", bobPath+"test-session", input(5000), 200, nil)
	alicePath := "/v1/listeners/" + f.alice.ListenerID + "/sessions/self"
	secureRequest(t, f.handler, f.aliceCookie, "POST", alicePath, input(0), 200, nil)
	at = at.Add(time.Second)
	secureRequest(t, f.handler, f.aliceCookie, "POST", alicePath, input(1000), 200, nil)
	path := "/v1/channels/" + station.ID + "/owner-insights"
	secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 403, map[string]string{"X-FinalFM-Listener": f.alice.ListenerID})
	w := secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil)
	var value domain.OwnerInsights
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil || value.AuthenticatedListeners != 1 || value.ListenedMS != 60000 || value.ListeningMinutes != 1 || value.AudienceAttributionComplete || value.PublishedTreatments == nil || *value.PublishedTreatments != 1 || !value.PublicationLineageComplete {
		t.Fatal("audience totals fabricated provenance or duplicated time", w.Body.String(), err)
	}
	if strings.Contains(w.Body.String(), f.bob.AccountID) || strings.Contains(w.Body.String(), "self") || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("owner aggregate exposed individual identity")
	}
}
