package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/insights"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func playBody(segment, station string) map[string]any {
	return map[string]any{"play_id": "play-1", "session_id": "run-1", "station_id": station, "segment_id": segment, "timezone": "Europe/London", "client": "desktop_browser"}
}

func telemetryPost(t *testing.T, handler http.Handler, path string, body any, peer, origin string, want int) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, secureOrigin+path, bytes.NewReader(data))
	r.Header.Set("Content-Type", "application/json")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	r.RemoteAddr = peer + ":1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("POST %s got %d, want %d: %s", path, w.Code, want, w.Body.String())
	}
	return w
}

func TestPlayEndpointRegistersWithoutHeartbeatAndRejectsChangedIdentity(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	show := importedShow(t, s, h)
	segment := show.Items[0].SegmentID
	coverage, err := s.Store.StationCoverage(context.Background(), "ai-tech", segment)
	if err != nil {
		t.Fatal(err)
	}
	body := playBody(segment, "ai-tech")
	body["publication_id"], body["control"], body["player_style"], body["lighter_visuals"], body["first_audio_ms"] = coverage.PublicationID, "screen", "disc", true, 250
	body["end"] = map[string]any{"reason": "completed", "position_ms": 60000, "duration_ms": 60000, "audible_ms": 58000, "covered_mask": (1 << 20) - 1}
	path := "/v1/listeners/alice/plays"
	request(t, h, "POST", path, body, 200)
	request(t, h, "POST", path, body, 200)
	body["session_id"] = "different-run"
	w := request(t, h, "POST", path, body, 409)
	if !strings.Contains(w.Body.String(), `"error":"play_changed"`) {
		t.Fatal("identity conflict lacked stable error", w.Body.String())
	}
	body["session_id"] = "run-1"
	body["publication_id"] = "not-the-publication"
	request(t, h, "POST", path, body, 404)
	body["publication_id"] = coverage.PublicationID
	for key, value := range map[string]any{"play_id": strings.Repeat("p", 65), "session_id": "invalid!", "timezone": "Local", "client": "laptop", "control": "voice", "player_style": "retired", "first_audio_ms": insights.PlayClockMaxMS + 1} {
		original := body[key]
		body[key] = value
		request(t, h, "POST", path, body, 400)
		body[key] = original
	}
	body["unknown"] = true
	request(t, h, "POST", path, body, 400)
	delete(body, "unknown")
	actorRequest(t, h, "bob", "POST", path, body, 403)
	body["station_id"] = "missing"
	request(t, h, "POST", path, body, 404)
	// New endpoints never extend the existing heartbeat decoder.
	request(t, h, "POST", "/v1/listeners/alice/sessions/run-1", map[string]any{"listened_ms": 0, "segments": []any{}, "play_id": "play-1"}, 400)
}

func TestPlayAndClientErrorEndpointsUseInvitedIdentityAndStationAudience(t *testing.T) {
	f := invitedFixture(t)
	body := playBody(f.segment.ID, f.station.ID)
	alicePath, bobPath := "/v1/listeners/"+f.alice.ListenerID, "/v1/listeners/"+f.bob.ListenerID
	secureRequest(t, f.handler, nil, "POST", alicePath+"/plays", body, 401, nil)
	secureRequest(t, f.handler, f.bobCookie, "POST", alicePath+"/plays", body, 403, nil)
	secureRequest(t, f.handler, f.bobCookie, "POST", bobPath+"/plays", body, 404, map[string]string{"X-FinalFM-Listener": f.alice.ListenerID, "X-FinalFM-Admin": "true"})
	secureRequest(t, f.handler, f.aliceCookie, "POST", alicePath+"/plays", body, 200, nil)
	body["segment_id"] = "unpublished-segment"
	secureRequest(t, f.handler, f.aliceCookie, "POST", alicePath+"/plays", body, 404, nil)
	body["segment_id"], body["device_id"] = f.segment.ID, "anonymous-device"
	secureRequest(t, f.handler, nil, "POST", "/v1/public/plays", body, 404, nil)
	errors := map[string]any{"errors": []map[string]string{{"kind": "media_error", "build": "abc123", "station_id": f.station.ID}}}
	secureRequest(t, f.handler, f.bobCookie, "POST", alicePath+"/client-errors", errors, 403, nil)
	secureRequest(t, f.handler, f.bobCookie, "POST", bobPath+"/client-errors", errors, 404, nil)
	secureRequest(t, f.handler, f.aliceCookie, "POST", alicePath+"/client-errors", errors, 200, nil)
	errors["device_id"] = "anonymous-device"
	secureRequest(t, f.handler, nil, "POST", "/v1/public/client-errors", errors, 404, nil)
}

func TestPublicPlayEndpointLimitsDeviceAndPeerAndExpires(t *testing.T) {
	for _, limitBy := range []string{"device", "peer"} {
		t.Run(limitBy, func(t *testing.T) {
			s, segment, speech := publicFixture(t)
			h := s.Handler()
			before := speech.calls.Load()
			maximum := insights.PublicPlaysPerMinute
			if limitBy == "peer" {
				maximum = insights.PublicTelemetryPerPeerPerMinute
			}
			for i := 0; i <= maximum; i++ {
				body := playBody(segment.ID, "ai-tech")
				body["play_id"] = fmt.Sprintf("play-%d", i)
				body["device_id"] = "one-device"
				peer := "192.0.2.1"
				if limitBy == "device" {
					peer = fmt.Sprintf("192.0.2.%d", i+1)
				} else {
					body["device_id"] = fmt.Sprintf("device-%d", i)
				}
				want := 200
				if i == maximum {
					want = 429
				}
				telemetryPost(t, h, "/v1/public/plays", body, peer, secureOrigin, want)
			}
			s.Now = func() time.Time { return now.Add(time.Minute) }
			body := playBody(segment.ID, "ai-tech")
			body["device_id"] = "one-device"
			telemetryPost(t, h, "/v1/public/plays", body, "192.0.2.1", secureOrigin, 200)
			if speech.calls.Load() != before {
				t.Fatal("telemetry requested speech")
			}
		})
	}
}

func clientErrorBatch(n int) []store.ClientError {
	items := make([]store.ClientError, n)
	for i := range items {
		items[i] = store.ClientError{Kind: "js_error", Build: "r1", Name: "TypeError"}
	}
	return items
}

func TestClientErrorEndpointsRejectMessageAtomically(t *testing.T) {
	for _, endpoint := range []string{"listener", "public"} {
		t.Run(endpoint, func(t *testing.T) {
			s, _, _ := publicFixture(t)
			path := "/v1/listeners/alice/client-errors"
			body := map[string]any{"errors": []map[string]string{
				{"kind": "js_error", "build": "r1"},
				{"kind": "js_error", "build": "r1", "message": "private diagnostic"},
			}}
			if endpoint == "public" {
				path, body["device_id"] = "/v1/public/client-errors", "message-device"
			}
			var cookie *http.Cookie
			if endpoint == "listener" {
				account, err := s.Auth.CreateAccount(context.Background(), "error-listener", "listener", "")
				if err != nil {
					t.Fatal(err)
				}
				path = "/v1/listeners/" + account.ListenerID + "/client-errors"
				cookie = loginCookie(t, s, s.Handler(), account)
			}
			w := secureRequest(t, s.Handler(), cookie, "POST", path, body, http.StatusBadRequest, nil)
			if !strings.Contains(w.Body.String(), `"error":"invalid_json"`) {
				t.Fatal("message bypassed strict decoding", w.Body.String())
			}
			q := insights.Query{From: now, To: now.Add(time.Minute), Cohort: "all"}
			metrics, err := s.Store.InsightMetrics(context.Background(), []string{"client_errors"}, q, false, q.To)
			if err != nil || metrics[0].Count != 0 {
				t.Fatal("rejected batch wrote errors", metrics, err)
			}
		})
	}
}

func TestClientErrorEndpointsStoreStructuredDiagnostics(t *testing.T) {
	for _, endpoint := range []string{"listener", "public"} {
		t.Run(endpoint, func(t *testing.T) {
			s, _, speech := publicFixture(t)
			before := speech.calls.Load()
			h := s.Handler()
			path := "/v1/public/client-errors"
			body := map[string]any{"errors": []map[string]string{
				{"kind": "js_error", "name": "TypeError", "code": "play_failed", "build": "r1", "frame": "index-ZX0OnBQj.js:12:3", "route": "/stations/:stationId"},
				{"kind": "media_error", "name": "MediaError", "code": "3", "build": "r1", "frame": "index-ZX0OnBQj.js:12:3"},
			}}
			var cookie *http.Cookie
			if endpoint == "public" {
				body["device_id"] = "structured-device"
			} else {
				account, err := s.Auth.CreateAccount(context.Background(), "structured-listener", "listener", "")
				if err != nil {
					t.Fatal(err)
				}
				path = "/v1/listeners/" + account.ListenerID + "/client-errors"
				cookie = loginCookie(t, s, h, account)
			}
			w := secureRequest(t, h, cookie, "POST", path, body, http.StatusOK, nil)
			var result struct{ Accepted, Dropped int }
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Accepted != 2 || result.Dropped != 0 {
				t.Fatal("structured admission", result, err)
			}
			q := insights.Query{From: now, To: now.Add(time.Minute), Cohort: "all"}
			page, err := s.Store.InsightRecords(context.Background(), "client_errors", q, "", "", "", 100)
			if err != nil || len(page.Records) != 2 {
				t.Fatal("structured records", page, err)
			}
			for _, record := range page.Records {
				wantCode, wantFingerprint := "play_failed", "506f80c1c777dfe5"
				if record.Kind == "media_error" {
					wantCode, wantFingerprint = "3", "6a81866749265a80"
				}
				if record.Code != wantCode || record.Fingerprint != wantFingerprint || record.Frame != "index-ZX0OnBQj.js:12:3" || record.Name != "TypeError" && record.Name != "MediaError" {
					t.Fatal("structured fields changed", record)
				}
			}
			if speech.calls.Load() != before {
				t.Fatal("telemetry called speech")
			}
		})
	}
}

func publicErrorAdmission(t *testing.T, h http.Handler, device, peer string, n, accepted int) {
	t.Helper()
	body := map[string]any{"device_id": device, "errors": clientErrorBatch(n)}
	w := telemetryPost(t, h, "/v1/public/client-errors", body, peer, secureOrigin, http.StatusOK)
	var result struct{ Accepted, Dropped int }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Accepted != accepted || result.Dropped != n-accepted {
		t.Fatalf("device %s: got %+v (%v), want accepted=%d dropped=%d", device, result, err, accepted, n-accepted)
	}
}

// Astra's reproduction stored 1,280 errors from 64 devices at one peer/instant.
func TestPublicTelemetryCapsRotatingDevicesAtPeerQuota(t *testing.T) {
	s, _, _ := publicFixture(t)
	h := s.Handler()
	for i := range 64 {
		accepted := min(insights.ClientErrorsPerRequest, max(0, insights.PublicTelemetryPerPeerPerMinute-i*insights.ClientErrorsPerRequest))
		publicErrorAdmission(t, h, fmt.Sprintf("rotating-%d", i), "192.0.2.1", insights.ClientErrorsPerRequest, accepted)
	}
	q := insights.Query{From: now, To: now.Add(time.Minute), Cohort: "all"}
	metrics, err := s.Store.InsightMetrics(context.Background(), []string{"client_errors"}, q, false, q.To)
	if err != nil {
		t.Fatal(err)
	}
	if got := metrics[0].Count; got != insights.PublicTelemetryPerPeerPerMinute {
		t.Fatalf("rotation stored %d errors, want %d", got, insights.PublicTelemetryPerPeerPerMinute)
	}
	publicErrorAdmission(t, h, "another-peer", "192.0.2.2", 1, 1)
	s.Now = func() time.Time { return now.Add(time.Minute) }
	publicErrorAdmission(t, h, "after-expiry", "192.0.2.1", 1, 1)
}

func TestPublicTelemetrySharesPeerQuotaAcrossPlaysAndErrorItems(t *testing.T) {
	for _, first := range []string{"errors", "plays"} {
		t.Run(first, func(t *testing.T) {
			s, segment, _ := publicFixture(t)
			h := s.Handler()
			peer := "192.0.2.1"
			play := func(i, want int) {
				body := playBody(segment.ID, "ai-tech")
				body["device_id"], body["play_id"] = fmt.Sprintf("device-%d", i), fmt.Sprintf("play-%d", i)
				w := telemetryPost(t, h, "/v1/public/plays", body, peer, secureOrigin, want)
				if want == http.StatusTooManyRequests && w.Header().Get("Retry-After") != "60" {
					t.Fatal("missing retry window", w.Header())
				}
			}
			if first == "errors" {
				remaining := insights.PublicTelemetryPerPeerPerMinute - 1
				for i := 0; remaining > 0; i++ {
					n := min(remaining, insights.ClientErrorsPerRequest)
					publicErrorAdmission(t, h, fmt.Sprintf("error-device-%d", i), peer, n, n)
					remaining -= n
				}
				play(0, http.StatusOK)
				publicErrorAdmission(t, h, "new-error-device", peer, 1, 0)
			} else {
				for i := range insights.PublicTelemetryPerPeerPerMinute - 1 {
					play(i, http.StatusOK)
				}
				publicErrorAdmission(t, h, "new-error-device", peer, insights.ClientErrorsPerRequest, 1)
			}
			play(insights.PublicTelemetryPerPeerPerMinute, http.StatusTooManyRequests)
		})
	}
}

func TestFullTelemetryKeyBudgetPreservesExistingKeysAndSignInLimits(t *testing.T) {
	s, segment, _ := publicFixture(t)
	h := s.Handler()
	const peer = "192.0.2.1"
	for range 11 {
		if err := s.Auth.AllowAttempt("sign-in", peer, "existing@example.test"); err != nil {
			t.Fatal(err)
		}
	}
	body := playBody(segment.ID, "ai-tech")
	body["device_id"] = "existing-play-device"
	telemetryPost(t, h, "/v1/public/plays", body, peer, secureOrigin, http.StatusOK)
	publicErrorAdmission(t, h, "existing-error-device", peer, 1, 1)
	publicErrorAdmission(t, h, "filler-device", peer, 1, 1)
	// One shared peer plus three device keys; each fresh pair adds two keys.
	for i := range (insights.TelemetryLimitKeysMax - 4) / 2 {
		publicErrorAdmission(t, h, fmt.Sprintf("filler-%d", i), fmt.Sprintf("198.51.%d.%d", i/256, i%256), 1, 1)
	}
	publicErrorAdmission(t, h, "new-device", "203.0.113.1", 1, 0)
	publicErrorAdmission(t, h, "new-device", peer, 1, 0)
	publicErrorAdmission(t, h, "existing-error-device", peer, 1, 1)
	telemetryPost(t, h, "/v1/public/plays", body, "203.0.113.2", secureOrigin, http.StatusTooManyRequests)
	body["device_id"] = "new-play-device"
	telemetryPost(t, h, "/v1/public/plays", body, peer, secureOrigin, http.StatusTooManyRequests)
	body["device_id"] = "existing-play-device"
	telemetryPost(t, h, "/v1/public/plays", body, peer, secureOrigin, http.StatusOK)
	if err := s.Auth.AllowAttempt("sign-in", peer, "existing@example.test"); err != nil {
		t.Fatal("telemetry blocked an existing sign-in key", err)
	}
	if err := s.Auth.AllowAttempt("sign-in", peer, "existing@example.test"); !errors.Is(err, auth.ErrRateLimited) {
		t.Fatal("telemetry changed an existing sign-in quota", err)
	}
	if err := s.Auth.AllowAttempt("sign-in", "203.0.113.3", "new@example.test"); err != nil {
		t.Fatal("telemetry blocked a new sign-in key", err)
	}
}

func TestPublicTelemetryChargesPeerBeforeRejectedDeviceAdmission(t *testing.T) {
	for _, endpoint := range []string{"plays", "errors"} {
		t.Run(endpoint, func(t *testing.T) {
			s, segment, _ := publicFixture(t)
			h := s.Handler()
			const peer = "192.0.2.1"
			body := playBody(segment.ID, "ai-tech")
			body["device_id"] = "limited-device"
			if endpoint == "plays" {
				for i := range insights.PublicTelemetryPerPeerPerMinute {
					want := http.StatusOK
					if i >= insights.PublicPlaysPerMinute {
						want = http.StatusTooManyRequests
					}
					telemetryPost(t, h, "/v1/public/plays", body, peer, secureOrigin, want)
				}
			} else {
				for sent := 0; sent < insights.PublicTelemetryPerPeerPerMinute; sent += insights.ClientErrorsPerRequest {
					accepted := min(insights.ClientErrorsPerRequest, max(0, insights.ClientErrorsPerMinute-sent))
					publicErrorAdmission(t, h, "limited-device", peer, insights.ClientErrorsPerRequest, accepted)
				}
			}
			body["device_id"] = "fresh-device"
			telemetryPost(t, h, "/v1/public/plays", body, peer, secureOrigin, http.StatusTooManyRequests)
			publicErrorAdmission(t, h, "fresh-device", peer, 1, 0)
		})
	}
}

func TestClientErrorEndpointDropsExcessItemsWithoutFailure(t *testing.T) {
	for _, guest := range []bool{false, true} {
		t.Run(fmt.Sprintf("guest=%v", guest), func(t *testing.T) {
			s, h := setup(t, providers.DisabledSpeech{})
			path := "/v1/listeners/alice/client-errors"
			body := map[string]any{}
			if guest {
				path, body["device_id"] = "/v1/public/client-errors", "anonymous-device"
			}
			for _, expected := range []struct{ input, accepted, dropped int }{{20, 20, 0}, {20, 10, 10}, {1, 0, 1}} {
				items := make([]store.ClientError, expected.input)
				for i := range items {
					items[i] = store.ClientError{Kind: "js_error", Build: "r1", Name: "TypeError"}
				}
				body["errors"] = items
				w := request(t, h, "POST", path, body, 200)
				var result struct{ Accepted, Dropped int }
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Accepted != expected.accepted || result.Dropped != expected.dropped {
					t.Fatalf("wrong item admission: %+v (%v)", result, err)
				}
			}
			s.Now = func() time.Time { return now.Add(time.Minute) }
			w := request(t, h, "POST", path, body, 200)
			if !strings.Contains(w.Body.String(), `"accepted":1`) || !strings.Contains(w.Body.String(), `"dropped":0`) {
				t.Fatal("error admission did not reset", w.Body.String())
			}
		})
	}
}

func TestClientErrorAndPublicTelemetryValidationAndOrigin(t *testing.T) {
	s, segment, _ := publicFixture(t)
	h := s.Handler()
	path := "/v1/public/client-errors"
	body := map[string]any{"device_id": "random-device", "errors": []map[string]string{{"kind": "first_audio_failed", "build": "abcdef", "name": "TypeError", "code": "retry_failed", "client": "phone_browser", "play_id": "play-1", "station_id": "ai-tech", "route": "/stations/{id}"}}}
	w := secureRequest(t, h, nil, "POST", path, body, 200, nil)
	if w.Header().Get("Access-Control-Allow-Origin") != secureOrigin || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("public telemetry lost shared transport policy", w.Header())
	}
	for _, origin := range []string{"", "null", "https://attacker.example"} {
		telemetryPost(t, h, path, body, "192.0.2.100", origin, 403)
		play := playBody(segment.ID, "ai-tech")
		play["device_id"] = "random-device"
		telemetryPost(t, h, "/v1/public/plays", play, "192.0.2.100", origin, 403)
	}
	for _, device := range []string{"", "invalid!", strings.Repeat("a", 65)} {
		body["device_id"] = device
		secureRequest(t, h, nil, "POST", path, body, 400, nil)
	}
	body["device_id"] = "random-device"
	body["errors"] = make([]store.ClientError, insights.ClientErrorsPerRequest+1)
	secureRequest(t, h, nil, "POST", path, body, 400, nil)
	for _, item := range []store.ClientError{{Kind: "unknown", Build: "x"}, {Kind: "media_error"}, {Kind: "media_error", Build: strings.Repeat("a", 41)}, {Kind: "media_error", Build: "x", Client: "laptop"}} {
		body["errors"] = []store.ClientError{item}
		secureRequest(t, h, nil, "POST", path, body, 400, nil)
	}
	body["errors"] = []map[string]any{{"kind": "media_error", "build": "x", "unknown": true}}
	secureRequest(t, h, nil, "POST", path, body, 400, nil)
	// The mutation exceptions stay precise; adjacent paths remain authenticated.
	secureRequest(t, h, nil, "POST", path+"/extra", body, 401, nil)
	secureRequest(t, h, nil, "GET", "/v1/public/plays", nil, 401, nil)
	playWithoutAudio := playBody(segment.ID, "ai-tech")
	playWithoutAudio["device_id"] = "device-without-audio"
	manager := s.Audio
	s.Audio = nil
	secureRequest(t, h, nil, "POST", "/v1/public/plays", playWithoutAudio, 404, nil)
	s.Audio = manager
	channel, err := s.Store.Channel(context.Background(), "ai-tech")
	if err != nil {
		t.Fatal(err)
	}
	channel.OwnerID, channel.Visibility = "someone", "community"
	if _, err := s.Store.SaveChannel(context.Background(), channel, channel.SettingsVersion); err != nil {
		t.Fatal(err)
	}
	play := playBody(segment.ID, "ai-tech")
	play["device_id"] = "other-device"
	secureRequest(t, h, nil, "POST", "/v1/public/plays", play, 404, nil)
}

func TestPlayEndpointAcceptsEndAfterBackwardSeek(t *testing.T) {
	for _, guest := range []bool{false, true} {
		t.Run(fmt.Sprintf("guest_%t", guest), func(t *testing.T) {
			s, segment, speech := publicFixture(t)
			h := s.Handler()
			before := speech.calls.Load()
			var cookie *http.Cookie
			var listener string
			if !guest {
				account, err := s.Auth.CreateAccount(context.Background(), "seek-listener", "listener", "")
				if err != nil {
					t.Fatal(err)
				}
				listener = account.ListenerID
				cookie = loginCookie(t, s, h, account)
			}
			for _, reason := range []string{"completed", "skipped", "paused", "stopped", "station_changed", "error", "unknown"} {
				t.Run(reason, func(t *testing.T) {
					body := playBody(segment.ID, "ai-tech")
					body["play_id"] = "seek-" + reason
					send := func() {
						t.Helper()
						if guest {
							body["device_id"] = "seek-device"
							telemetryPost(t, h, "/v1/public/plays", body, "192.0.2.1", secureOrigin, 200)
						} else {
							secureRequest(t, h, cookie, "POST", "/v1/listeners/"+listener+"/plays", body, 200, nil)
						}
					}
					send()
					body["end"] = map[string]any{"reason": reason, "position_ms": 10000, "duration_ms": 100000, "audible_ms": 50000, "covered_mask": 1023}
					send()
					send() // The stable occurrence accepts an identical retry.
				})
			}
			if speech.calls.Load() != before {
				t.Fatal("play receipts requested speech")
			}
		})
	}
}
