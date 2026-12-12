package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/AntSan813/rill/internal/providers"
)

func TestSegmentRatingsSwitchIsTypedRevisionedAndExposedToListeners(t *testing.T) {
	f := invitedFixture(t)
	admin, err := f.server.Auth.CreateAccount(context.Background(), "ratings-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	decodeFeatures := func(raw []byte) bool {
		t.Helper()
		var body struct {
			Features struct {
				SegmentRatings *bool `json:"segment_ratings"`
			} `json:"features"`
		}
		if err := json.Unmarshal(raw, &body); err != nil || body.Features.SegmentRatings == nil {
			t.Fatalf("missing additive feature capability: %s, %v", raw, err)
		}
		return *body.Features.SegmentRatings
	}
	initial := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/capabilities", nil, 200, nil)
	if decodeFeatures(initial.Body.Bytes()) {
		t.Fatal("ratings enabled by default")
	}
	_, local := setup(t, providers.DisabledSpeech{})
	if decodeFeatures(request(t, local, "GET", "/v1/capabilities", nil, 200).Body.Bytes()) {
		t.Fatal("local capabilities default differs")
	}
	for _, invalid := range []any{"true", 1} {
		secureRequest(t, f.handler, cookie, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "segment_ratings": invalid}, 400, nil)
	}
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "segment_ratings": true}, 403, nil)
	saved := decodeDeveloper(t, secureRequest(t, f.handler, cookie, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "segment_ratings": true}, 200, nil))
	if !saved.SegmentRatings || saved.Revision != 2 {
		t.Fatal("typed switch patch lost", saved)
	}
	if !decodeFeatures(secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/capabilities", nil, 200, nil).Body.Bytes()) {
		t.Fatal("ordinary listener did not receive enabled switch")
	}
	secureRequest(t, f.handler, cookie, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "segment_ratings": false}, 409, nil)
	saved = decodeDeveloper(t, secureRequest(t, f.handler, cookie, "PATCH", developerSettingsPath, map[string]any{"revision": 2, "segment_ratings": false}, 200, nil))
	if saved.SegmentRatings || saved.Revision != 3 || decodeFeatures(secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/capabilities", nil, 200, nil).Body.Bytes()) {
		t.Fatal("explicit false did not reach capability", saved)
	}
	history, err := f.server.Store.DeveloperSettingsRevisions(context.Background())
	if err != nil || len(history) != 2 || history[0].SegmentRatings || !history[1].SegmentRatings || history[0].ActorID != admin.AccountID {
		t.Fatal("switch audit did not use settings contract", history, err)
	}
}
