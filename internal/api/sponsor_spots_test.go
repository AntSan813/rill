package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

type sponsorSpeech struct {
	calls   atomic.Int32
	seconds int
	err     error
	text    string
	scope   usage.Operation
}

func (p *sponsorSpeech) Info() providers.Info {
	return providers.Info{Name: "sponsor-local-fixture", Mode: "generated"}
}
func (p *sponsorSpeech) Voices() []providers.Voice {
	return []providers.Voice{{ID: "fixture", Name: "Fictional local voice"}}
}
func (p *sponsorSpeech) Synthesize(ctx context.Context, request providers.SpeechRequest) (providers.Audio, error) {
	p.calls.Add(1)
	p.text, p.scope = request.Text, usage.Scope(ctx)
	return providers.Audio{PCM: make([]byte, p.seconds*24000*2), SampleRate: 24000, Channels: 1}, p.err
}

func sponsorAdmin(t *testing.T, f secureFixture) *http.Cookie {
	t.Helper()
	account, err := f.server.Auth.CreateAccount(context.Background(), "sponsor-operator", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	return loginCookie(t, f.server, f.handler, account)
}

func sponsorRequest() map[string]any {
	return map[string]any{"sponsor": "  Fictional sponsor  ", "script": "A fictional sponsor message for $15.", "voice": "fixture", "starts_at": now.Add(-time.Hour), "ends_at": nil, "daily_cap": 3, "enabled": false}
}

func decodeSponsor(t *testing.T, response *httptest.ResponseRecorder) advertising.SponsorSpot {
	t.Helper()
	var value advertising.SponsorSpot
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil || value.ID == "" {
		t.Fatal("invalid sponsor response", response.Body.String(), err)
	}
	return value
}

func TestSponsorAdminAuthStrictValidationAndEnableGate(t *testing.T) {
	f := invitedFixture(t)
	f.server.Audio.Speech = &sponsorSpeech{seconds: 12}
	admin := sponsorAdmin(t, f)
	base := "/v1/admin/sponsor-spots"
	for _, route := range []struct {
		method, path string
		body         any
	}{
		{"GET", base, nil}, {"POST", base, sponsorRequest()},
		{"PUT", base + "/unknown", sponsorRequest()}, {"POST", base + "/unknown/recording", map[string]int{"revision": 1}},
	} {
		secureRequest(t, f.handler, nil, route.method, route.path, route.body, 401, map[string]string{"X-FinalFM-Admin": "true"})
		secureRequest(t, f.handler, f.aliceCookie, route.method, route.path, route.body, 403, map[string]string{"X-FinalFM-Admin": "true"})
	}
	for name, change := range map[string]func(map[string]any){
		"enabled create": func(b map[string]any) { b["enabled"] = true },
		"unknown field":  func(b map[string]any) { b["unknown"] = true },
		"voice":          func(b map[string]any) { b["voice"] = "missing" },
		"sponsor":        func(b map[string]any) { b["sponsor"] = "" },
		"script":         func(b map[string]any) { b["script"] = strings.Repeat("word ", 81) },
		"zero cap":       func(b map[string]any) { b["daily_cap"] = 0 },
		"large cap":      func(b map[string]any) { b["daily_cap"] = 11 },
		"end":            func(b map[string]any) { b["ends_at"] = now.Add(-2 * time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			body := sponsorRequest()
			change(body)
			secureRequest(t, f.handler, admin, "POST", base, body, 400, nil)
		})
	}
	spot := decodeSponsor(t, secureRequest(t, f.handler, admin, "POST", base, sponsorRequest(), 201, nil))
	if spot.Revision != 1 || spot.Sponsor != "Fictional sponsor" || spot.Enabled || spot.Recording != nil {
		t.Fatal("invalid created spot", spot)
	}
	body := sponsorRequest()
	body["revision"], body["enabled"] = spot.Revision, true
	w := secureRequest(t, f.handler, admin, "PUT", base+"/"+spot.ID, body, 400, nil)
	if !strings.Contains(w.Body.String(), "Record the script before turning this spot on.") {
		t.Fatal("missing recording reason", w.Body.String())
	}
	body["enabled"] = false
	saved := decodeSponsor(t, secureRequest(t, f.handler, admin, "PUT", base+"/"+spot.ID, body, 200, nil))
	if saved.Revision != 2 {
		t.Fatal("save did not advance revision", saved)
	}
	secureRequest(t, f.handler, admin, "PUT", base+"/"+spot.ID, body, 409, nil)
	secureRequest(t, f.handler, admin, "POST", base+"/"+spot.ID+"/recording", map[string]int{"revision": 1}, 409, nil)
}

func TestSponsorRecordingDurationFailuresAndSpeechNormalization(t *testing.T) {
	for _, tc := range []struct {
		name    string
		seconds int
		err     error
		status  int
	}{{"success", 30, nil, 200}, {"long read", 31, nil, 422}, {"provider unavailable", 12, providers.ErrUnavailable, 503}} {
		t.Run(tc.name, func(t *testing.T) {
			speech := &sponsorSpeech{seconds: tc.seconds, err: tc.err}
			s, h := setup(t, speech)
			admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
			spot := decodeSponsor(t, secureRequest(t, h, nil, "POST", "/v1/admin/sponsor-spots", sponsorRequest(), 201, admin))
			w := secureRequest(t, h, nil, "POST", "/v1/admin/sponsor-spots/"+spot.ID+"/recording", map[string]int64{"revision": spot.Revision}, tc.status, admin)
			after, err := s.Store.SponsorSpot(context.Background(), spot.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.status != 200 {
				if domain.JSONHash(after) != domain.JSONHash(spot) {
					t.Fatal("failed read changed spot", after)
				}
				if tc.status == 422 && !strings.Contains(w.Body.String(), "Shorten the script to 30 seconds or less.") {
					t.Fatal(w.Body.String())
				}
				return
			}
			if after.Revision != 2 || !after.CurrentRecording() || after.Recording.DurationSeconds != 30 || speech.calls.Load() != 1 || speech.text != "A fictional sponsor message for fifteen dollars." || speech.scope.Stage != "sponsor_spot" || speech.scope.StationID != "" || speech.scope.ResourceID != spot.ID {
				t.Fatal("recording did not preserve normalized speech and sponsor usage scope", after, speech.text, speech.scope)
			}
			secureRequest(t, h, nil, "POST", "/v1/admin/sponsor-spots/"+spot.ID+"/recording", map[string]int64{"revision": after.Revision}, 200, admin)
			if speech.calls.Load() != 1 {
				t.Fatal("cached recording rendered again")
			}
		})
	}
}

func TestSponsorRecordingRealAdmissionUsesPlatformAndHonorsStopAndCap(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		status     int
	}{{"admitted", "", 200}, {"production stopped", "production_stopped", 409}, {"platform exhausted", "platform_cap", 429}} {
		t.Run(tc.name, func(t *testing.T) {
			f := invitedFixture(t)
			ctx := context.Background()
			var calls atomic.Int32
			policy, _ := controlledFixture(t, f, &calls, tc.code == "production_stopped")
			admin := sponsorAdmin(t, f)
			body := sponsorRequest()
			body["voice"] = "alloy"
			spot := decodeSponsor(t, secureRequest(t, f.handler, admin, "POST", "/v1/admin/sponsor-spots", body, 201, nil))
			if tc.code == "platform_cap" {
				// Exhaust the actual platform pool with one prior admitted attempt.
				operation := usage.WithRequestEstimate(usage.WithProvider(usage.WithScope(ctx, "ai-tech", "prior-recording", "story_audio"), "openai", f.server.Audio.Speech.Info().Model, f.server.Audio.Speech.Info().Namespace, ""), usage.Tokens{Input: 1, Output: 1})
				_, release, err := f.server.Production.BeginAttempt(operation, 1)
				if err != nil {
					t.Fatal(err)
				}
				release()
				report, err := f.server.Store.ProductionReport(ctx)
				if err != nil {
					t.Fatal(err)
				}
				policy.Limits.BudgetMicroUSD = &report.Totals.ChargedMicroUSD
				if _, err := f.server.Store.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
					t.Fatal(err)
				}
			}
			response := secureRequest(t, f.handler, admin, "POST", "/v1/admin/sponsor-spots/"+spot.ID+"/recording", map[string]int64{"revision": spot.Revision}, tc.status, nil)
			after, err := f.server.Store.SponsorSpot(ctx, spot.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.status != 200 {
				if !strings.Contains(response.Body.String(), `"error":"`+tc.code+`"`) || calls.Load() != 0 || domain.JSONHash(after) != domain.JSONHash(spot) {
					t.Fatal("denied sponsor dispatched or mutated the spot", response.Body.String(), calls.Load(), after)
				}
				return
			}
			events, err := f.server.Store.UsageEvents(ctx, now.Add(-time.Hour), "")
			if err != nil || len(events) != 1 || calls.Load() != 1 || !after.CurrentRecording() {
				t.Fatal("admitted sponsor did not render and reserve exactly one attempt", events, calls.Load(), after, err)
			}
			event := events[0]
			if event.StationID != "" || event.ResourceID != spot.ID || event.Stage != "sponsor_spot" || event.Admission == nil || event.Admission.PayerID != "platform" || event.Admission.State != "settled" || event.Admission.ReservedMicroUSD == nil || *event.Admission.ReservedMicroUSD <= 0 {
				t.Fatal("sponsor bypassed platform admission or changed its scope", event)
			}
			if running := f.server.Production.Running(); running.Jobs != 0 || running.Attempts != 0 {
				t.Fatal("sponsor retained admission capacity", running)
			}
		})
	}
}

func TestSponsorOperatorCreateRecordPreviewAndEnable(t *testing.T) {
	f := invitedFixture(t)
	var calls atomic.Int32
	controlledFixture(t, f, &calls, false)
	client := operatorClient(t, f.handler)
	base := "/v1/admin/sponsor-spots"
	body := sponsorRequest()
	body["voice"] = "alloy"
	spot := decodeSponsor(t, operatorRequest(t, client, "POST", base, body, 201))
	spot = decodeSponsor(t, operatorRequest(t, client, "POST", base+"/"+spot.ID+"/recording", map[string]int64{"revision": spot.Revision}, 200))
	if !spot.CurrentRecording() || spot.Enabled || calls.Load() != 1 {
		t.Fatal("operator did not persist exactly one inactive recording", spot, calls.Load())
	}
	path := "/v1/sponsor-spots/" + spot.ID + "/audio?key=" + spot.Recording.AudioKey
	preview := operatorRequest(t, client, "GET", path, nil, 200)
	if preview.Body.Len() == 0 || !strings.HasPrefix(preview.Header().Get("Content-Type"), "audio/") {
		t.Fatal("operator preview did not return audio", preview.Header())
	}
	body["revision"], body["enabled"] = spot.Revision, true
	spot = decodeSponsor(t, operatorRequest(t, client, "PUT", base+"/"+spot.ID, body, 200))
	if !spot.Enabled || !spot.CurrentRecording() || calls.Load() != 1 {
		t.Fatal("operator enable changed the recording or rendered again", spot, calls.Load())
	}
	secureRequest(t, f.handler, nil, "HEAD", path, nil, 200, nil)
	events, err := f.server.Store.UsageEvents(context.Background(), now.Add(-time.Hour), "")
	if err != nil || len(events) != 1 || events[0].Admission == nil || events[0].Admission.PayerID != "platform" || events[0].Admission.State != "settled" {
		t.Fatal("operator recording bypassed platform admission", events, err)
	}
}

func TestSponsorOperatorInactivePreview(t *testing.T) {
	f := invitedFixture(t)
	speech := &sponsorSpeech{seconds: 1}
	f.server.Audio.Speech = speech
	admin := sponsorAdmin(t, f)
	base := "/v1/admin/sponsor-spots"
	spot := decodeSponsor(t, secureRequest(t, f.handler, admin, "POST", base, sponsorRequest(), 201, nil))
	spot = decodeSponsor(t, secureRequest(t, f.handler, admin, "POST", base+"/"+spot.ID+"/recording", map[string]int64{"revision": spot.Revision}, 200, nil))
	path := "/v1/sponsor-spots/" + spot.ID + "/audio?key=" + spot.Recording.AudioKey
	secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 404, map[string]string{"X-FinalFM-Admin": "true"})
	client := operatorClient(t, f.handler)
	operatorRequest(t, client, "GET", path, nil, 200)
	operatorRequest(t, client, "HEAD", path, nil, 200)
	if speech.calls.Load() != 1 {
		t.Fatal("preview called a provider", speech.calls.Load())
	}
}

func TestSponsorNonAdminRecordingRejectedBeforeProviderCall(t *testing.T) {
	f := invitedFixture(t)
	var calls atomic.Int32
	controlledFixture(t, f, &calls, false)
	admin := sponsorAdmin(t, f)
	body := sponsorRequest()
	body["voice"] = "alloy"
	base := "/v1/admin/sponsor-spots"
	spot := decodeSponsor(t, secureRequest(t, f.handler, admin, "POST", base, body, 201, nil))
	path := base + "/" + spot.ID + "/recording"
	spoof := map[string]string{"X-FinalFM-Admin": "true"}
	secureRequest(t, f.handler, nil, "POST", path, map[string]int64{"revision": spot.Revision}, 401, spoof)
	secureRequest(t, f.handler, f.aliceCookie, "POST", path, map[string]int64{"revision": spot.Revision}, 403, spoof)
	after, err := f.server.Store.SponsorSpot(context.Background(), spot.ID)
	if err != nil || calls.Load() != 0 || domain.JSONHash(after) != domain.JSONHash(spot) {
		t.Fatal("denied recording called a provider or changed the spot", calls.Load(), after, err)
	}
	events, err := f.server.Store.UsageEvents(context.Background(), now.Add(-time.Hour), "")
	if err != nil || len(events) != 0 {
		t.Fatal("denied recording reserved provider spend", events, err)
	}
}

func TestSponsorUnchangedHistoricalVoiceCanBeSavedAfterProviderChange(t *testing.T) {
	f := invitedFixture(t)
	f.server.Audio.Speech = &sponsorSpeech{seconds: 1}
	admin := sponsorAdmin(t, f)
	base := "/v1/admin/sponsor-spots"
	body := sponsorRequest()
	spot := decodeSponsor(t, secureRequest(t, f.handler, admin, "POST", base, body, 201, nil))
	spot = decodeSponsor(t, secureRequest(t, f.handler, admin, "POST", base+"/"+spot.ID+"/recording", map[string]int64{"revision": spot.Revision}, 200, nil))
	body["revision"], body["enabled"] = spot.Revision, true
	spot = decodeSponsor(t, secureRequest(t, f.handler, admin, "PUT", base+"/"+spot.ID, body, 200, nil))
	f.server.Audio.Speech = providers.DisabledSpeech{}
	body["revision"], body["enabled"] = spot.Revision, false
	after := decodeSponsor(t, secureRequest(t, f.handler, admin, "PUT", base+"/"+spot.ID, body, 200, nil))
	if after.Enabled || after.Voice != spot.Voice || after.Recording.AudioKey != spot.Recording.AudioKey {
		t.Fatal("disabling changed historical voice or recording", after)
	}
	body["revision"], body["voice"] = after.Revision, "other-unavailable-voice"
	secureRequest(t, f.handler, admin, "PUT", base+"/"+spot.ID, body, 400, nil)
	secureRequest(t, f.handler, admin, "POST", base, sponsorRequest(), 400, nil)
	secureRequest(t, f.handler, admin, "POST", base+"/"+spot.ID+"/recording", map[string]int64{"revision": after.Revision}, 400, nil)
}

func TestSponsorAudioActiveAccessAndHistoricalAdminPreview(t *testing.T) {
	f := invitedFixture(t)
	speech := &sponsorSpeech{seconds: 1}
	f.server.Audio.Speech = speech
	admin := sponsorAdmin(t, f)
	base := "/v1/admin/sponsor-spots"
	spot := decodeSponsor(t, secureRequest(t, f.handler, admin, "POST", base, sponsorRequest(), 201, nil))
	spot = decodeSponsor(t, secureRequest(t, f.handler, admin, "POST", base+"/"+spot.ID+"/recording", map[string]int64{"revision": spot.Revision}, 200, nil))
	path := "/v1/sponsor-spots/" + spot.ID + "/audio?key=" + spot.Recording.AudioKey
	secureRequest(t, f.handler, nil, "GET", path, nil, 404, map[string]string{"X-FinalFM-Admin": "true"})
	secureRequest(t, f.handler, admin, "HEAD", path, nil, 200, nil)
	body := sponsorRequest()
	body["revision"], body["enabled"] = spot.Revision, true
	spot = decodeSponsor(t, secureRequest(t, f.handler, admin, "PUT", base+"/"+spot.ID, body, 200, nil))
	w := secureRequest(t, f.handler, nil, "GET", path, nil, 206, map[string]string{"Range": "bytes=0-31"})
	if w.Header().Get("ETag") == "" || w.Header().Get("Cache-Control") != "private, no-cache, must-revalidate" {
		t.Fatal("missing public audio cache contract", w.Header())
	}
	secureRequest(t, f.handler, nil, "HEAD", path, nil, 200, nil)
	secureRequest(t, f.handler, nil, "GET", path, nil, 304, map[string]string{"If-None-Match": w.Header().Get("ETag")})
	secureRequest(t, f.handler, nil, "GET", "/v1/sponsor-spots/"+spot.ID+"/audio?key=wrong", nil, 404, nil)
	body["revision"], body["enabled"], body["script"] = spot.Revision, false, "A revised fictional sponsor message."
	spot = decodeSponsor(t, secureRequest(t, f.handler, admin, "PUT", base+"/"+spot.ID, body, 200, nil))
	secureRequest(t, f.handler, nil, "HEAD", path, nil, 404, nil)
	spot = decodeSponsor(t, secureRequest(t, f.handler, admin, "POST", base+"/"+spot.ID+"/recording", map[string]int64{"revision": spot.Revision}, 200, nil))
	secureRequest(t, f.handler, admin, "GET", path, nil, 200, nil)
	if speech.calls.Load() != 2 {
		t.Fatal("reads called providers", speech.calls.Load())
	}
}

func TestSponsorPoliciesAndListenerGuestReceipts(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	admin := sponsorAdmin(t, f)
	policy := configuredAdvertising(advertising.CompletedSegments)
	policy.HouseCreativeID = nil
	decodeAdvertising(t, secureRequest(t, f.handler, admin, "PUT", "/v1/admin/settings/advertising", advertisingUpdate(1, policy), 200, nil))
	var active advertising.SponsorSpot
	for _, status := range []string{"active", "scheduled", "ended", "off", "needs-recording"} {
		spot := advertising.SponsorSpot{Sponsor: "Fictional " + status, Script: "A fictional local sponsor script.", Voice: "fixture", StartsAt: now.Add(-time.Hour)}
		if status == "scheduled" {
			spot.StartsAt = now.Add(time.Hour)
		}
		if status == "ended" {
			end := now
			spot.EndsAt = &end
		}
		spot, err := f.server.Store.CreateSponsorSpot(ctx, spot, now)
		if err != nil {
			t.Fatal(err)
		}
		if status == "needs-recording" {
			continue
		}
		spot, err = f.server.Store.SaveSponsorRecording(ctx, spot.ID, spot.Revision, advertising.SponsorRecording{AudioKey: domain.Hash(status), DurationSeconds: 12, Fingerprint: spot.Fingerprint(), RecordedAt: now}, now)
		if err != nil {
			t.Fatal(err)
		}
		spot.Enabled = status != "off"
		spot, err = f.server.Store.SaveSponsorSpot(ctx, spot, spot.Revision, now)
		if err != nil {
			t.Fatal(err)
		}
		if status == "active" {
			active = spot
		}
	}
	account, cookie := planAccount(t, f, "sponsor-free", plans.Free)
	for _, route := range []string{"/v1/public/ad-policy", "/v1/listeners/" + account.ListenerID + "/ad-policy"} {
		value := decodeListenerPolicy(t, secureRequest(t, f.handler, cookie, "GET", route, nil, 200, nil))
		if len(value.SponsorSpots) != 1 || value.SponsorSpots[0].ID != active.ID || !strings.Contains(value.SponsorSpots[0].AudioURL, active.Recording.AudioKey) {
			t.Fatal("policy exposed unavailable inventory", value)
		}
	}
	guest := decodeListenerPolicy(t, secureRequest(t, f.handler, nil, "GET", "/v1/public/ad-policy", nil, 200, nil))
	if len(guest.SponsorSpots) != 1 {
		t.Fatal("guest did not receive Free sponsor inventory", guest)
	}
	studio, studioCookie := planAccount(t, f, "sponsor-studio", plans.Studio)
	for _, route := range []string{"/v1/public/ad-policy", "/v1/listeners/" + studio.ListenerID + "/ad-policy"} {
		w := secureRequest(t, f.handler, studioCookie, "GET", route, nil, 200, nil)
		if value := decodeListenerPolicy(t, w); len(value.SponsorSpots) != 0 || !strings.Contains(w.Body.String(), `"sponsor_spots":[]`) {
			t.Fatal("Studio acquired spots", value)
		}
	}
	body := map[string]any{"play_id": "sponsor-play", "spot_id": active.ID, "audio_key": active.Recording.AudioKey, "heard_ms": 0, "completed": false}
	listenerRoute := "/v1/listeners/" + account.ListenerID + "/sponsor-plays"
	secureRequest(t, f.handler, nil, "POST", listenerRoute, body, 401, nil)
	secureRequest(t, f.handler, f.aliceCookie, "POST", listenerRoute, body, 403, nil)
	secureRequest(t, f.handler, cookie, "POST", listenerRoute, body, 200, nil)
	body["heard_ms"], body["completed"] = 12000, true
	secureRequest(t, f.handler, cookie, "POST", listenerRoute, body, 200, nil)
	body["audio_key"] = "another-key"
	secureRequest(t, f.handler, cookie, "POST", listenerRoute, body, 409, nil)
	body["play_id"], body["audio_key"] = "unknown-key-play", "another-key"
	secureRequest(t, f.handler, cookie, "POST", listenerRoute, body, 404, nil)
	body["play_id"], body["audio_key"], body["device_id"] = "guest-sponsor-play", active.Recording.AudioKey, "fictional-device"
	secureRequest(t, f.handler, nil, "POST", "/v1/public/sponsor-plays", body, 200, nil)
	list := secureRequest(t, f.handler, admin, "GET", "/v1/admin/sponsor-spots", nil, 200, nil)
	if !strings.Contains(list.Body.String(), `"plays":2,"completed":2,"listeners":2,"plays_7d":2,"completed_7d":2`) || !strings.Contains(list.Body.String(), `"max_script_words":80`) {
		t.Fatal("admin report or shared limits missing", list.Body.String())
	}
	body["heard_ms"] = -1
	secureRequest(t, f.handler, nil, "POST", "/v1/public/sponsor-plays", body, 400, nil)
	body["heard_ms"], body["device_id"] = 1, "bad device"
	secureRequest(t, f.handler, nil, "POST", "/v1/public/sponsor-plays", body, 400, nil)
	policy.Enabled = false
	decodeAdvertising(t, secureRequest(t, f.handler, admin, "PUT", "/v1/admin/settings/advertising", advertisingUpdate(2, policy), 200, nil))
	for _, route := range []string{"/v1/public/ad-policy", "/v1/listeners/" + account.ListenerID + "/ad-policy"} {
		w := secureRequest(t, f.handler, cookie, "GET", route, nil, 200, nil)
		if !strings.Contains(w.Body.String(), `"sponsor_spots":[]`) {
			t.Fatal("disabled policy retained spots", w.Body.String())
		}
	}
}
