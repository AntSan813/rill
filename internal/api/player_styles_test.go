package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func TestStationPlayerStyleSavesPreserveProductionAndHistory(t *testing.T) {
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
	for _, style := range domain.PlayerStyleIDs {
		body := map[string]any{"settings_version": channel.SettingsVersion, "player_style": style}
		channel = decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", body, 200))
		if channel.PlayerStyle == nil || *channel.PlayerStyle != style || channel.SettingsVersion != body["settings_version"].(int)+1 || !channel.UpdatedAt.Equal(now) {
			t.Fatal("station style did not use the shared settings save", channel)
		}
		persisted, err := s.Store.Channel(ctx, channel.ID)
		if err != nil || domain.JSONHash(channel) != domain.JSONHash(persisted) {
			t.Fatal("station response does not match persisted settings", persisted, err)
		}
		if s.Producer.Fingerprint() != fingerprint {
			t.Fatal("visual style invalidated reusable production")
		}
		for _, path := range []string{"/v1/channels/ai-tech", "/v1/channels"} {
			if !strings.Contains(actorRequest(t, h, "listener", "GET", path, nil, 200).Body.String(), `"player_style":"`+style+`"`) {
				t.Fatal("listener station response omitted its style", path)
			}
		}
		identical := decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "player_style": style}, 200))
		if identical.SettingsVersion != channel.SettingsVersion {
			t.Fatal("identical style save consumed a version")
		}
		conflict := request(t, h, "PATCH", "/v1/channels/ai-tech", body, 409)
		if !strings.Contains(conflict.Body.String(), `"error":"settings_changed"`) {
			t.Fatal("stale style save lost the existing conflict shape")
		}
	}
	request(t, h, "PATCH", "/v1/channels/ai-tech/hosts", map[string]any{"settings_version": before.SettingsVersion, "hosts": channel.Hosts}, 409)
	request(t, h, "PATCH", "/v1/channels/ai-tech/curation", map[string]any{"settings_version": before.SettingsVersion, "labels": channel.Labels, "curation": channel.CurationSettings()}, 409)
	after, err := s.Store.Segment(ctx, segment.ID)
	if err != nil || domain.JSONHash(after) != domain.JSONHash(segment) {
		t.Fatal("style save rewrote the published transcript", err)
	}
	active, err := s.Store.LatestShow(ctx, channel.ID)
	if err != nil || domain.JSONHash(active) != domain.JSONHash(show) || speech.calls.Load() != 0 {
		t.Fatal("style save replaced playback or requested speech", err)
	}
}

func TestStationPlayerStyleNullOmissionValidationAndCreation(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	sources, topics := stationCatalog(t, s)
	s.Producer.Text = unusedMeteredText{}
	channel := s.Producer.SnapshotChannel()
	initial := actorRequest(t, h, "alice", "GET", "/v1/channels/ai-tech", nil, 200)
	if channel.PlayerStyle != nil || strings.Contains(initial.Body.String(), `"player_style"`) {
		t.Fatal("an unchosen station style must be absent")
	}
	for _, style := range []any{"track", "scope", "wire", "atlas", "station", "", "missing", "Cover", " neon ", 1, true, []string{"cover"}, map[string]string{"id": "cover"}} {
		w := request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "player_style": style}, 400)
		if !strings.Contains(w.Body.String(), `"error":"invalid_station"`) {
			t.Fatal("invalid player style changed the station error shape", w.Body.String())
		}
	}
	if domain.JSONHash(channel) != domain.JSONHash(s.Producer.SnapshotChannel()) {
		t.Fatal("invalid style changed station settings")
	}
	channel = decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "player_style": "disc"}, 200))
	created := newStation(t, h, "alice", "private", "New station", []string{sources[0].ID}, []string{topics["Research"].ID})
	if created.PlayerStyle != nil {
		t.Fatal("new station inherited another station's visual choice")
	}
	unchosen := decodeStation(t, actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+created.ID, map[string]any{"settings_version": created.SettingsVersion, "player_style": nil}, 200))
	if unchosen.PlayerStyle != nil || unchosen.SettingsVersion != created.SettingsVersion {
		t.Fatal("clearing an unchosen style consumed a version")
	}
	channel = decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "description": "Metadata-only edit."}, 200))
	if channel.PlayerStyle == nil || *channel.PlayerStyle != "disc" {
		t.Fatal("omitting player_style erased the saved choice")
	}
	cleared := decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "player_style": nil}, 200))
	if cleared.PlayerStyle != nil || cleared.SettingsVersion != channel.SettingsVersion+1 {
		t.Fatal("explicit null did not clear the station choice", cleared)
	}
	persisted, err := s.Store.Channel(context.Background(), channel.ID)
	if err != nil || persisted.PlayerStyle != nil || persisted.SettingsVersion != cleared.SettingsVersion {
		t.Fatal("cleared choice was not persisted", persisted, err)
	}
}

func TestListenerPlayerStyleDefaultsPartialSavesAndValidation(t *testing.T) {
	speech := &catalogSpeech{}
	s, h := setup(t, speech)
	s.Producer.Text = unusedMeteredText{}
	decodePreferences := func(w []byte) store.ListenerPreferences {
		t.Helper()
		var value store.ListenerPreferences
		if err := json.Unmarshal(w, &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	initial := decodePreferences(actorRequest(t, h, "alice", "GET", "/v1/listeners/alice/preferences", nil, 200).Body.Bytes())
	if initial.Version != 0 || initial.PlayerStyle != "station" {
		t.Fatal("listener default must follow the station", initial)
	}
	base := map[string]any{"favorite_station_ids": []string{"ai-tech"}, "playback_rate": 1.25, "volume": .4, "transition_style": "host"}
	actorRequest(t, h, "alice", "PATCH", "/v1/listeners/alice/preferences", base, 200)
	version := 1
	for _, style := range append([]string{"station"}, domain.PlayerStyleIDs...) {
		value := decodePreferences(actorRequest(t, h, "alice", "PATCH", "/v1/listeners/alice/preferences", map[string]any{"player_style": style}, 200).Body.Bytes())
		version++
		if value.PlayerStyle != style || value.Version != version || value.PlaybackRate != 1.25 || value.Volume != .4 || value.TransitionStyle != "host" || len(value.FavoriteStationIDs) != 1 || value.FavoriteStationIDs[0] != "ai-tech" {
			t.Fatal("style save lost another preference or version", value)
		}
	}
	value := decodePreferences(actorRequest(t, h, "alice", "PATCH", "/v1/listeners/alice/preferences", map[string]any{"volume": .6}, 200).Body.Bytes())
	if value.PlayerStyle != "lines" || value.Version != version+1 || value.Volume != .6 {
		t.Fatal("unrelated save erased the listener style", value)
	}
	value = decodePreferences(actorRequest(t, h, "alice", "PATCH", "/v1/listeners/alice/preferences", map[string]any{"player_style": nil, "volume": .7}, 200).Body.Bytes())
	if value.PlayerStyle != "lines" || value.Version != version+2 || value.Volume != .7 {
		t.Fatal("null preference field erased the listener style", value)
	}
	for _, style := range []any{"track", "scope", "wire", "atlas", "", "unknown", "NEON", " neon ", nil} {
		w := actorRequest(t, h, "alice", "PATCH", "/v1/listeners/alice/preferences", map[string]any{"player_style": style}, 400)
		if !strings.Contains(w.Body.String(), `"error":"invalid_preferences"`) {
			t.Fatal("invalid style lost the preference error shape", w.Body.String())
		}
	}
	persisted, err := s.Store.ListenerPreferences(context.Background(), "alice")
	if err != nil || domain.JSONHash(persisted) != domain.JSONHash(value) {
		t.Fatal("invalid preference changed saved state", persisted, err)
	}
	actorRequest(t, h, "bob", "PATCH", "/v1/listeners/alice/preferences", map[string]any{"player_style": "cover"}, 403)
	other := decodePreferences(actorRequest(t, h, "bob", "GET", "/v1/listeners/bob/preferences", nil, 200).Body.Bytes())
	if other.PlayerStyle != "station" || other.Version != 0 || speech.calls.Load() != 0 {
		t.Fatal("preferences affected another listener or generated speech", other)
	}
}

func TestInvitedPlayerStylesUseAccountAndStationAccess(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	path := "/v1/channels/" + f.station.ID
	spoof := map[string]string{"X-FinalFM-Listener": f.alice.ListenerID, "X-FinalFM-Admin": "true"}
	style := map[string]any{"settings_version": f.station.SettingsVersion, "player_style": "disc"}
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
	if saved.PlayerStyle == nil || *saved.PlayerStyle != "disc" {
		t.Fatal("station owner could not save style")
	}
	for _, readPath := range []string{path, "/v1/channels"} {
		view := secureRequest(t, f.handler, f.bobCookie, "GET", readPath, nil, 200, spoof)
		if !strings.Contains(view.Body.String(), `"player_style":"disc"`) || strings.Contains(view.Body.String(), f.alice.ListenerID) || strings.Contains(view.Body.String(), `"curation"`) || strings.Contains(view.Body.String(), `"topic_ids"`) {
			t.Fatal("listener style read lost its default or exposed owner settings", view.Body.String())
		}
	}
	style = map[string]any{"settings_version": saved.SettingsVersion, "player_style": "neon"}
	secureRequest(t, f.handler, f.bobCookie, "PATCH", path, style, 403, spoof)
	saved = decodeStation(t, secureRequest(t, f.handler, adminCookie, "PATCH", path, style, 200, nil))
	if saved.PlayerStyle == nil || *saved.PlayerStyle != "neon" {
		t.Fatal("administrator could not edit a visible station")
	}
	alicePreferences := "/v1/listeners/" + f.alice.ListenerID + "/preferences"
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", alicePreferences, map[string]any{"player_style": "neon"}, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "PATCH", alicePreferences, map[string]any{"player_style": "lines"}, 403, spoof)
	secondSession := loginCookie(t, f.server, f.handler, f.alice)
	read := secureRequest(t, f.handler, secondSession, "GET", alicePreferences, nil, 200, map[string]string{"X-FinalFM-Listener": f.bob.ListenerID})
	if !strings.Contains(read.Body.String(), `"player_style":"neon"`) {
		t.Fatal("same-account session did not share the override")
	}
	bobPreferences := "/v1/listeners/" + f.bob.ListenerID + "/preferences"
	secureRequest(t, f.handler, f.bobCookie, "PATCH", bobPreferences, map[string]any{"player_style": "disc"}, 200, spoof)
	for _, input := range []struct {
		cookie *http.Cookie
		path   string
		style  string
	}{{f.aliceCookie, alicePreferences, "neon"}, {f.bobCookie, bobPreferences, "disc"}} {
		read := secureRequest(t, f.handler, input.cookie, "GET", input.path, nil, 200, nil)
		if !strings.Contains(read.Body.String(), `"player_style":"`+input.style+`"`) {
			t.Fatal("preference save crossed the account boundary")
		}
	}
}

func TestPlaybackPayloadPreservesSavedCitations(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	w := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/segments/"+f.segment.ID, nil, 200, nil)
	var segment domain.Segment
	if err := json.Unmarshal(w.Body.Bytes(), &segment); err != nil {
		t.Fatal(err)
	}
	sources := map[string]domain.Article{}
	for _, source := range segment.Sources {
		sources[source.ID] = source
	}
	cited := 0
	for _, turn := range segment.Turns {
		for _, id := range turn.SourceIDs {
			source, ok := sources[id]
			if !ok || source.Publisher == "" || source.AcquisitionScope != "" {
				t.Fatal("saved turn citation lacks its authorized outlet", turn, source)
			}
			cited++
		}
	}
	if cited == 0 || domain.JSONHash(segment.Turns) != domain.JSONHash(f.segment.Turns) {
		t.Fatal("playback payload lost saved turn citations")
	}
}

func TestStoredRetiredPlayerStylesReadsAndMetadataSaves(t *testing.T) {
	for _, retired := range []string{"track", "scope", "wire", "atlas"} {
		t.Run(retired, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "retired-styles.sqlite")
			db, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
			if err != nil {
				t.Fatal(err)
			}
			if err = db.EnsureListenerSchema(ctx, now); err != nil {
				t.Fatal(err)
			}
			volume := .4
			if _, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{Volume: &volume}); err != nil {
				t.Fatal(err)
			}
			raw, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if _, err = raw.Exec("UPDATE channels SET data=json_set(data,'$.player_style',?) WHERE id=?", retired, channel.ID); err != nil {
				t.Fatal(err)
			}
			if _, err = raw.Exec("INSERT INTO listener_player_styles(listener_id,player_style) VALUES('alice',?)", retired); err != nil {
				t.Fatal(err)
			}
			storedStyle := func() string {
				t.Helper()
				var style string
				if err := raw.QueryRow("SELECT json_extract(data,'$.player_style') FROM channels WHERE id=?", channel.ID).Scan(&style); err != nil {
					t.Fatal(err)
				}
				return style
			}
			channel, err = db.Channel(ctx, channel.ID)
			if err != nil {
				t.Fatal(err)
			}
			speech := &catalogSpeech{}
			producer := &editorial.Producer{Store: db, Channel: channel, Text: unusedMeteredText{}, Now: func() time.Time { return now }}
			s := &api.Server{Store: db, Producer: producer, Audio: &audio.Manager{Dir: t.TempDir(), Speech: speech}, Now: func() time.Time { return now }}
			h := s.Handler()
			for _, readPath := range []string{"/v1/channels/ai-tech", "/v1/channels"} {
				if w := actorRequest(t, h, "alice", "GET", readPath, nil, 200); strings.Contains(w.Body.String(), `"player_style"`) {
					t.Fatal("retired station default must be absent", w.Body.String())
				}
			}
			preferencesPath := "/v1/listeners/alice/preferences"
			w := actorRequest(t, h, "alice", "GET", preferencesPath, nil, 200)
			var preferences store.ListenerPreferences
			if err = json.Unmarshal(w.Body.Bytes(), &preferences); err != nil || preferences.PlayerStyle != "station" || preferences.Version != 1 || preferences.Volume != volume {
				t.Fatal("retired listener override did not follow the station", preferences, err)
			}
			// No-op saves and rejected new choices must preserve the raw station row.
			noop := decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion}, 200))
			if noop.PlayerStyle != nil || noop.SettingsVersion != channel.SettingsVersion || storedStyle() != retired {
				t.Fatal("no-op save rewrote retired default or consumed a version", noop)
			}
			w = request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "player_style": retired}, 400)
			if !strings.Contains(w.Body.String(), `"error":"invalid_station"`) || storedStyle() != retired {
				t.Fatal("retired station choice was accepted or rewritten", w.Body.String())
			}
			w = actorRequest(t, h, "alice", "PATCH", preferencesPath, map[string]any{"player_style": retired}, 400)
			if !strings.Contains(w.Body.String(), `"error":"invalid_preferences"`) {
				t.Fatal("retired listener choice lost existing invalid-value error", w.Body.String())
			}
			actorRequest(t, h, "alice", "PATCH", preferencesPath, map[string]any{"volume": .6}, 200)
			var listenerStyle string
			if err = raw.QueryRow("SELECT player_style FROM listener_player_styles WHERE listener_id='alice'").Scan(&listenerStyle); err != nil || listenerStyle != retired {
				t.Fatal("unrelated preference save rewrote retired override", listenerStyle, err)
			}
			// A real metadata save uses the normalized station, retaining the version guard.
			saved := decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "description": "Metadata-only edit."}, 200))
			if saved.PlayerStyle != nil || saved.Description != "Metadata-only edit." || saved.SettingsVersion != channel.SettingsVersion+1 || !saved.UpdatedAt.Equal(now) {
				t.Fatal("metadata save failed with retired default", saved)
			}
			w = request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": channel.SettingsVersion, "description": "Stale edit."}, 409)
			if !strings.Contains(w.Body.String(), `"error":"settings_changed"`) {
				t.Fatal("retired default changed conflict behavior", w.Body.String())
			}
			identical := decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": saved.SettingsVersion, "description": saved.Description}, 200))
			if identical.SettingsVersion != saved.SettingsVersion || speech.calls.Load() != 0 {
				t.Fatal("identical metadata consumed a version or generated speech", identical)
			}
			replaced := decodeStation(t, request(t, h, "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": saved.SettingsVersion, "player_style": "disc"}, 200))
			if replaced.PlayerStyle == nil || *replaced.PlayerStyle != "disc" || replaced.SettingsVersion != saved.SettingsVersion+1 || storedStyle() != "disc" {
				t.Fatal("normal save did not replace retired station choice", replaced)
			}
		})
	}
}
