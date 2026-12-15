package api_test

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"os"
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

type publicStationView struct {
	ID            string `json:"id"`
	RecordedCount int    `json:"recorded_count"`
}

type publicSegmentView struct {
	ID              string    `json:"id"`
	StoryID         string    `json:"story_id"`
	Title           string    `json:"title"`
	Summary         string    `json:"summary"`
	AudioURL        string    `json:"audio_url"`
	DurationSeconds float64   `json:"duration_seconds"`
	PublishedAt     time.Time `json:"published_at"`
	Transcript      []struct {
		Speaker string `json:"speaker"`
		Text    string `json:"text"`
	} `json:"transcript"`
	Sources []struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	} `json:"sources"`
}

func publicFixture(t *testing.T) (*api.Server, domain.Segment, *segueSpeech) {
	t.Helper()
	speech := &segueSpeech{}
	s, local := setup(t, speech)
	show := importedShow(t, s, local)
	segment, err := s.Store.Segment(context.Background(), show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Audio.RenderSegment(context.Background(), segment, segment.Hosts); err != nil {
		t.Fatal(err)
	}
	service, err := auth.New(s.Store, secureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	service.Now = func() time.Time { return now }
	s.Auth, s.Producer.Text = service, unusedMeteredText{}
	return s, segment, speech
}

func publicDetail(t *testing.T, h http.Handler, station string) ([]publicSegmentView, string) {
	t.Helper()
	w := secureRequest(t, h, nil, "GET", "/v1/public/stations/"+station, nil, 200, nil)
	var result struct {
		Station  publicStationView   `json:"station"`
		Segments []publicSegmentView `json:"segments"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Station.ID != station || result.Station.RecordedCount != len(result.Segments) {
		t.Fatal("invalid public recording count", w.Body.String())
	}
	return result.Segments, w.Body.String()
}

func TestPublicListeningReadsOnlyCachedImmutablePublications(t *testing.T) {
	s, segment, speech := publicFixture(t)
	h := s.Handler()
	before := speech.calls.Load()
	values, raw := publicDetail(t, h, "ai-tech")
	if len(values) != 1 || values[0].ID != segment.ID || values[0].Title != segment.Title || len(values[0].Transcript) != len(segment.Turns) || values[0].Transcript[0].Text != segment.Turns[0].Text || values[0].Transcript[0].Speaker != segment.Hosts[0].Name || values[0].DurationSeconds <= 0 || values[0].PublishedAt.IsZero() || len(values[0].Sources) == 0 {
		t.Fatal("public view lost its immutable script, evidence, cast or recording", raw)
	}
	if segment.StoryID == "" || values[0].StoryID != segment.StoryID {
		t.Fatal("public station detail lost the published segment's story identity", raw)
	}
	for _, field := range []string{"owner_id", "source_ids", "topic_ids", "acquisition_scope", "personality", "delivery", "evidence_fingerprint", "namespace"} {
		if strings.Contains(raw, `"`+field+`"`) {
			t.Fatalf("public projection exposed %s: %s", field, raw)
		}
	}
	list := secureRequest(t, h, nil, "GET", "/v1/public/stations", nil, 200, nil)
	if !strings.Contains(list.Body.String(), `"id":"ai-tech"`) {
		t.Fatal("public cached station missing", list.Body.String())
	}
	single := secureRequest(t, h, nil, "GET", "/v1/public/stations/ai-tech/segments/"+segment.ID, nil, 200, nil)
	var singleValue struct {
		Segment publicSegmentView `json:"segment"`
	}
	if err := json.Unmarshal(single.Body.Bytes(), &singleValue); err != nil {
		t.Fatal(err)
	}
	if singleValue.Segment.ID != segment.ID || singleValue.Segment.StoryID != segment.StoryID {
		t.Fatal("public segment lost its published story identity", single.Body.String())
	}
	for _, method := range []string{"GET", "HEAD"} {
		w := secureRequest(t, h, nil, method, values[0].AudioURL, nil, 200, nil)
		if w.Header().Get("Cache-Control") != "private, no-cache, must-revalidate" || w.Header().Get("ETag") == "" {
			t.Fatal("public audio can bypass access revocation", w.Header())
		}
		if method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal("HEAD returned audio bytes")
		}
	}
	w := secureRequest(t, h, nil, "GET", values[0].AudioURL, nil, 206, map[string]string{"Range": "bytes=0-15"})
	if w.Body.Len() != 16 || !strings.HasPrefix(w.Header().Get("Content-Range"), "bytes 0-15/") {
		t.Fatal("public recording lost native ranges", w.Header(), w.Body.Len())
	}
	secureRequest(t, h, nil, "GET", values[0].AudioURL, nil, 304, map[string]string{"If-None-Match": w.Header().Get("ETag")})
	secureRequest(t, h, nil, "GET", "/v1/public/stations/ai-tech/segments/"+segment.ID+"/audio?key=000000000000000000000000", nil, 404, nil)
	secureRequest(t, h, nil, "POST", "/v1/public/stations/ai-tech/segments/"+segment.ID+"/audio", map[string]any{}, 401, nil)
	secureRequest(t, h, nil, "GET", "/v1/segments/"+segment.ID+"/audio", nil, 401, nil)
	if speech.calls.Load() != before {
		t.Fatal("public browse or playback requested speech")
	}
	channel, err := s.Store.Channel(context.Background(), "ai-tech")
	if err != nil {
		t.Fatal(err)
	}
	channel.OwnerID, channel.Visibility = "someone", "community"
	if _, err := s.Store.SaveChannel(context.Background(), channel, channel.SettingsVersion); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "HEAD"} {
		secureRequest(t, h, nil, method, values[0].AudioURL, nil, 404, map[string]string{"If-None-Match": w.Header().Get("ETag"), "X-FinalFM-Admin": "true", "X-FinalFM-Listener": "someone"})
	}
	secureRequest(t, h, nil, "GET", "/v1/public/stations/ai-tech", nil, 404, nil)
}

// publicVoiceMapURL is the voice map beside a public recording's exact audio address.
func publicVoiceMapURL(t *testing.T, audioURL string) string {
	t.Helper()
	value := strings.Replace(audioURL, "/audio?", "/voice-map?", 1)
	if value == audioURL {
		t.Fatal("public recording has no exact key", audioURL)
	}
	return value
}

func TestPublicVoiceMapFollowsTheRecordingsAccess(t *testing.T) {
	s, segment, speech := publicFixture(t)
	h := s.Handler()
	values, _ := publicDetail(t, h, "ai-tech")
	before := speech.calls.Load()
	path := publicVoiceMapURL(t, values[0].AudioURL)
	asset, err := s.Audio.SegmentAsset(segment, segment.Hosts)
	if err != nil {
		t.Fatal(err)
	}
	measured, err := s.Audio.VoiceMap(asset, segment.Turns)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := json.Marshal(measured)
	if err != nil {
		t.Fatal(err)
	}
	var etag string
	for _, method := range []string{"GET", "HEAD"} {
		w := secureRequest(t, h, nil, method, path, nil, 200, map[string]string{"X-FinalFM-Admin": "true", "X-FinalFM-Listener": "someone"})
		if w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "private, no-cache, must-revalidate" || w.Header().Get("ETag") == "" {
			t.Fatal("public voice map can outlive the recording's access", w.Header())
		}
		etag = w.Header().Get("ETag")
		if method == "HEAD" {
			if w.Body.Len() != 0 {
				t.Fatal("HEAD returned a voice map")
			}
			continue
		}
		// Only loudness and turn timing: the same bytes as the invited route's map.
		if w.Body.String() != string(expected) || len(measured.Levels) == 0 || len(measured.Turns) != len(segment.Turns) || measured.Turns[0].HostID != segment.Turns[0].HostID {
			t.Fatal("public voice map differs from the measured recording", w.Body.String())
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil || len(fields) != 3 || fields["frame_ms"] == nil || fields["levels"] == nil || fields["turns"] == nil {
			t.Fatal("public voice map exposed more than loudness and turn timing", w.Body.String())
		}
	}
	secureRequest(t, h, nil, "GET", path, nil, 304, map[string]string{"If-None-Match": etag})
	secureRequest(t, h, nil, "GET", "/v1/public/stations/ai-tech/segments/"+segment.ID+"/voice-map", nil, 200, nil)
	secureRequest(t, h, nil, "GET", "/v1/public/stations/ai-tech/segments/"+segment.ID+"/voice-map?key=000000000000000000000000", nil, 404, nil)
	secureRequest(t, h, nil, "GET", "/v1/public/stations/ai-tech/segments/"+segment.ID+"/voice-map?key=not-a-key", nil, 400, nil)
	secureRequest(t, h, nil, "GET", "/v1/public/stations/ai-tech/segments/missing-segment/voice-map", nil, 404, nil)
	secureRequest(t, h, nil, "GET", "/v1/public/stations/missing-station/segments/"+segment.ID+"/voice-map", nil, 404, nil)
	secureRequest(t, h, nil, "POST", "/v1/public/stations/ai-tech/segments/"+segment.ID+"/voice-map", map[string]any{}, 401, nil)
	secureRequest(t, h, nil, "GET", "/v1/public/stations/ai-tech/segments/"+segment.ID+"/voice-map/extra", nil, 401, nil)
	secureRequest(t, h, nil, "GET", "/v1/segments/"+segment.ID+"/voice-map", nil, 401, nil)
	channel, err := s.Store.Channel(context.Background(), "ai-tech")
	if err != nil {
		t.Fatal(err)
	}
	channel.OwnerID, channel.Visibility = "someone", "community"
	if _, err := s.Store.SaveChannel(context.Background(), channel, channel.SettingsVersion); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "HEAD"} {
		secureRequest(t, h, nil, method, path, nil, 404, map[string]string{"If-None-Match": etag, "X-FinalFM-Admin": "true", "X-FinalFM-Listener": "someone"})
	}
	if speech.calls.Load() != before {
		t.Fatal("public voice map requested speech")
	}
}

func TestPublicListeningCreatorAudienceWithdrawalAndHistory(t *testing.T) {
	f := invitedFixture(t)
	speech := &segueSpeech{}
	f.server.Audio.Speech = speech
	f.server.Producer.Text = unusedMeteredText{}
	ctx := context.Background()
	station := domain.DefaultChannel()
	station.ID, station.OwnerID, station.Visibility = "public-history-station", f.alice.ListenerID, "public"
	station.PublicationMode, station.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	station, err := f.server.Store.CreateChannel(ctx, station)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(id, audience string) store.CreatorPublishResult {
		t.Helper()
		draft, err := f.server.Store.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: id, StationID: station.ID, Content: originalScript("Published " + id)}, f.alice.ListenerID, true, now.Add(-30*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		value, err := f.server.Store.PublishCreatorDraft(ctx, station.ID, draft.ID, f.alice.ListenerID, f.alice.Handle, true, store.CreatorPublishRequest{Revision: draft.Revision, SettingsVersion: station.SettingsVersion, RequestID: id, ChangeKind: "style", Audience: audience}, now.Add(-30*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.server.Audio.RenderSegment(ctx, value.Segment, value.Segment.Hosts); err != nil {
			t.Fatal(err)
		}
		return value
	}
	shared, private := publish("public-history", "community"), publish("private-history", "private")
	before := speech.calls.Load()
	values, raw := publicDetail(t, f.handler, station.ID)
	if len(values) != 1 || values[0].ID != shared.Segment.ID || strings.Contains(raw, private.Segment.Title) {
		t.Fatal("public history ignored pinned audience or age-independent replay", raw)
	}
	for _, cookie := range []*http.Cookie{nil, f.aliceCookie, f.bobCookie} {
		secureRequest(t, f.handler, cookie, "GET", "/v1/public/stations/"+station.ID+"/segments/"+private.Segment.ID, nil, 404, map[string]string{"X-FinalFM-Admin": "true"})
		secureRequest(t, f.handler, cookie, "GET", "/v1/public/stations/"+station.ID+"/segments/"+private.Segment.ID+"/voice-map", nil, 404, map[string]string{"X-FinalFM-Admin": "true"})
		secureRequest(t, f.handler, cookie, "GET", "/v1/public/stations/"+f.station.ID, nil, 404, nil)
	}
	sharedMap := publicVoiceMapURL(t, values[0].AudioURL)
	secureRequest(t, f.handler, nil, "GET", sharedMap, nil, 200, nil)
	if _, err := f.server.Store.WithdrawPublication(ctx, station.ID, shared.Publication.ID, f.alice.ListenerID, true, now); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "HEAD"} {
		secureRequest(t, f.handler, nil, method, values[0].AudioURL, nil, 404, map[string]string{"Range": "bytes=0-15", "If-None-Match": "*"})
		secureRequest(t, f.handler, nil, method, sharedMap, nil, 404, map[string]string{"If-None-Match": "*"})
	}
	values, raw = publicDetail(t, f.handler, station.ID)
	if len(values) != 0 {
		t.Fatal("withdrawn publication remained in guest browse", raw)
	}
	if speech.calls.Load() != before {
		t.Fatal("public history requested providers")
	}
}

func TestPublicListeningAdvertisingHonorsRealStudioSession(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	speech := &segueSpeech{}
	f.server.Audio.Speech = speech
	ctx := context.Background()
	admin, err := f.server.Auth.CreateAccount(ctx, "public-ads-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	policy := configuredAdvertising(advertising.CompletedSegments)
	policy.Google = &advertising.GoogleConfig{DisplayEnabled: true, DisplayClient: "ca-pub-0000000000000000", DisplaySlot: "0000000000"}
	if _, err := f.server.Store.SaveAdvertisingSettings(ctx, policy, 1, admin.AccountID, false, now); err != nil {
		t.Fatal(err)
	}
	spoof := map[string]string{"X-FinalFM-Listener": f.alice.ListenerID, "X-FinalFM-Admin": "true"}
	read := func(cookie *http.Cookie) advertising.ListenerPolicy {
		return decodeListenerPolicy(t, secureRequest(t, f.handler, cookie, "GET", "/v1/public/ad-policy?effective_tier=studio", nil, 200, spoof))
	}
	anonymous := read(nil)
	if anonymous.EffectiveTier == nil || *anonymous.EffectiveTier != plans.Free || !anonymous.Enabled || anonymous.Google == nil {
		t.Fatal("anonymous public policy did not resolve Free", anonymous)
	}
	_, freeCookie := planAccount(t, f, "public-free", plans.Free)
	if value := read(freeCookie); value.AdFree || !value.Enabled || value.Google == nil {
		t.Fatal("Free public policy lost its real plan", value)
	}
	_, studioCookie := planAccount(t, f, "public-studio", plans.Studio)
	if value := read(studioCookie); !value.AdFree || value.Enabled || value.Google != nil || value.Interval != nil {
		t.Fatal("Studio public policy received advertising", value)
	}
	if speech.calls.Load() != 0 {
		t.Fatal("public ad policy requested speech")
	}
}

func TestPublicListeningAdvertisingLocalModeNeverExposesNetworkPlacements(t *testing.T) {
	speech := &segueSpeech{}
	s, h := setup(t, speech)
	s.Producer.Text = unusedMeteredText{}
	policy := configuredAdvertising(advertising.CompletedSegments)
	policy.Google = &advertising.GoogleConfig{
		AudioEnabled: true, DisplayEnabled: true,
		AudioTagURL:   "https://pubads.g.doubleclick.net/gampad/ads?iu=/0/fictional_fixture&ad_type=audio&env=instream&vpmute=0&gdfp_req=1&output=vast",
		DisplayClient: "ca-pub-0000000000000000", DisplaySlot: "0000000000",
	}
	saved, err := s.Store.SaveAdvertisingSettings(context.Background(), policy, 1, "", true, now)
	if err != nil {
		t.Fatal(err)
	}
	value := decodeListenerPolicy(t, secureRequest(t, h, nil, "GET", "/v1/public/ad-policy?effective_tier=free", nil, 200, map[string]string{"X-FinalFM-Admin": "true", "X-FinalFM-Listener": "local-browser", "Origin": "http://localhost:5173"}))
	if value.Revision != saved.Revision || value.Basis != saved.Basis || value.Enabled || value.EffectiveTier != nil || value.Google != nil || value.Interval != nil {
		t.Fatal("trusted-local public policy exposed advertising placements or inferred a commercial plan", value)
	}
	if speech.calls.Load() != 0 {
		t.Fatal("trusted-local ad policy requested speech")
	}
}

func TestPublicListeningOmitsMissingRecordingsAndNeverPreparesThem(t *testing.T) {
	s, segment, speech := publicFixture(t)
	asset, err := s.Audio.SegmentAsset(segment, segment.Hosts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(asset.Path); err != nil {
		t.Fatal(err)
	}
	before := speech.calls.Load()
	values, _ := publicDetail(t, s.Handler(), "ai-tech")
	if len(values) != 0 {
		t.Fatal("missing WAV advertised as available", values)
	}
	w := secureRequest(t, s.Handler(), nil, "GET", "/v1/public/stations", nil, 200, nil)
	if w.Body.String() != "{\"stations\":[]}\n" {
		t.Fatal("empty public station promoted", w.Body.String())
	}
	secureRequest(t, s.Handler(), nil, "GET", "/v1/public/stations/ai-tech/segments/"+segment.ID+"/audio", nil, 404, nil)
	secureRequest(t, s.Handler(), nil, "GET", "/v1/public/stations/ai-tech/segments/"+segment.ID+"/voice-map", nil, 404, nil)
	if speech.calls.Load() != before {
		t.Fatal("missing public cache dispatched speech")
	}
}

func TestPublicListeningHTMLContainsRealTranscriptWithoutJavaScript(t *testing.T) {
	s, segment, speech := publicFixture(t)
	s.WebDir = t.TempDir()
	const shell = `<!doctype html><html><head><title>Rill</title></head><body><div id="root"></div><script src="/app.js"></script></body></html>`
	if err := os.WriteFile(filepath.Join(s.WebDir, "index.html"), []byte(shell), 0600); err != nil {
		t.Fatal(err)
	}
	before := speech.calls.Load()
	for _, path := range []string{"/", "/listen", "/listen/ai-tech", "/listen/ai-tech/" + segment.ID} {
		w := secureRequest(t, s.Handler(), nil, "GET", path, nil, 200, nil)
		if !strings.Contains(w.Body.String(), html.EscapeString(segment.Title)) || !strings.Contains(w.Body.String(), html.EscapeString(segment.Turns[0].Text)) || !strings.Contains(w.Body.String(), "<audio") || !strings.Contains(w.Body.String(), "Demo or preview recording") || !strings.Contains(w.Body.String(), `<script src="/app.js">`) || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("public HTML %s has no crawlable publication: %s", path, w.Body.String())
		}
	}
	secureRequest(t, s.Handler(), nil, "GET", "/listen/ai-tech/missing", nil, 404, nil)
	for _, path := range []string{"/about", "/privacy"} {
		w := secureRequest(t, s.Handler(), nil, "GET", path, nil, 200, nil)
		if strings.Contains(w.Body.String(), "mailto:") {
			t.Fatal("public contact link rendered when contact is unset", path, w.Body.String())
		}
		if path == "/about" && !strings.Contains(w.Body.String(), "does not require an account") {
			t.Fatal("public information missing without JavaScript", path, w.Body.String())
		}
		if path == "/privacy" && (!strings.Contains(w.Body.String(), `href="https://www.google.com/settings/ads"`) || !strings.Contains(w.Body.String(), "Opt out of personalized ads in Google Ads settings") || strings.Contains(w.Body.String(), "currently disabled")) {
			t.Fatal("no-JavaScript privacy page lacks a clickable personalized-ad opt-out or assumes runtime ad settings", w.Body.String())
		}
	}
	t.Setenv("FINALFM_PUBLIC_CONTACT", "contact@example.invalid")
	for _, path := range []string{"/about", "/privacy"} {
		w := secureRequest(t, s.Handler(), nil, "GET", path, nil, 200, nil)
		if !strings.Contains(w.Body.String(), `href="mailto:contact@example.invalid"`) || !strings.Contains(w.Body.String(), `content="contact@example.invalid"`) {
			t.Fatal("configured public contact missing without JavaScript", path, w.Body.String())
		}
	}
	landing := secureRequest(t, s.Handler(), nil, "GET", "/", nil, 200, nil).Body.String()
	if !strings.Contains(landing, "<title>Keep up. Then get on with your day. · Rill</title>") || !strings.Contains(landing, "Living under a rock?") || !strings.Contains(landing, "How it works") {
		t.Fatal("landing copy missing without JavaScript", landing)
	}
	creators := secureRequest(t, s.Handler(), nil, "GET", "/create", nil, 200, nil).Body.String()
	if !strings.Contains(creators, "<title>Built for creators · Rill</title>") || !strings.Contains(creators, "Edit before it airs") || !strings.Contains(creators, "Describe your station") || !strings.Contains(creators, `href="/create"`) {
		t.Fatal("creators page missing without JavaScript", creators)
	}
	if speech.calls.Load() != before {
		t.Fatal("public HTML generated speech")
	}
}
