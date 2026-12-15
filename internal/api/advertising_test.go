package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func decodeAdvertising(t *testing.T, response *httptest.ResponseRecorder) advertising.Settings {
	t.Helper()
	var value struct {
		Settings  advertising.Settings `json:"settings"`
		Creatives []json.RawMessage    `json:"creatives"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil || len(value.Creatives) != 0 {
		t.Fatal("invalid typed advertising response", response.Body.String(), err)
	}
	if response.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("settings response was cached", response.Header())
	}
	return value.Settings
}

func advertisingUpdate(revision int64, policy advertising.Policy) any {
	return struct {
		Revision int64 `json:"revision"`
		advertising.Policy
	}{revision, policy}
}

func configuredAdvertising(basis advertising.Basis) advertising.Policy {
	free, creator, creative := int64(2), int64(4), "finalfm-house-card-v1"
	return advertising.Policy{Enabled: true, Basis: basis, Tiers: advertising.Tiers{Free: advertising.TierPolicy{Interval: &free}, Creator: advertising.TierPolicy{Interval: &creator}, Studio: advertising.TierPolicy{AdFree: true}}, HouseCreativeID: &creative}
}

func decodeListenerPolicy(t *testing.T, response *httptest.ResponseRecorder) advertising.ListenerPolicy {
	t.Helper()
	var value advertising.ListenerPolicy
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil || response.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("invalid listener policy response", response.Body.String(), err)
	}
	return value
}

func TestAdvertisingAPIProtectsRevisionedSettingsAndLivePlanWithoutEditorialSideEffects(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	speech := &segueSpeech{}
	f.server.Audio.Speech = speech
	ctx := context.Background()
	stationBefore, err := f.server.Store.Channel(ctx, f.station.ID)
	if err != nil {
		t.Fatal(err)
	}
	showBefore, err := f.server.Store.LatestShow(ctx, f.station.ID)
	if err != nil {
		t.Fatal(err)
	}
	segmentBefore, err := f.server.Store.Segment(ctx, f.segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	admin := auth.Account{Principal: auth.Principal{AccountID: "ads-operator", ListenerID: "ads-admin-listener", Handle: "ads-operator", Role: "admin"}, Active: true, BaseTier: plans.Free, CreatedAt: now}
	if err := f.server.Store.CreateAccount(ctx, admin); err != nil {
		t.Fatal(err)
	}
	adminCookie := loginCookie(t, f.server, f.handler, admin)
	path := "/v1/admin/settings/advertising"
	initial := decodeAdvertising(t, secureRequest(t, f.handler, adminCookie, "GET", path, nil, 200, nil))
	if initial.Revision != 1 || initial.Enabled || initial.Basis != advertising.Unconfigured || initial.HouseCreativeID != nil || initial.Tiers.Free.Interval != nil || initial.Tiers.Creator.Interval != nil || !initial.Tiers.Studio.AdFree {
		t.Fatal("a read selected initial commercial cadence", initial)
	}
	policy := configuredAdvertising(advertising.CompletedSegments)
	policy.Google = &advertising.GoogleConfig{AudioEnabled: true, DisplayEnabled: true, AudioTagURL: "https://pubads.g.doubleclick.net/gampad/ads?iu=/0/fictional_fixture&ad_type=audio&env=instream&vpmute=0&gdfp_req=1&output=vast", DisplayClient: "ca-pub-0000000000000000", DisplaySlot: "0000000000"}
	spoof := map[string]string{"X-FinalFM-Admin": "true", "X-FinalFM-Listener": admin.ListenerID}
	for _, route := range []string{path, path + "/revisions"} {
		secureRequest(t, f.handler, nil, "GET", route, nil, 401, spoof)
		secureRequest(t, f.handler, f.aliceCookie, "GET", route, nil, 403, spoof)
	}
	secureRequest(t, f.handler, f.aliceCookie, "PUT", path, advertisingUpdate(1, policy), 403, spoof)
	for _, origin := range []string{"", "https://other.example"} {
		secureRequest(t, f.handler, adminCookie, "PUT", path, advertisingUpdate(1, policy), 403, map[string]string{"Origin": origin})
	}
	secureRequest(t, f.handler, adminCookie, "PUT", path, advertisingUpdate(1, advertising.Policy{Enabled: true, Basis: advertising.Unconfigured, Tiers: initial.Tiers}), 400, nil)
	unknown := configuredAdvertising(advertising.CompletedSegments)
	url := "https://example.com/unreviewed.wav"
	unknown.HouseCreativeID = &url
	secureRequest(t, f.handler, adminCookie, "PUT", path, advertisingUpdate(1, unknown), 400, nil)
	studioAds := configuredAdvertising(advertising.CompletedSegments)
	studioAds.Tiers.Studio.AdFree = false
	secureRequest(t, f.handler, adminCookie, "PUT", path, advertisingUpdate(1, studioAds), 400, nil)
	saved := decodeAdvertising(t, secureRequest(t, f.handler, adminCookie, "PUT", path, advertisingUpdate(1, policy), 200, nil))
	if saved.Revision != 2 || !saved.Enabled || !saved.UpdatedAt.Equal(now) || saved.Google == nil || domain.JSONHash(saved.Google) != domain.JSONHash(policy.Google) {
		t.Fatal("explicit save failed", saved)
	}
	stale := secureRequest(t, f.handler, adminCookie, "PUT", path, advertisingUpdate(1, advertising.DefaultPolicy()), 409, nil)
	if !strings.Contains(stale.Body.String(), "advertising_changed") {
		t.Fatal("stale update returned no stable conflict", stale.Body.String())
	}
	noOp := decodeAdvertising(t, secureRequest(t, f.handler, adminCookie, "PUT", path, advertisingUpdate(2, policy), 200, nil))
	if noOp.Revision != 2 {
		t.Fatal("no-op manufactured another settings revision", noOp)
	}
	for _, tier := range []plans.Tier{plans.Free, plans.Creator, plans.Studio} {
		account, cookie := planAccount(t, f, "ads-"+string(tier), tier)
		read := "/v1/listeners/" + account.ListenerID + "/ad-policy?effective_tier=studio"
		value := decodeListenerPolicy(t, secureRequest(t, f.handler, cookie, "GET", read, nil, 200, spoof))
		if value.EffectiveTier == nil || *value.EffectiveTier != tier || value.Revision != 2 || value.AdFree != (tier == plans.Studio) || value.Enabled != (tier != plans.Studio) {
			t.Fatal("requested plan or admin header replaced live plan", tier, value)
		}
		if tier == plans.Studio {
			if value.Interval != nil || value.Google != nil {
				t.Fatal("Studio received advertising inventory", value)
			}
		} else {
			if value.Google == nil || domain.JSONHash(value.Google) != domain.JSONHash(policy.Google) {
				t.Fatal("Google configuration did not survive authenticated policy resolution", value)
			}
			interval := int64(2)
			if tier == plans.Creator {
				interval = 4
			}
			if value.Interval == nil || *value.Interval != interval {
				t.Fatal("tier recurrence changed", value)
			}
		}
		secureRequest(t, f.handler, cookie, "GET", path, nil, 403, spoof)
		secureRequest(t, f.handler, cookie, "GET", "/v1/listeners/"+admin.ListenerID+"/ad-policy", nil, 403, spoof)
		secureRequest(t, f.handler, nil, "GET", read, nil, 401, spoof)
	}
	adminPolicy := decodeListenerPolicy(t, secureRequest(t, f.handler, adminCookie, "GET", "/v1/listeners/"+admin.ListenerID+"/ad-policy", nil, 200, nil))
	if !adminPolicy.Enabled || adminPolicy.AdFree || *adminPolicy.EffectiveTier != plans.Free {
		t.Fatal("administrative role granted ad-free listening", adminPolicy)
	}
	if err := f.server.Store.SetAccountTestTraffic(ctx, admin.AccountID, true); err != nil {
		t.Fatal(err)
	}
	qa := decodeListenerPolicy(t, secureRequest(t, f.handler, adminCookie, "GET", "/v1/listeners/"+admin.ListenerID+"/ad-policy", nil, 200, nil))
	if qa.Enabled != adminPolicy.Enabled || qa.AdFree != adminPolicy.AdFree {
		t.Fatal("QA traffic became a separate ad entitlement", qa)
	}
	var history []store.AdvertisingRevision
	historyResponse := secureRequest(t, f.handler, adminCookie, "GET", path+"/revisions", nil, 200, nil)
	if err := json.Unmarshal(historyResponse.Body.Bytes(), &history); err != nil || len(history) != 1 || history[0].Target != store.AdvertisingSetting || history[0].ActorID != admin.AccountID || history[0].Revision != 2 || history[0].Result != "success" || !history[0].Settings.Enabled {
		t.Fatal("immutable actor/revision audit failed", historyResponse.Body.String(), err)
	}
	stationAfter, err := f.server.Store.Channel(ctx, f.station.ID)
	if err != nil || domain.JSONHash(stationBefore) != domain.JSONHash(stationAfter) {
		t.Fatal("advertising changed station settings", err)
	}
	showAfter, err := f.server.Store.LatestShow(ctx, f.station.ID)
	if err != nil || domain.JSONHash(showBefore) != domain.JSONHash(showAfter) {
		t.Fatal("advertising changed editorial playout", err)
	}
	segmentAfter, err := f.server.Store.Segment(ctx, f.segment.ID)
	if err != nil || domain.JSONHash(segmentBefore) != domain.JSONHash(segmentAfter) || speech.calls.Load() != 0 {
		t.Fatal("advertising touched publication/speech", err)
	}
}

func TestAdvertisingAPIGrantExpiryAndPolicyChangesResolveAtReadWithoutProviderCalls(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	speech := &segueSpeech{}
	f.server.Audio.Speech = speech
	ctx := context.Background()
	admin, err := f.server.Auth.CreateAccount(ctx, "ads-grant-operator", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := loginCookie(t, f.server, f.handler, admin)
	account, cookie := planAccount(t, f, "ads-expiry", plans.Free)
	clock := now
	f.server.Now = func() time.Time { return clock }
	f.server.Auth.Now = func() time.Time { return clock }
	path := "/v1/admin/settings/advertising"
	policy := configuredAdvertising(advertising.AudibleTime)
	decodeAdvertising(t, secureRequest(t, f.handler, adminCookie, "PUT", path, advertisingUpdate(1, policy), 200, nil))
	grant, err := f.server.Store.ChangeAccountGrant(ctx, admin.AccountID, account.AccountID, "assign", 0, plans.Studio, time.Minute, "ads-expiring-grant", clock)
	if err != nil {
		t.Fatal(err)
	}
	read := "/v1/listeners/" + account.ListenerID + "/ad-policy"
	active := decodeListenerPolicy(t, secureRequest(t, f.handler, cookie, "GET", read, nil, 200, nil))
	if !active.AdFree || active.Enabled || active.Interval != nil {
		t.Fatal("active grant not reflected", active)
	}
	clock = grant.ExpiresAt
	expired := decodeListenerPolicy(t, secureRequest(t, f.handler, cookie, "GET", read, nil, 200, nil))
	if expired.AdFree || !expired.Enabled || expired.Basis != advertising.AudibleTime || *expired.EffectiveTier != plans.Free || *expired.Interval != 2 {
		t.Fatal("session retained an expired effective plan", expired)
	}
	policy.HouseCreativeID = nil
	newInterval := int64(3)
	policy.Tiers.Free.Interval = &newInterval
	decodeAdvertising(t, secureRequest(t, f.handler, adminCookie, "PUT", path, advertisingUpdate(2, policy), 200, nil))
	empty := decodeListenerPolicy(t, secureRequest(t, f.handler, cookie, "GET", read, nil, 200, nil))
	if empty.Revision != 3 {
		t.Fatal("unselected inventory manufactured a creative", empty)
	}
	policy.Enabled = false
	decodeAdvertising(t, secureRequest(t, f.handler, adminCookie, "PUT", path, advertisingUpdate(3, policy), 200, nil))
	disabled := decodeListenerPolicy(t, secureRequest(t, f.handler, cookie, "GET", read, nil, 200, nil))
	if disabled.Revision != 4 || disabled.Enabled || disabled.Interval != nil || speech.calls.Load() != 0 {
		t.Fatal("disable switch failed or called providers", disabled)
	}
}

func TestAdvertisingAPILocalAdminConfiguresButLocalListenerNeverInfersPlan(t *testing.T) {
	s, handler := setup(t, testSpeech{})
	s.Producer.Text = unusedMeteredText{}
	speech := &segueSpeech{}
	s.Audio.Speech = speech
	path := "/v1/admin/settings/advertising"
	request(t, handler, "GET", path, nil, 403)
	request(t, handler, "PUT", path, advertisingUpdate(1, configuredAdvertising(advertising.CompletedSegments)), 403)
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	decodeAdvertising(t, secureRequest(t, handler, nil, "PUT", path, advertisingUpdate(1, configuredAdvertising(advertising.CompletedSegments)), 200, admin))
	value := decodeListenerPolicy(t, secureRequest(t, handler, nil, "GET", "/v1/listeners/local-browser/ad-policy?effective_tier=free", nil, 200, admin))
	if value.Enabled || value.EffectiveTier != nil || value.Interval != nil || speech.calls.Load() != 0 {
		t.Fatal("prototype headers enabled an inferred commercial policy", value)
	}
}

func TestAdvertisingPublisherVerificationIsPublicWhilePlacementsStayDisabled(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	speech := &segueSpeech{}
	f.server.Audio.Speech = speech
	ctx := context.Background()
	admin, err := f.server.Auth.CreateAccount(ctx, "publisher-operator", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	secureRequest(t, f.handler, nil, "GET", "/ads.txt", nil, 404, nil)
	policy := advertising.DefaultPolicy()
	for revision, publisher := range []string{"ca-pub-0000000000000000", "ca-pub-1111111111111111", ""} {
		policy.Google = &advertising.GoogleConfig{DisplayClient: publisher}
		saved := decodeAdvertising(t, secureRequest(t, f.handler, cookie, "PUT", "/v1/admin/settings/advertising", advertisingUpdate(int64(revision+1), policy), 200, nil))
		if saved.Enabled || saved.Google.AudioEnabled || saved.Google.DisplayEnabled || saved.Basis != advertising.Unconfigured {
			t.Fatal("site verification enabled advertising", saved)
		}
		status := 200
		if publisher == "" {
			status = 404
		}
		for _, method := range []string{"GET", "HEAD"} {
			response := secureRequest(t, f.handler, nil, method, "/ads.txt", nil, status, nil)
			if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
				t.Fatal("publisher verification was cached or served as HTML", response.Header())
			}
			if publisher != "" && method == "GET" {
				want := "google.com, " + strings.TrimPrefix(publisher, "ca-") + ", DIRECT, f08c47fec0942fa0\n"
				if response.Body.String() != want {
					t.Fatalf("publisher authorization = %q, want %q", response.Body.String(), want)
				}
			}
			if method == "HEAD" && response.Body.Len() != 0 {
				t.Fatal("HEAD returned a verification body", response.Body.String())
			}
		}
	}
	// Verification does not make the private configuration public or dispatch speech.
	secureRequest(t, f.handler, nil, "GET", "/v1/admin/settings/advertising", nil, 401, nil)
	if speech.calls.Load() != 0 {
		t.Fatal("publisher verification dispatched speech")
	}
}

func TestAdvertisingAPIUnseededReadsNeverCreateSettings(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "unseeded-settings.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	fixtureSQL, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fixtureSQL.Close() })
	if _, err := fixtureSQL.ExecContext(ctx, "DELETE FROM system_settings WHERE key=?", store.AdvertisingSetting); err != nil {
		t.Fatal(err)
	}
	server := &api.Server{Store: db, AllowedOrigins: []string{secureOrigin}, Now: func() time.Time { return now }}
	handler := server.Handler()
	admin := map[string]string{"X-FinalFM-Admin": "true"}
	for _, path := range []string{"/v1/admin/settings/advertising", "/v1/listeners/local-browser/ad-policy"} {
		response := secureRequest(t, handler, nil, "GET", path, nil, 404, admin)
		if response.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("unseeded settings response was cached", response.Header())
		}
	}
	secureRequest(t, handler, nil, "GET", "/ads.txt", nil, 404, nil)
	response := secureRequest(t, handler, nil, "GET", "/v1/admin/settings/advertising/revisions", nil, 200, admin)
	var revisions []store.AdvertisingRevision
	if err := json.Unmarshal(response.Body.Bytes(), &revisions); err != nil || len(revisions) != 0 {
		t.Fatal("unseeded history invented a mutation", response.Body.String(), err)
	}
	var count int
	if err := fixtureSQL.QueryRowContext(ctx, "SELECT count(*) FROM system_settings").Scan(&count); err != nil || count != 0 {
		t.Fatal("HTTP read created a settings row", count, err)
	}
}
