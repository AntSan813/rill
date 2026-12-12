package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func TestStationTransitionSoundSavesPreserveProductionAndHistory(t *testing.T) {
	speech := &catalogSpeech{}
	s, h := setup(t, speech)
	show := importedShow(t, s, h)
	ctx := context.Background()
	segment, err := s.Store.Segment(ctx, show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	s.Producer.Text = unusedMeteredText{}
	before := s.Producer.SnapshotChannel()
	fingerprint := s.Producer.Fingerprint()
	channel := before
	for _, style := range domain.TransitionSoundIDs {
		body := map[string]any{"settings_version": channel.SettingsVersion, "transition_sound": style}
		channel = decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", body, 200))
		if channel.TransitionSound == nil || *channel.TransitionSound != style || channel.SettingsVersion != body["settings_version"].(int)+1 || !channel.UpdatedAt.Equal(now) {
			t.Fatal("station sound did not use the shared settings save", channel)
		}
		persisted, err := s.Store.Channel(ctx, channel.ID)
		if err != nil || domain.JSONHash(channel) != domain.JSONHash(persisted) {
			t.Fatal("station response does not match persisted settings", persisted, err)
		}
		if s.Producer.Fingerprint() != fingerprint {
			t.Fatal("transition sound invalidated reusable production")
		}
		for _, path := range []string{"/v1/channels/ai-tech", "/v1/channels"} {
			if !strings.Contains(actorRequest(t, h, "listener", "GET", path, nil, 200).Body.String(), `"transition_sound":"`+style+`"`) {
				t.Fatal("listener station response omitted its style", path)
			}
		}
		identical := decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "transition_sound": style}, 200))
		if identical.SettingsVersion != channel.SettingsVersion {
			t.Fatal("identical sound save consumed a version")
		}
		conflict := request(t, h, "PATCH", "/v1/channels/ai-tech", body, 409)
		if !strings.Contains(conflict.Body.String(), `"error":"settings_changed"`) {
			t.Fatal("stale sound save lost the existing conflict shape")
		}
	}
	request(t, h, "PATCH", "/v1/channels/ai-tech/hosts", map[string]any{"settings_version": before.SettingsVersion, "hosts": channel.Hosts}, 409)
	request(t, h, "PATCH", "/v1/channels/ai-tech/curation", map[string]any{"settings_version": before.SettingsVersion, "labels": channel.Labels, "curation": channel.CurationSettings()}, 409)
	after, err := s.Store.Segment(ctx, segment.ID)
	if err != nil || domain.JSONHash(after) != domain.JSONHash(segment) {
		t.Fatal("sound save rewrote the published transcript", err)
	}
	active, err := s.Store.LatestShow(ctx, channel.ID)
	if err != nil || domain.JSONHash(active) != domain.JSONHash(show) || speech.calls.Load() != 0 {
		t.Fatal("sound save replaced playback or requested speech", err)
	}
}

func TestStationTransitionSoundNullOmissionValidationAndCreation(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	sources, topics := stationCatalog(t, s)
	s.Producer.Text = unusedMeteredText{}
	channel := s.Producer.SnapshotChannel()
	initial := actorRequest(t, h, "alice", "GET", "/v1/channels/ai-tech", nil, 200)
	if channel.TransitionSound != nil || strings.Contains(initial.Body.String(), `"transition_sound"`) {
		t.Fatal("an unchosen station sound must be absent")
	}
	for _, style := range []any{"station", "cue", "", "missing", "Chime", " ident ", 1, true, []string{"chime"}, map[string]string{"id": "chime"}} {
		w := request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "transition_sound": style}, 400)
		if !strings.Contains(w.Body.String(), `"error":"invalid_station"`) {
			t.Fatal("invalid transition sound changed the station error shape", w.Body.String())
		}
	}
	if domain.JSONHash(channel) != domain.JSONHash(s.Producer.SnapshotChannel()) {
		t.Fatal("invalid sound changed station settings")
	}
	channel = decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "transition_sound": "ident"}, 200))
	created := newStation(t, h, "alice", "private", "New station", []string{sources[0].ID}, []string{topics["Research"].ID})
	if created.TransitionSound != nil {
		t.Fatal("new station inherited another station's transition choice")
	}
	unchosen := decodeStation(t, actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+created.ID, map[string]any{"settings_version": created.SettingsVersion, "transition_sound": nil}, 200))
	if unchosen.TransitionSound != nil || unchosen.SettingsVersion != created.SettingsVersion {
		t.Fatal("clearing an unchosen sound consumed a version")
	}
	channel = decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "description": "Metadata-only edit."}, 200))
	if channel.TransitionSound == nil || *channel.TransitionSound != "ident" {
		t.Fatal("omitting transition_sound erased the saved choice")
	}
	cleared := decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "transition_sound": nil}, 200))
	if cleared.TransitionSound != nil || cleared.SettingsVersion != channel.SettingsVersion+1 {
		t.Fatal("explicit null did not clear the station choice", cleared)
	}
	persisted, err := s.Store.Channel(context.Background(), channel.ID)
	if err != nil || persisted.TransitionSound != nil || persisted.SettingsVersion != cleared.SettingsVersion {
		t.Fatal("cleared choice was not persisted", persisted, err)
	}
}

func TestListenerTransitionSoundsDefaultsSavesAndValidation(t *testing.T) {
	speech := &catalogSpeech{}
	s, h := setup(t, speech)
	s.Producer.Text = unusedMeteredText{}
	decodePreferences := func(data []byte) store.ListenerPreferences {
		t.Helper()
		var value store.ListenerPreferences
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	path := "/v1/listeners/alice/preferences"
	initial := decodePreferences(actorRequest(t, h, "alice", "GET", path, nil, 200).Body.Bytes())
	if initial.TransitionStyle != "station" || initial.Version != 0 {
		t.Fatal("new listener must follow station", initial)
	}
	actorRequest(t, h, "alice", "PATCH", path, map[string]any{"volume": .4, "playback_rate": 1.25, "player_style": "disc", "favorite_station_ids": []string{"ai-tech"}}, 200)
	version := 1
	var saved store.ListenerPreferences
	for _, sound := range append([]string{"station", "cue"}, domain.TransitionSoundIDs...) {
		saved = decodePreferences(actorRequest(t, h, "alice", "PATCH", path, map[string]any{"transition_style": sound}, 200).Body.Bytes())
		version++
		if saved.TransitionStyle != domain.NormalizeTransitionStyle(sound) || saved.Version != version || saved.PlayerStyle != "disc" || saved.Volume != .4 || saved.PlaybackRate != 1.25 || len(saved.FavoriteStationIDs) != 1 {
			t.Fatal("sound save lost preference", saved)
		}
	}
	for _, sound := range []any{"", "missing", "Chime", " ident ", nil} {
		w := actorRequest(t, h, "alice", "PATCH", path, map[string]any{"transition_style": sound}, 400)
		if !strings.Contains(w.Body.String(), `"error":"invalid_preferences"`) {
			t.Fatal("invalid sound lost error shape", w.Body.String())
		}
	}
	for _, sound := range []any{1, true, []string{"host"}, map[string]string{"id": "host"}} {
		actorRequest(t, h, "alice", "PATCH", path, map[string]any{"transition_style": sound}, 400)
	}
	saved = decodePreferences(actorRequest(t, h, "alice", "PATCH", path, map[string]any{"transition_style": nil, "volume": .6}, 200).Body.Bytes())
	if saved.TransitionStyle != "host" || saved.Volume != .6 || saved.Version != version+1 {
		t.Fatal("null or unrelated save erased override", saved)
	}
	actorRequest(t, h, "bob", "PATCH", path, map[string]any{"transition_style": "chime"}, 403)
	read, err := s.Store.ListenerPreferences(context.Background(), "alice")
	if err != nil || domain.JSONHash(read) != domain.JSONHash(saved) || speech.calls.Load() != 0 {
		t.Fatal("save generated or failed to persist", read, err)
	}
}

func TestInvitedTransitionSoundsUseAccountAndStationAccess(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	path := "/v1/channels/" + f.station.ID
	spoof := map[string]string{"X-FinalFM-Listener": f.alice.ListenerID, "X-FinalFM-Admin": "true"}
	style := map[string]any{"settings_version": f.station.SettingsVersion, "transition_sound": "ident"}
	secureRequest(t, f.handler, nil, "PATCH", path, style, 401, spoof)
	secureRequest(t, f.handler, f.bobCookie, "PATCH", path, style, 404, spoof)
	admin, err := f.server.Auth.CreateAccount(context.Background(), "style-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := loginCookie(t, f.server, f.handler, admin)
	secureRequest(t, f.handler, adminCookie, "PATCH", path, style, 404, nil)
	style["visibility"] = "community"
	saved := decodeStation(t, secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, style, 200, nil))
	if saved.TransitionSound == nil || *saved.TransitionSound != "ident" {
		t.Fatal("station owner could not save style")
	}
	for _, readPath := range []string{path, "/v1/channels"} {
		view := secureRequest(t, f.handler, f.bobCookie, "GET", readPath, nil, 200, spoof)
		if !strings.Contains(view.Body.String(), `"transition_sound":"ident"`) || strings.Contains(view.Body.String(), f.alice.ListenerID) || strings.Contains(view.Body.String(), `"curation"`) || strings.Contains(view.Body.String(), `"topic_ids"`) {
			t.Fatal("listener style read lost its default or exposed owner settings", view.Body.String())
		}
	}
	style = map[string]any{"settings_version": saved.SettingsVersion, "transition_sound": "host"}
	secureRequest(t, f.handler, f.bobCookie, "PATCH", path, style, 403, spoof)
	saved = decodeStation(t, secureRequest(t, f.handler, adminCookie, "PATCH", path, style, 200, nil))
	if saved.TransitionSound == nil || *saved.TransitionSound != "host" {
		t.Fatal("administrator could not edit a visible station")
	}
	alicePreferences := "/v1/listeners/" + f.alice.ListenerID + "/preferences"
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", alicePreferences, map[string]any{"transition_style": "classic"}, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "PATCH", alicePreferences, map[string]any{"transition_style": "chime"}, 403, spoof)
	secondSession := loginCookie(t, f.server, f.handler, f.alice)
	read := secureRequest(t, f.handler, secondSession, "GET", alicePreferences, nil, 200, map[string]string{"X-FinalFM-Listener": f.bob.ListenerID})
	if !strings.Contains(read.Body.String(), `"transition_style":"classic"`) {
		t.Fatal("same-account session did not share the override")
	}
	bobPreferences := "/v1/listeners/" + f.bob.ListenerID + "/preferences"
	secureRequest(t, f.handler, f.bobCookie, "PATCH", bobPreferences, map[string]any{"transition_style": "ident"}, 200, spoof)
	for _, input := range []struct {
		cookie *http.Cookie
		path   string
		style  string
	}{{f.aliceCookie, alicePreferences, "classic"}, {f.bobCookie, bobPreferences, "ident"}} {
		read := secureRequest(t, f.handler, input.cookie, "GET", input.path, nil, 200, nil)
		if !strings.Contains(read.Body.String(), `"transition_style":"`+input.style+`"`) {
			t.Fatal("preference save crossed the account boundary")
		}
	}
}
