package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func reportMailAdmin(t *testing.T, f secureFixture) *reportMailCapture {
	t.Helper()
	if err := f.server.Store.CreateAccount(context.Background(), auth.Account{Principal: auth.Principal{AccountID: "mail-admin", ListenerID: "mail-admin", Handle: "mail-admin", Role: "admin"}, Email: "admin@example.invalid", Active: true, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	mail := &reportMailCapture{delivered: make(chan struct{}, 100)}
	f.server.Auth.Delivery = mail
	return mail
}

// Astra's flood probe: exhausting manual submissions must also suppress
// automatic reports, while every rating still commits without a play event.
func TestRatingReportsShareExhaustedManualQuota(t *testing.T) {
	for _, reason := range []string{"fact_wrong", "audio_problem"} {
		t.Run(reason, func(t *testing.T) {
			f := invitedFixture(t)
			admin := reportsAdmin(t, f)
			secureRequest(t, f.handler, admin, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "segment_ratings": true}, 200, nil)
			station := originalStation(t, f, "community")
			for i := range domain.ReportsPerHour {
				secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", reportInput(fmt.Sprintf("fill-quota-%d", i)), 200, nil)
			}
			secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", reportInput("over-quota"), 429, nil)
			mail := reportMailAdmin(t, f)
			for i := range domain.ReportsPerHour + 1 {
				pub := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript(fmt.Sprintf("Publication %d", i))), fmt.Sprintf("pub-%d", i), "style", "community")
				path := "/v1/listeners/" + f.bob.ListenerID + "/ratings/" + pub.Publication.ID
				w := secureRequest(t, f.handler, f.bobCookie, "PUT", path, domain.SegmentRatingInput{Rating: "down", Reasons: []string{reason}}, 200, nil)
				var response struct {
					domain.SegmentRating
					ReportCreated *bool `json:"report_created"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.ReportCreated == nil || *response.ReportCreated || response.Rating != "down" || response.Revision != 1 {
					t.Errorf("suppressed report must be explicit without losing rating: %s (%v)", w.Body.String(), err)
				}
				stored, err := f.server.Store.SegmentRating(context.Background(), f.bob.ListenerID, pub.Publication.ID)
				if err != nil || stored.Rating != "down" || len(stored.Reasons) != 1 || stored.Reasons[0] != reason {
					t.Fatal("over-budget rating was not saved", stored, err)
				}
			}
			page, err := f.server.Store.ListenerReports(context.Background(), store.ReportFilter{})
			if err != nil || len(page.Reports) != domain.ReportsPerHour || len(mail.snapshot()) != 0 {
				t.Fatalf("exhausted quota: reports=%d notices=%d err=%v", len(page.Reports), len(mail.snapshot()), err)
			}
		})
	}
}

func TestRatingReportConsumesManualQuotaAndResetsNextHour(t *testing.T) {
	f := invitedFixture(t)
	admin := reportsAdmin(t, f)
	secureRequest(t, f.handler, admin, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "segment_ratings": true}, 200, nil)
	station := originalStation(t, f, "community")
	pub := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("Shared quota")), "shared-quota-pub", "style", "community")
	path := "/v1/listeners/" + f.bob.ListenerID + "/ratings/" + pub.Publication.ID
	for i := range domain.ReportsPerHour - 1 {
		secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", reportInput(fmt.Sprintf("quota-%d", i)), 200, nil)
	}
	for _, rating := range []string{"up", "none"} {
		secureRequest(t, f.handler, f.bobCookie, "PUT", path, domain.SegmentRatingInput{Rating: rating}, 200, nil)
	}
	w := secureRequest(t, f.handler, f.bobCookie, "PUT", path, domain.SegmentRatingInput{Rating: "down", Reasons: []string{"fact_wrong"}}, 200, nil)
	var response struct {
		ReportCreated bool `json:"report_created"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || !response.ReportCreated {
		t.Fatal("last quota slot did not create report", w.Body.String(), err)
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", reportInput("automatic-used-last-slot"), 429, nil)
	// Existing deduplicated automatic reports never consume another slot.
	f.server.Now = func() time.Time { return now.Add(time.Hour) }
	for i := range domain.ReportsPerHour + 1 {
		secureRequest(t, f.handler, f.bobCookie, "PUT", path, domain.SegmentRatingInput{Rating: "down", Reasons: []string{"audio_problem"}, Note: fmt.Sprintf("revision %d", i)}, 200, nil)
	}
	for i := range domain.ReportsPerHour {
		secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", reportInput(fmt.Sprintf("next-hour-%d", i)), 200, nil)
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/reports", reportInput("other-account"), 200, nil)
}

func TestReportNoticesShareGlobalAndAccountReservationLimits(t *testing.T) {
	f := invitedFixture(t)
	mail := reportMailAdmin(t, f)
	// Capture deliberately fails delivery: failed reservations still count.
	for i := range domain.ReportsPerHour {
		secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/reports", reportInput(fmt.Sprintf("bob-%d", i)), 200, nil)
	}
	mail.wait(t, auth.AdminReportNoticesPerAccountPerHour)
	if len(mail.snapshot()) != auth.AdminReportNoticesPerAccountPerHour {
		t.Errorf("one submitting account sent %d attempts; want 3", len(mail.snapshot()))
	}
	for i := range domain.ReportsPerHour {
		secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/reports", reportInput(fmt.Sprintf("alice-%d", i)), 200, nil)
	}
	mail.wait(t, 2*auth.AdminReportNoticesPerAccountPerHour)
	if len(mail.snapshot()) != 2*auth.AdminReportNoticesPerAccountPerHour {
		t.Errorf("two submitting accounts sent %d attempts; want 6", len(mail.snapshot()))
	}
	for i := range 3 {
		account, err := f.server.Auth.CreateAccount(context.Background(), fmt.Sprintf("reporter-%d", i), "listener", "")
		if err != nil {
			t.Fatal(err)
		}
		cookie := loginCookie(t, f.server, f.handler, account)
		for j := range 3 {
			secureRequest(t, f.handler, cookie, "POST", "/v1/reports", reportInput(fmt.Sprintf("reporter-%d-%d", i, j)), 200, nil)
		}
	}
	mail.wait(t, auth.AdminReportNoticesPerHour)
	if len(mail.snapshot()) != auth.AdminReportNoticesPerHour {
		t.Fatalf("global notice budget sent %d attempts; want 10", len(mail.snapshot()))
	}
	page, err := f.server.Store.ListenerReports(context.Background(), store.ReportFilter{})
	if err != nil || len(page.Reports) != 2*domain.ReportsPerHour+9 {
		t.Fatal("notice throttling lost submissions", len(page.Reports), err)
	}
}
