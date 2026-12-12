package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type readinessProjection struct {
	domain.ReadinessSettings
	Revision        int                   `json:"revision"`
	Stage           domain.ReadinessStage `json:"stage"`
	Target          int                   `json:"target"`
	UsualTuneInHour *int                  `json:"usual_tune_in_hour"`
	Timezone        string                `json:"timezone"`
}

func readinessFixture(t *testing.T) secureFixture {
	t.Helper()
	f := invitedFixture(t)
	// Make the tested station primary so requests use this guard rather than
	// the station producer already cached by invitedFixture with Preview.
	f.server.Producer = &editorial.Producer{
		Store: f.server.Store, Channel: f.station, Text: unusedMeteredText{},
		Memory: editorial.LocalMemory{Reader: f.server.Store}, Now: f.server.Now,
	}
	return f
}

func decodeReadiness(t *testing.T, raw []byte) readinessProjection {
	t.Helper()
	var value readinessProjection
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func recordReadinessSession(t *testing.T, f secureFixture, id string, start, updated time.Time, ended bool) {
	t.Helper()
	input := store.ListeningHeartbeat{StationID: &f.station.ID, Segments: []store.ListeningSegment{{SegmentID: f.segment.ID}}}
	if _, err := f.server.Store.RecordListening(context.Background(), f.alice.ListenerID, id, input, start); err != nil {
		t.Fatal(err)
	}
	input.ListenedMS, input.Segments[0].ListenedMS, input.Ended = 1000, 1000, ended
	if _, err := f.server.Store.RecordListening(context.Background(), f.alice.ListenerID, id, input, updated); err != nil {
		t.Fatal(err)
	}
}

func TestStationReadinessDefaultIsPrivateReadOnlyAndMeasured(t *testing.T) {
	f := readinessFixture(t)
	path := "/v1/stations/" + f.station.ID + "/readiness"
	for i := 0; i < 2; i++ {
		w := secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil)
		value := decodeReadiness(t, w.Body.Bytes())
		if value.Preset != domain.ReadinessWhenListening || value.Customize != nil || value.Revision != 0 || value.Stage != domain.ReadinessAsleep || value.Target != 0 || value.Timezone != "UTC" || value.UsualTuneInHour != nil {
			t.Fatal("wrong virtual defaults", w.Body.String())
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"ready", "in_progress"} {
			if string(fields[key]) != "0" {
				t.Errorf("%s must report no ready or open work for an asleep station: %s", key, fields[key])
			}
		}
		if string(fields["ahead_share_used"]) != "null" || string(fields["next_fill_at"]) != "null" || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("invented next fill or cacheable response", w.Body.String())
		}
	}
	read, err := f.server.Store.StationReadiness(context.Background(), f.station.ID)
	if err != nil || read.Revision != 0 || !read.SavedAt.IsZero() {
		t.Fatal("GET saved derived readiness", read, err)
	}
}

func TestStationReadinessSavesPreserveIdentityPlaybackAndSiblingSettings(t *testing.T) {
	f := readinessFixture(t)
	ctx := context.Background()
	path := "/v1/stations/" + f.station.ID + "/readiness"
	before, err := f.server.Store.Channel(ctx, f.station.ID)
	if err != nil {
		t.Fatal(err)
	}
	showBefore, err := f.server.Store.LatestShow(ctx, f.station.ID)
	if err != nil {
		t.Fatal(err)
	}
	stories, hours, days, share := 4, 72, 30, 0.25
	customize := domain.ReadinessCustomize{StoriesKeptReady: &stories, KeepReadyHours: &hours, KeepOneReadyDays: &days, UpdateWhen: "immediately", AheadShare: &share}
	w := secureRequest(t, f.handler, f.aliceCookie, "PUT", path, map[string]any{"revision": 0, "preset": "always_ready", "customize": customize}, 200, nil)
	first := decodeReadiness(t, w.Body.Bytes())
	if first.Revision != 1 || first.Preset != domain.ReadinessAlwaysReady || first.Customize == nil || domain.JSONHash(first.Customize) != domain.JSONHash(customize) {
		t.Fatal("save lost customization", w.Body.String())
	}
	after, err := f.server.Store.Channel(ctx, f.station.ID)
	if err != nil || domain.JSONHash(before) != domain.JSONHash(after) {
		t.Fatal("readiness changed recording identity or station settings", before, after, err)
	}
	showAfter, err := f.server.Store.LatestShow(ctx, f.station.ID)
	if err != nil || domain.JSONHash(showBefore) != domain.JSONHash(showAfter) {
		t.Fatal("readiness replaced playback", err)
	}
	// An ordinary station edit consumes its own version, preserving readiness.
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+f.station.ID, map[string]any{"settings_version": before.SettingsVersion, "description": "Independent metadata edit."}, 200, nil)
	read := decodeReadiness(t, secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if domain.JSONHash(read.ReadinessSettings) != domain.JSONHash(first.ReadinessSettings) || read.Revision != 1 {
		t.Fatal("sibling settings erased readiness", read)
	}
	// A readiness save does not consume sibling settings revisions and can
	// follow an ordinary edit without requiring its settings_version.
	second := decodeReadiness(t, secureRequest(t, f.handler, f.aliceCookie, "PUT", path, map[string]any{"revision": 1, "preset": "on_play"}, 200, nil).Body.Bytes())
	if second.Revision != 2 || second.Preset != domain.ReadinessOnPlay || second.Customize != nil || second.Target != 0 {
		t.Fatal("preset-only replacement did not clear overrides", second)
	}
	revision, err := f.server.Store.StationReadiness(ctx, f.station.ID)
	if err != nil || revision.SavedBy != f.alice.ListenerID || revision.Origin != "owner" || !revision.SavedAt.Equal(now) || revision.SettingsVersion != before.SettingsVersion+1 {
		t.Fatal("save lost audit metadata", revision, err)
	}
	stale := secureRequest(t, f.handler, f.aliceCookie, "PUT", path, map[string]any{"revision": 1, "preset": "when_listening"}, 409, nil)
	if !strings.Contains(stale.Body.String(), `"error":"settings_changed"`) {
		t.Fatal(stale.Body.String())
	}
}

func TestStationReadinessStagesAndWeeklyTimezone(t *testing.T) {
	f := readinessFixture(t)
	ctx := context.Background()
	path := "/v1/stations/" + f.station.ID + "/readiness"
	policy, err := f.server.Store.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Weekly = &usage.WeeklyLimits{Timezone: "America/Los_Angeles", DefaultStationMicroUSD: 1_000_000, SharedMicroUSD: 1_000_000}
	policy, err = f.server.Store.SaveProductionPolicyAt(ctx, policy, policy.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, days := range []int{2, 3, 4} {
		start := now.AddDate(0, 0, -days).Add(time.Hour)
		recordReadinessSession(t, f, fmt.Sprintf("regular-%d", days), start, start.Add(time.Minute), true)
	}
	// Three starts at 06:00 in the weekly zone, with the latest nearly two
	// days old, raise the quiet-stage target during the 05:00 lead hour.
	read := decodeReadiness(t, secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if read.Stage != domain.ReadinessQuiet || read.Target != 3 || read.UsualTuneInHour == nil || *read.UsualTuneInHour != 6 || read.Timezone != "America/Los_Angeles" {
		t.Fatal("usual-hour projection ignored regulars or timezone", read)
	}
	// A scheduled weekly-zone change remains pending until the charged reset.
	policy.Weekly.Timezone = "Asia/Tokyo"
	policy, err = f.server.Store.SaveProductionPolicyAt(ctx, policy, policy.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	read = decodeReadiness(t, secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if read.Timezone != "America/Los_Angeles" {
		t.Fatal("readiness applied a pending timezone early", read)
	}
	reset := *policy.Weekly.TimezoneEffectiveAt
	f.server.Now = func() time.Time { return reset }
	read = decodeReadiness(t, secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if read.Timezone != "Asia/Tokyo" {
		t.Fatal("readiness did not apply effective weekly timezone", read)
	}
	f.server.Now = func() time.Time { return now }
	recordReadinessSession(t, f, "active-now", now.Add(-time.Minute), now, false)
	read = decodeReadiness(t, secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if read.Stage != domain.ReadinessListeningNow || read.Target != 3 {
		t.Fatal("audible heartbeat did not produce active stage", read)
	}
}

func TestStationReadinessRejectsInvalidAndUnknownFieldsAtomically(t *testing.T) {
	f := invitedFixture(t)
	path := "/v1/stations/" + f.station.ID + "/readiness"
	for _, body := range []map[string]any{
		{"preset": "always_ready"},
		{"revision": 0},
		{"revision": 0, "preset": "unknown"},
		{"revision": 0, "preset": "on_play", "extra": true},
		{"revision": 0, "preset": "on_play", "customize": map[string]any{"extra": true}},
		{"revision": 0, "preset": "when_listening", "customize": map[string]any{"stories_kept_ready": 6}},
		{"revision": 0, "preset": "when_listening", "customize": map[string]any{"stories_kept_ready": 0}},
		{"revision": 0, "preset": "when_listening", "customize": map[string]any{"keep_ready_hours": 25}},
		{"revision": 0, "preset": "when_listening", "customize": map[string]any{"keep_one_ready_days": 2}},
		{"revision": 0, "preset": "when_listening", "customize": map[string]any{"update_when": "always"}},
		{"revision": 0, "preset": "when_listening", "customize": map[string]any{"ahead_share": 1.01}},
		{"revision": 0, "preset": "when_listening", "customize": map[string]any{"ahead_share": -0.1}},
	} {
		secureRequest(t, f.handler, f.aliceCookie, "PUT", path, body, 400, nil)
	}
	secureRequest(t, f.handler, f.aliceCookie, "PUT", path, map[string]any{"revision": -1, "preset": "on_play"}, 409, nil)
	read, err := f.server.Store.StationReadiness(context.Background(), f.station.ID)
	if err != nil || read.Revision != 0 {
		t.Fatal("rejected payload wrote readiness", read, err)
	}
}

func TestStationReadinessMirrorsProducerBriefAccess(t *testing.T) {
	f := invitedFixture(t)
	path := "/v1/stations/" + f.station.ID + "/readiness"
	body := map[string]any{"revision": 0, "preset": "always_ready"}
	spoof := map[string]string{"X-FinalFM-Admin": "true", "X-FinalFM-Listener": f.alice.ListenerID}
	for _, method := range []string{"GET", "PUT"} {
		var requestBody any
		if method == "PUT" {
			requestBody = body
		}
		secureRequest(t, f.handler, nil, method, path, requestBody, 401, spoof)
		secureRequest(t, f.handler, f.bobCookie, method, path, requestBody, 404, spoof)
		secureRequest(t, f.handler, f.aliceCookie, method, "/v1/stations/missing/readiness", requestBody, 404, nil)
	}
	admin, err := f.server.Auth.CreateAccount(context.Background(), "readiness-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := loginCookie(t, f.server, f.handler, admin)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+f.station.ID, map[string]any{"settings_version": f.station.SettingsVersion, "visibility": "community"}, 200, nil)
	for _, cookie := range []*http.Cookie{f.bobCookie, adminCookie} {
		secureRequest(t, f.handler, cookie, "GET", path, nil, 403, nil)
		secureRequest(t, f.handler, cookie, "PUT", path, body, 403, nil)
	}
	secureRequest(t, f.handler, f.aliceCookie, "PUT", path, body, 200, nil)
	for _, method := range []string{"GET", "PUT"} {
		var requestBody any
		if method == "PUT" {
			requestBody = body
		}
		secureRequest(t, f.handler, f.aliceCookie, method, "/v1/stations/ai-tech/readiness", requestBody, 403, nil)
		secureRequest(t, f.handler, adminCookie, method, "/v1/stations/ai-tech/readiness", requestBody, 200, nil)
	}
	read, err := f.server.Store.StationReadiness(context.Background(), "ai-tech")
	if err != nil || read.SavedBy != admin.ListenerID {
		t.Fatal("system station audit actor is not its administrator", read, err)
	}
	// Owners retain private reads after plan expiry; saving follows existing
	// creator capability checks, with no preset-specific plan restrictions.
	owner, cookie := planAccount(t, f, "readiness-free", plans.Free)
	station, _, _ := savedPlanStation(t, f, owner)
	freePath := "/v1/stations/" + station.ID + "/readiness"
	secureRequest(t, f.handler, cookie, "GET", freePath, nil, 200, nil)
	w := secureRequest(t, f.handler, cookie, "PUT", freePath, body, 403, nil)
	requirePlanResponse(t, w.Body.Bytes(), plans.CreateStations)
	for _, origin := range []string{"", "https://attacker.example", "null"} {
		secureRequest(t, f.handler, f.aliceCookie, "PUT", path, body, 403, map[string]string{"Origin": origin})
	}
}
