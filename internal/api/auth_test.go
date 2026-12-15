package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

const secureOrigin = "https://finalfm.example"

func secureRequest(t *testing.T, h http.Handler, cookie *http.Cookie, method, path string, body any, status int, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	target := secureOrigin + path
	if cookie == nil && strings.HasPrefix(headers["Origin"], "http://localhost:") {
		target = "http://127.0.0.1:8768" + path
	}
	r := httptest.NewRequest(method, target, bytes.NewReader(data))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && method != http.MethodHead {
		r.Header.Set("Origin", secureOrigin)
	}
	for key, value := range headers {
		r.Header.Set(key, value)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("secure %s %s got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w
}

func loginCookie(t *testing.T, s *api.Server, h http.Handler, account auth.Account) *http.Cookie {
	t.Helper()
	code, _, err := s.Auth.IssueCode(context.Background(), account.AccountID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	w := secureRequest(t, h, nil, "POST", "/v1/auth/exchange", map[string]string{"code": code}, 200, nil)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].Name != auth.CookieName || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatal("sign-in did not set the secure session cookie")
	}
	return cookies[0]
}

type secureFixture struct {
	server                 *api.Server
	handler                http.Handler
	alice, bob             auth.Account
	aliceCookie, bobCookie *http.Cookie
	station                domain.Channel
	show                   domain.Show
	segment                domain.Segment
}

func invitedFixture(t *testing.T) secureFixture {
	t.Helper()
	s, local := setup(t, testSpeech{})
	sources, topics := stationCatalog(t, s)
	service, err := auth.New(s.Store, secureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	service.Now = func() time.Time { return now }
	alice, err := service.CreateAccount(context.Background(), "alice-on-air", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := service.CreateAccount(context.Background(), "bob-listens", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	report := domain.Article{URL: "https://example.com/private-account-fixture", Publisher: sources[0].Name, Title: "A university AI research paper reports measurements", Excerpt: "Immutable published evidence for this fictional research experiment.", PublishedAt: now.Add(-time.Hour)}
	importStationReports(t, s, sources[0], []domain.Article{report})
	station := newStation(t, local, alice.ListenerID, "private", "Alice private station", []string{sources[0].ID}, []string{topics["Research"].ID})
	w := preparedActorRequest(t, s, local, alice.ListenerID, "POST", "/v1/channels/"+station.ID+"/produce", map[string]int{"count": 1}, 200)
	var show domain.Show
	if err := json.Unmarshal(w.Body.Bytes(), &show); err != nil {
		t.Fatal(err)
	}
	segment, err := s.Store.Segment(context.Background(), show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	// An unpublished global update must never become the listener story page.
	report.Excerpt = "UNPUBLISHED-GLOBAL-BODY from later mutable acquisition."
	importStationReports(t, s, sources[0], []domain.Article{report})
	s.Auth = service
	h := s.Handler()
	return secureFixture{server: s, handler: h, alice: alice, bob: bob, aliceCookie: loginCookie(t, s, h, alice), bobCookie: loginCookie(t, s, h, bob), station: station, show: show, segment: segment}
}

func TestInvitedAccountsIgnoreForgedPrototypeIDsAndScopePrivateEvidence(t *testing.T) {
	f := invitedFixture(t)
	spoof := map[string]string{"X-FinalFM-Listener": f.alice.ListenerID, "X-FinalFM-Admin": "true"}
	for _, path := range []string{"/v1/capabilities", "/v1/channels", "/v1/stories", "/v1/sources", "/v1/topics", "/v1/listeners/" + f.alice.ListenerID + "/history"} {
		secureRequest(t, f.handler, nil, "GET", path+"?listener="+f.alice.ListenerID, nil, 401, spoof)
	}
	for _, path := range []string{"/v1/channels/" + f.station.ID, "/v1/shows/" + f.show.ID, "/v1/segments/" + f.segment.ID, "/v1/stories/" + f.segment.StoryID} {
		secureRequest(t, f.handler, f.bobCookie, "GET", path+"?listener="+f.alice.ListenerID, nil, 404, spoof)
	}
	library := secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/stories", nil, 200, spoof)
	if strings.Contains(library.Body.String(), f.segment.Title) || strings.Contains(library.Body.String(), "UNPUBLISHED-GLOBAL-BODY") {
		t.Fatal("private or mutable story data leaked to another account")
	}
	detail := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/stories/"+f.segment.StoryID, nil, 200, nil)
	if !strings.Contains(detail.Body.String(), "Immutable published evidence") || strings.Contains(detail.Body.String(), "UNPUBLISHED-GLOBAL-BODY") {
		t.Fatal("listener story read substituted mutable global evidence")
	}
	channels := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/channels", nil, 200, map[string]string{"X-FinalFM-Listener": f.bob.ListenerID})
	if strings.Contains(channels.Body.String(), f.alice.AccountID) || !strings.Contains(channels.Body.String(), `"category":"my"`) || !strings.Contains(channels.Body.String(), `"can_edit":true`) {
		t.Fatal("station ownership used a forged actor or exposed an account ID")
	}
	for _, path := range []string{"/v1/admin/pipeline", "/v1/admin/reports/" + f.segment.Sources[0].ID, "/v1/usage", "/v1/settings/pricing"} {
		secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 403, spoof)
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/sources/import", map[string]any{}, 403, spoof)
	secureRequest(t, f.handler, f.bobCookie, "PATCH", "/v1/stories/"+f.segment.StoryID+"/editorial", map[string]any{"breaking": true}, 403, spoof)
	for _, path := range []string{"history", "preferences", "insights"} {
		secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/listeners/"+f.alice.ListenerID+"/"+path, nil, 403, spoof)
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/listeners/"+f.alice.ListenerID+"/completed", map[string]string{"segment_id": f.segment.ID}, 403, spoof)
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/listeners/"+f.bob.ListenerID+"/completed", map[string]string{"segment_id": f.segment.ID}, 404, spoof)
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/listeners/"+f.alice.ListenerID+"/completed", map[string]string{"segment_id": f.segment.ID}, 200, nil)
	for _, origin := range []string{"", "https://attacker.example", "null"} {
		secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+f.station.ID, map[string]any{"settings_version": 1, "name": "changed"}, 403, map[string]string{"Origin": origin})
	}
	// Authenticated starter selection keeps connector settings and error bodies private.
	for _, path := range []string{"/v1/sources", "/v1/channels/" + f.station.ID + "/options"} {
		w := secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil)
		if strings.Contains(w.Body.String(), "research.example/feed") || strings.Contains(w.Body.String(), `"url"`) || strings.Contains(w.Body.String(), `"last_attempt"`) {
			t.Fatal("starter catalog exposed raw connector configuration", w.Body.String())
		}
	}
}

func TestInvitedCachedAudioAuditionsAndRevocation(t *testing.T) {
	f := invitedFixture(t)
	path := "/v1/segments/" + f.segment.ID + "/audio"
	secureRequest(t, f.handler, f.aliceCookie, "POST", path, map[string]any{}, 200, nil)
	get := secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil)
	etag := get.Header().Get("ETag")
	for _, input := range []struct {
		method  string
		status  int
		headers map[string]string
	}{
		{"GET", 200, nil}, {"HEAD", 200, nil}, {"GET", 206, map[string]string{"Range": "bytes=0-43"}}, {"GET", 304, map[string]string{"If-None-Match": etag}},
	} {
		w := secureRequest(t, f.handler, f.aliceCookie, input.method, path, nil, input.status, input.headers)
		if cache := w.Header().Get("Cache-Control"); !strings.Contains(cache, "no-cache") || strings.Contains(cache, "immutable") {
			t.Fatal("recording transport bypasses future revocation", cache)
		}
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/shows/"+f.show.ID+"/audio", map[string]any{}, 200, nil)
	spoof := map[string]string{"X-FinalFM-Listener": f.alice.ListenerID, "X-FinalFM-Admin": "true", "If-None-Match": etag}
	for _, method := range []string{"GET", "HEAD"} {
		for _, recording := range []string{path, "/v1/shows/" + f.show.ID + "/audio"} {
			secureRequest(t, f.handler, f.bobCookie, method, recording+"?listener="+f.alice.ListenerID, nil, 404, spoof)
		}
	}
	// The generic audition cache route cannot be used to bypass segment access.
	asset, _ := f.server.Audio.SegmentAsset(f.segment, f.segment.Hosts)
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/voice-auditions/"+asset.Key+"/audio", nil, 404, spoof)
	host := f.station.Hosts[0]
	audition := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+f.station.ID+"/voice-auditions", map[string]any{"hosts": []map[string]string{{"id": host.ID, "voice": host.Voice, "delivery": host.Delivery}}}, 200, nil)
	var result struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(audition.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.aliceCookie, "GET", result.URL, nil, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", result.URL+"?listener="+f.alice.ListenerID, nil, 404, spoof)
	// Explicit owner sharing authorizes another listener to the existing exact WAV.
	ctx := context.Background()
	f.station.Visibility = "community"
	shared, err := f.server.Store.SaveChannel(ctx, f.station, f.station.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil)
	shared.Visibility = "private"
	if _, err := f.server.Store.SaveChannel(ctx, shared, shared.SettingsVersion); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 404, map[string]string{"If-None-Match": etag})
	if err := f.server.Store.RevokeAccount(ctx, f.alice.AccountID, now); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "HEAD"} {
		for _, recording := range []string{path, "/v1/shows/" + f.show.ID + "/audio", result.URL} {
			secureRequest(t, f.handler, f.aliceCookie, method, recording, nil, 401, map[string]string{"If-None-Match": etag, "Range": "bytes=0-43"})
		}
	}
}

func TestInvitedCodeExchangeOriginLogoutAndAnonymousDiscovery(t *testing.T) {
	f := invitedFixture(t)
	for _, path := range []string{"/", "/health", "/v1/auth/session"} {
		w := secureRequest(t, f.handler, nil, "GET", path, nil, 200, nil)
		if strings.Contains(w.Body.String(), f.alice.AccountID) || strings.Contains(w.Body.String(), f.station.Name) {
			t.Fatal("anonymous shell exposed account/station data")
		}
	}
	code, _, _ := f.server.Auth.IssueCode(context.Background(), f.bob.AccountID, time.Minute)
	for _, origin := range []string{"", "https://attacker.example"} {
		secureRequest(t, f.handler, nil, "POST", "/v1/auth/exchange", map[string]string{"code": code}, 403, map[string]string{"Origin": origin})
	}
	secureRequest(t, f.handler, nil, "POST", "/v1/auth/exchange", map[string]string{"code": code}, 200, nil)
	secureRequest(t, f.handler, nil, "POST", "/v1/auth/exchange", map[string]string{"code": code}, 401, nil)
	w := secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/auth/session", nil, 200, nil)
	if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), f.bob.ListenerID) {
		t.Fatal("session discovery lacks authenticated identity/no-store")
	}
	logout := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/auth/logout", map[string]any{}, 200, nil)
	if cookie := logout.Result().Cookies(); len(cookie) != 1 || cookie[0].MaxAge != -1 {
		t.Fatal("logout did not expire the cookie")
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/channels", nil, 401, nil)
}
