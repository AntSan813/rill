package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/analytics"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
)

func TestAnalyticsAPIEnforcesOwnerPlansSystemRolePeriodsAndPrivateResponses(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	speech := &segueSpeech{}
	f.server.Audio.Speech = speech
	for _, tier := range []plans.Tier{plans.Free, plans.Creator, plans.Studio} {
		owner, cookie := planAccount(t, f, "analytics-"+string(tier), tier)
		station, _, publication := savedPlanStation(t, f, owner)
		path := "/v1/channels/" + station.ID + "/owner-insights"
		for _, days := range []string{"7", "30", "90"} {
			status := 200
			if tier == plans.Free {
				status = 403
			}
			w := secureRequest(t, f.handler, cookie, "GET", path+"?days="+days, nil, status, nil)
			if tier == plans.Free {
				requirePlanResponse(t, w.Body.Bytes(), plans.OwnerAnalytics)
			} else {
				var value analytics.OwnerReport
				if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil || len(value.Daily) != value.Days || value.PublishedTreatments == nil || *value.PublishedTreatments != 1 || len(value.Publications) != 1 || value.Publications[0].Title != publication.Segment.Title {
					t.Fatal("typed owner response", w.Body.String(), err)
				}
			}
			if w.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatal("sensitive analytics cached", w.Header())
			}
		}
		secureRequest(t, f.handler, f.bobCookie, "GET", path+"?days=7", nil, 404, map[string]string{"X-FinalFM-Listener": owner.ListenerID, "X-FinalFM-Admin": "true"})
		secureRequest(t, f.handler, nil, "GET", path+"?days=7", nil, 401, map[string]string{"X-FinalFM-Listener": owner.ListenerID, "X-FinalFM-Admin": "true"})
		secureRequest(t, f.handler, cookie, "GET", "/v1/admin/insights", nil, 403, map[string]string{"X-FinalFM-Admin": "true"})
		if tier != plans.Free {
			// Shared station discovery does not grant its audience statistics or
			// the private publication's immutable label to another listener.
			station.Visibility = "community"
			if _, err := f.server.Store.SaveChannel(context.Background(), station, station.SettingsVersion); err != nil {
				t.Fatal(err)
			}
			denied := secureRequest(t, f.handler, f.bobCookie, "GET", path+"?days=7", nil, 403, map[string]string{"X-FinalFM-Admin": "true"})
			if strings.Contains(denied.Body.String(), publication.Segment.Title) {
				t.Fatal("visible station disclosed owner publication performance", denied.Body.String())
			}
			for _, period := range []string{"0", "365", "wrong"} {
				w := secureRequest(t, f.handler, cookie, "GET", path+"?days="+period, nil, 400, nil)
				if !strings.Contains(w.Body.String(), "invalid_period") {
					t.Fatal("period error", w.Body.String())
				}
			}
		}
	}
	// Administrative authority comes from the role, independently of tier, but
	// it never reaches a station that is private to someone else.
	operator := auth.Account{Principal: auth.Principal{AccountID: "analytics-admin", ListenerID: "analytics-admin-listener", Handle: "analytics-admin", Role: "admin"}, Active: true, BaseTier: plans.Free, CreatedAt: now}
	if err := f.server.Store.CreateAccount(context.Background(), operator); err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, operator)
	secureRequest(t, f.handler, cookie, "GET", "/v1/channels/"+f.station.ID+"/owner-insights?days=7", nil, 404, nil)
	shared, err := f.server.Store.Channel(context.Background(), f.station.ID)
	if err != nil {
		t.Fatal(err)
	}
	shared.Visibility = "community"
	if _, err := f.server.Store.SaveChannel(context.Background(), shared, shared.SettingsVersion); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, cookie, "GET", "/v1/channels/"+f.station.ID+"/owner-insights?days=7", nil, 200, nil)
	secureRequest(t, f.handler, nil, "GET", "/v1/admin/insights", nil, 401, map[string]string{"X-FinalFM-Admin": "true"})
	w := secureRequest(t, f.handler, cookie, "GET", "/v1/admin/insights?days=90", nil, 200, nil)
	var value analytics.SystemReport
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil || value.Days != 90 || len(value.Audience.Daily) != 90 || len(value.DailyUsage) != 90 || value.Accounts.Total == 0 || value.Usage.Total.Requests != 0 || len(value.Onboarding) != 2 {
		t.Fatal("typed system response", w.Body.String(), err)
	}
	for _, private := range []string{"Saved private creator work", "PRIVATE", "listener_id", "password_hash", "email", "author_handle"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatal("system overview copied private identity/content", private, w.Body.String())
		}
	}
	for _, period := range []string{"-1", "0", "365", "wrong"} {
		secureRequest(t, f.handler, cookie, "GET", "/v1/admin/insights?days="+period, nil, 400, nil)
	}
	if speech.calls.Load() != 0 {
		t.Fatal("analytics read initiated speech")
	}
}
