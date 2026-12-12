package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func reportsAdmin(t *testing.T, f secureFixture) *http.Cookie {
	t.Helper()
	admin, err := f.server.Auth.CreateAccount(context.Background(), "report-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	return loginCookie(t, f.server, f.handler, admin)
}

func reportInput(id string) domain.ListenerReportInput {
	return domain.ListenerReportInput{RequestID: id, Kind: "problem", Category: "playback", ListenerReportData: domain.ListenerReportData{Description: "  This is my own private description with https://example.invalid/?personal=yes  ", Context: domain.ReportContext{Build: "release-6", Route: "/stories", Client: "phone_browser", PlayerStyle: "disc", PlayState: "paused", PositionMS: 123, PlayID: "play-one", RecentErrors: []string{"abcdef0123456789"}}}}
}

func reportReceipt(t *testing.T, data []byte) domain.ListenerReportReceipt {
	t.Helper()
	var value domain.ListenerReportReceipt
	if err := json.Unmarshal(data, &value); err != nil || value.ID == "" || value.ReceivedAt.IsZero() {
		t.Fatal(string(data), err)
	}
	return value
}

func TestListenerReportsIdentityIdempotencyAndFrozenContext(t *testing.T) {
	f := invitedFixture(t)
	admin := reportsAdmin(t, f)
	input := reportInput("general-report")
	secureRequest(t, f.handler, nil, "POST", "/v1/reports", input, 401, nil)
	_, local := setup(t, providers.DisabledSpeech{})
	actorRequest(t, local, "alice", "POST", "/v1/reports", input, 401)
	w := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 200, nil)
	receipt := reportReceipt(t, w.Body.Bytes())
	if strings.Contains(w.Body.String(), "description") || strings.Contains(w.Body.String(), f.bob.AccountID) || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("receipt leaked report data", w.Body.String())
	}
	retry := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 200, nil)
	if retry.Body.String() != w.Body.String() {
		t.Fatal("retry changed receipt")
	}
	changed := input
	changed.Description = "Changed"
	conflict := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", changed, 409, nil)
	if !strings.Contains(conflict.Body.String(), "report_request_changed") {
		t.Fatal(conflict.Body.String())
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/admin/reports", nil, 403, nil)
	detail := secureRequest(t, f.handler, admin, "GET", "/v1/admin/reports/"+receipt.ID, nil, 200, nil)
	var got struct {
		Report    domain.ListenerReport           `json:"report"`
		Revisions []domain.ListenerReportRevision `json:"revisions"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &got); err != nil || got.Report.Data.Description != strings.TrimSpace(input.Description) || got.Report.Data.Context.Build != input.Context.Build || len(got.Revisions) != 1 || got.Report.StationID != "" {
		t.Fatal("report context lost", detail.Body.String(), err)
	}
	if strings.Contains(detail.Body.String(), f.bob.AccountID) {
		t.Fatal("detail exposed listener account through initial audit", detail.Body.String())
	}
	idea := input
	idea.RequestID = "idea"
	idea.Kind = "idea"
	idea.Category = ""
	idea.Context.Route = "/stories/private?token=secret"
	idea.Context.Build = "bad build"
	idea.Context.Format = "forged"
	ideaReceipt := reportReceipt(t, secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", idea, 200, nil).Body.Bytes())
	stored, err := f.server.Store.ListenerReport(context.Background(), ideaReceipt.ID)
	if err != nil || stored.Data.Context.Route != "other" || stored.Data.Context.Build != "unknown" || stored.Data.Context.Format != "" || stored.Kind != "idea" {
		t.Fatal("diagnostics retained unstructured context", stored, err)
	}
}

func TestListenerReportsValidationAndExactPrivatePublicationAccess(t *testing.T) {
	f := invitedFixture(t)
	input := reportInput("private")
	input.StationID, input.SegmentID = f.station.ID, f.segment.ID
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 404, nil)
	input.SegmentID = "" // A station-only report also requires access.
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 404, nil)
	station := originalStation(t, f, "community")
	pub := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("Report fixture")), "report-publication", "style", "community")
	input.StationID, input.SegmentID, input.PublicationID = station.ID, pub.Segment.ID, "wrong-publication"
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 404, nil)
	input.PublicationID = pub.Publication.ID
	input.Context.Format = "untrusted-client-format"
	w := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 200, nil)
	receipt := reportReceipt(t, w.Body.Bytes())
	stored, err := f.server.Store.ListenerReport(context.Background(), receipt.ID)
	if err != nil || stored.PublicationID != pub.Publication.ID || stored.Data.Context.Format != pub.Segment.Format {
		t.Fatal("server did not derive format and exact publication", stored, err)
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/publications/"+pub.Publication.ID+"/withdraw", map[string]any{}, 200, nil)
	if retried := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 200, nil); retried.Body.String() != w.Body.String() {
		t.Fatal("receipt lost after withdrawal")
	}
	input.RequestID = "after-withdrawal"
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 404, nil)
	input.StationID, input.SegmentID, input.PublicationID = "", "", ""
	for _, mutate := range []func(*domain.ListenerReportInput){
		func(v *domain.ListenerReportInput) { v.Description = " " },
		func(v *domain.ListenerReportInput) {
			v.Description = strings.Repeat("é", domain.ReportDescriptionMax+1)
		},
		func(v *domain.ListenerReportInput) { v.Category = "unsupported" },
		func(v *domain.ListenerReportInput) { v.Kind = "bug" },
		func(v *domain.ListenerReportInput) { v.Context.RecentErrors = []string{"not-a-fingerprint"} },
		func(v *domain.ListenerReportInput) {
			v.Context.RecentErrors = make([]string, domain.ReportRecentErrorsMax+1)
		},
		func(v *domain.ListenerReportInput) { v.Context.PositionMS = -1 },
		func(v *domain.ListenerReportInput) { v.Context.Client = "raw user agent" },
		func(v *domain.ListenerReportInput) { v.Context.PlayState = "running" },
		func(v *domain.ListenerReportInput) { v.Context.PlayerStyle = "invented" },
	} {
		bad := input
		mutate(&bad)
		secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/reports", bad, 400, nil)
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/reports", map[string]any{"request_id": "unknown", "kind": "idea", "description": "Words", "context": map[string]any{"message": "not allowed"}}, 400, nil)
	// Soft deletion is a hidden station and must not allow fresh reports.
	input = reportInput("hidden")
	input.StationID = station.ID
	station, err = f.server.Store.Channel(context.Background(), station.ID)
	if err != nil {
		t.Fatal(err)
	}
	deleted := now
	station.DeletedAt = &deleted
	if _, err := f.server.Store.SaveChannel(context.Background(), station, station.SettingsVersion); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 404, nil)
}

func TestListenerReportsUnifiedPagingLegacyMappingAndTriage(t *testing.T) {
	f := invitedFixture(t)
	admin := reportsAdmin(t, f)
	station := originalStation(t, f, "community")
	pub := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("Inbox fixture")), "inbox-publication", "style", "community")
	legacyResponse := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/channels/"+station.ID+"/feedback", domain.FeedbackInput{RequestID: "old-report", SegmentID: pub.Segment.ID, Category: "audio", Text: "Old user words"}, 200, nil)
	var legacy domain.FeedbackReceipt
	if err := json.Unmarshal(legacyResponse.Body.Bytes(), &legacy); err != nil {
		t.Fatal(err)
	}
	input := reportInput("new-inbox")
	input.Kind = "idea"
	input.Category = ""
	newReceipt := reportReceipt(t, secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 200, nil).Body.Bytes())
	page := func(path string) domain.ReportPage {
		t.Helper()
		var p domain.ReportPage
		w := secureRequest(t, f.handler, admin, "GET", path, nil, 200, nil)
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := page("/v1/admin/reports?limit=1")
	if len(first.Reports) != 1 || first.Next == "" {
		t.Fatal(first)
	}
	second := page("/v1/admin/reports?limit=1&cursor=" + first.Next)
	if len(second.Reports) != 1 || second.Next != "" || first.Reports[0].ID == second.Reports[0].ID {
		t.Fatal("keyset lost equal-time report", first, second)
	}
	for _, p := range []domain.ReportPage{first, second} {
		if p.Reports[0].ID == legacy.ID && (!p.Reports[0].Legacy || p.Reports[0].Status != "new" || p.Reports[0].Kind != "problem") {
			t.Fatal(p)
		}
	}
	if p := page("/v1/admin/reports?kind=idea"); len(p.Reports) != 1 || p.Reports[0].ID != newReceipt.ID {
		t.Fatal(p)
	}
	if p := page("/v1/admin/reports?station=" + station.ID); len(p.Reports) != 1 || p.Reports[0].ID != legacy.ID {
		t.Fatal(p)
	}
	newPath, oldPath := "/v1/admin/reports/"+newReceipt.ID, "/v1/admin/reports/"+legacy.ID
	secureRequest(t, f.handler, admin, "PATCH", newPath, map[string]any{"status": "planned", "revision": 1, "note": "Tracked for next release"}, 200, nil)
	secureRequest(t, f.handler, admin, "PATCH", newPath, map[string]any{"status": "fixed", "revision": 1}, 409, nil)
	revs, err := f.server.Store.ListenerReportRevisions(context.Background(), newReceipt.ID)
	if err != nil || len(revs) != 2 || revs[1].Note != "Tracked for next release" || revs[1].Status != "planned" {
		t.Fatal(revs, err)
	}
	for i, status := range []string{"fixed", "triaged", "wont_fix", "planned"} {
		w := secureRequest(t, f.handler, admin, "PATCH", oldPath, map[string]any{"status": status, "revision": i + 1, "note": "Legacy annotation"}, 200, nil)
		var v domain.ListenerReport
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		want := "new"
		if status == "fixed" || status == "wont_fix" {
			want = "fixed"
		}
		if !v.Legacy || v.Status != want || v.Revision != i+2 {
			t.Fatal("legacy status mapping", v)
		}
		old, err := f.server.Store.FeedbackReport(context.Background(), legacy.ID)
		if err != nil || (old.Status == "resolved") != (want == "fixed") {
			t.Fatal("legacy path diverged", old, err)
		}
	}
	secureRequest(t, f.handler, admin, "PATCH", "/v1/admin/feedback/"+legacy.ID, map[string]any{"status": "resolved", "revision": 5}, 200, nil)
	if p := page("/v1/admin/reports?status=fixed"); len(p.Reports) != 1 || p.Reports[0].ID != legacy.ID {
		t.Fatal("old path triage not reflected", p)
	}
	secureRequest(t, f.handler, admin, "GET", oldPath, nil, 200, nil)
	secureRequest(t, f.handler, admin, "GET", "/v1/admin/reports?cursor=bad", nil, 400, nil)
}

func TestListenerReportsUseSeparatePerAccountHourlyLimiter(t *testing.T) {
	f := invitedFixture(t)
	for i := range domain.ReportsPerHour {
		input := reportInput(fmt.Sprintf("quota-%d", i))
		secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 200, nil)
	}
	w := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", reportInput("over-quota"), 429, nil)
	if w.Header().Get("Retry-After") != "3600" {
		t.Fatal(w.Header())
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/reports", reportInput("independent-account"), 200, nil)
	// Reports never consume the client-error or sign-in admission buckets.
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/listeners/"+f.bob.ListenerID+"/client-errors", map[string]any{"errors": []map[string]string{{"kind": "js_error", "build": "release-6"}}}, 200, nil)
	loginCookie(t, f.server, f.handler, f.bob)
	f.server.Now = func() time.Time { return now.Add(time.Hour) }
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", reportInput("next-hour"), 200, nil)
}

func TestSegmentRatingEndpointFeatureIdentityAccessAndAutomaticReport(t *testing.T) {
	f := invitedFixture(t)
	admin := reportsAdmin(t, f)
	station := originalStation(t, f, "community")
	pub := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("Rating fixture")), "rating-publication", "style", "community")
	path := "/v1/listeners/" + f.bob.ListenerID + "/ratings/" + pub.Publication.ID
	input := domain.SegmentRatingInput{Rating: "down", Reasons: []string{"fact_wrong"}, PlayID: "rating-play", PositionMS: 1234}
	w := secureRequest(t, f.handler, f.bobCookie, "PUT", path, input, 409, nil)
	if !strings.Contains(w.Body.String(), "feature_disabled") {
		t.Fatal(w.Body.String())
	}
	secureRequest(t, f.handler, admin, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "segment_ratings": true}, 200, nil)
	secureRequest(t, f.handler, f.aliceCookie, "PUT", path, input, 403, nil)
	coverage, err := f.server.Store.StationCoverage(context.Background(), f.station.ID, f.segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.bobCookie, "PUT", "/v1/listeners/"+f.bob.ListenerID+"/ratings/"+coverage.PublicationID, input, 404, nil)
	for _, bad := range []domain.SegmentRatingInput{{Rating: "maybe"}, {Rating: "up", Reasons: []string{"fact_wrong"}}, {Rating: "down", Reasons: []string{"clear_explanation"}}, {Rating: "none", Reasons: []string{"other"}}, {Rating: "up", Note: strings.Repeat("字", domain.RatingNoteMax+1)}, {Rating: "down", PositionMS: -1}} {
		secureRequest(t, f.handler, f.bobCookie, "PUT", path, bad, 400, nil)
	}
	first := secureRequest(t, f.handler, f.bobCookie, "PUT", path, input, 200, nil)
	var rating domain.SegmentRating
	if err := json.Unmarshal(first.Body.Bytes(), &rating); err != nil || rating.Revision != 1 {
		t.Fatal(rating, err)
	}
	retry := secureRequest(t, f.handler, f.bobCookie, "PUT", path, input, 200, nil)
	var retried struct {
		domain.SegmentRating
		ReportCreated *bool `json:"report_created"`
	}
	if err := json.Unmarshal(retry.Body.Bytes(), &retried); err != nil || domain.JSONHash(retried.SegmentRating) != domain.JSONHash(rating) || retried.ReportCreated == nil || *retried.ReportCreated {
		t.Fatal("identical rating changed or created another report", retry.Body.String(), err)
	}
	input.Note = "My own note"
	input.Reasons = []string{"audio_problem", "fact_wrong"}
	secureRequest(t, f.handler, f.bobCookie, "PUT", path, input, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "PUT", path, domain.SegmentRatingInput{Rating: "none"}, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "PUT", path, input, 200, nil)
	page, err := f.server.Store.ListenerReports(context.Background(), store.ReportFilter{})
	if err != nil || len(page.Reports) != 1 || page.Reports[0].Category != "content" || page.Reports[0].Data.Description != "Listener marked this segment" || page.Reports[0].PublicationID != pub.Publication.ID || page.Reports[0].Data.Context.PositionMS != 1234 {
		t.Fatal("auto report duplicated or lost first context", page, err)
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/publications/"+pub.Publication.ID+"/withdraw", map[string]any{}, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "PUT", path, input, 404, nil)
}

// Capture the internal transport rather than sending any external mail.
type reportMailCapture struct {
	mu        sync.Mutex
	messages  []auth.DeliveryMessage
	delivered chan struct{}
}

func (m *reportMailCapture) Send(_ context.Context, message auth.DeliveryMessage) error {
	m.mu.Lock()
	m.messages = append(m.messages, message)
	m.mu.Unlock()
	if m.delivered != nil {
		m.delivered <- struct{}{}
	}
	return fmt.Errorf("fixture delivery failure")
}

func (m *reportMailCapture) snapshot() []auth.DeliveryMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]auth.DeliveryMessage(nil), m.messages...)
}

func (m *reportMailCapture) wait(t *testing.T, count int) []auth.DeliveryMessage {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for len(m.snapshot()) < count {
		select {
		case <-m.delivered:
		case <-deadline.C:
			t.Fatalf("expected %d notice attempts, got %d", count, len(m.snapshot()))
		}
	}
	return m.snapshot()
}

func TestListenerReportEmailFailureDoesNotFailOrRepeatSubmission(t *testing.T) {
	f := invitedFixture(t)
	if err := f.server.Store.CreateAccount(context.Background(), auth.Account{Principal: auth.Principal{AccountID: "emailed-admin", ListenerID: "emailed-admin", Handle: "emailed-admin", Role: "admin"}, Email: "admin@example.invalid", Active: true, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	mail := &reportMailCapture{delivered: make(chan struct{}, 100)}
	f.server.Auth.Delivery = mail
	input := reportInput("email-report")
	first := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", input, 200, nil)
	messages := mail.wait(t, 1)
	if len(messages) != 1 {
		t.Fatal("notice repeated after failed send", len(messages))
	}
	message := messages[0]
	serialized, _ := json.Marshal(message)
	if message.Kind != auth.AdminReportNotice || message.ReportKind != "problem" || message.ReportCategory != "playback" || !strings.Contains(message.Link, reportReceipt(t, first.Body.Bytes()).ID) || strings.Contains(string(serialized), "personal=yes") {
		t.Fatal("mail includes description or lacks structured context", message)
	}
}
