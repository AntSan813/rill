package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type catalogSpeech struct{ calls atomic.Int32 }

func (p *catalogSpeech) Info() providers.Info {
	return providers.Info{Name: "catalog-fixture", Mode: "generated"}
}
func (p *catalogSpeech) Voices() []providers.Voice {
	return []providers.Voice{{ID: "marin"}, {ID: "cedar"}, {ID: "soft"}, {ID: "upbeat"}}
}
func (p *catalogSpeech) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	p.calls.Add(1)
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

func TestSaveStationVoicesPreservesCurrentAndHistoricalShows(t *testing.T) {
	speech := &catalogSpeech{}
	s, h := setup(t, speech)
	old := importedShow(t, s, h)
	channel := s.Producer.SnapshotChannel()
	request(t, h, "GET", "/v1/voices", nil, 200)
	if speech.calls.Load() != 0 {
		t.Fatal("voice catalog generated speech")
	}
	hosts := []map[string]string{{"id": "mara", "voice": "soft", "delivery": "Warm with natural pauses."}, {"id": "jules", "voice": "upbeat", "delivery": "Curious and conversational."}}
	body := map[string]any{"settings_version": channel.SettingsVersion, "hosts": hosts}
	w := request(t, h, "PATCH", "/v1/channels/ai-tech/hosts", body, 200)
	var updated domain.Channel
	json.Unmarshal(w.Body.Bytes(), &updated)
	if updated.SettingsVersion != 2 || updated.Hosts[0].Voice != "soft" || speech.calls.Load() != 0 {
		t.Fatal("save failed or rendered speech")
	}
	persisted, _ := s.Store.Channel(context.Background(), channel.ID)
	if persisted.Hosts[0].Delivery != hosts[0]["delivery"] {
		t.Fatal("delivery was not persisted")
	}
	current, _ := s.Store.LatestShow(context.Background(), channel.ID)
	if current.ID != old.ID || current.Hosts[0].Voice != old.Hosts[0].Voice {
		t.Fatal("save interrupted or rewrote current show")
	}
	request(t, h, "PATCH", "/v1/channels/ai-tech/hosts", body, 409)
	body["settings_version"] = updated.SettingsVersion
	w = request(t, h, "PATCH", "/v1/channels/ai-tech/hosts", body, 200)
	json.Unmarshal(w.Body.Bytes(), &updated)
	if updated.SettingsVersion != 2 {
		t.Fatal("unchanged save invented another settings revision")
	}
	request(t, h, "PATCH", "/v1/channels/other-station/hosts", body, 404)
	preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 200)
	newShow, _ := s.Store.LatestShow(context.Background(), channel.ID)
	if newShow.Hosts[0].Voice != "soft" {
		t.Fatal("next edition did not adopt station voices")
	}
	historical, _ := s.Store.Show(context.Background(), old.ID)
	if historical.Hosts[0].Voice != old.Hosts[0].Voice {
		t.Fatal("history lost its cast")
	}
}

func TestVoiceValidationAndCachedAuditionHaveNoEditorialSideEffects(t *testing.T) {
	speech := &catalogSpeech{}
	s, h := setup(t, speech)
	old := importedShow(t, s, h)
	for _, hosts := range []any{
		[]map[string]string{{"id": "mara", "voice": "unknown"}},
		[]map[string]string{{"id": "unknown", "voice": "soft"}},
		[]map[string]string{{"id": "mara", "voice": "soft"}, {"id": "mara", "voice": "upbeat"}},
		[]map[string]string{{"id": "mara", "voice": "soft", "delivery": strings.Repeat("a", 401)}},
	} {
		request(t, h, "POST", "/v1/channels/ai-tech/voice-auditions", map[string]any{"hosts": hosts}, 400)
	}
	if speech.calls.Load() != 0 {
		t.Fatal("invalid audition called the provider")
	}
	body := map[string]any{"hosts": []map[string]string{{"id": "mara", "voice": "soft", "delivery": "Warm and conversational."}}}
	w := request(t, h, "POST", "/v1/channels/ai-tech/voice-auditions", body, 200)
	var audition struct {
		URL         string `json:"url"`
		Description string `json:"description"`
	}
	json.Unmarshal(w.Body.Bytes(), &audition)
	if audition.Description != "Human-scripted voice audition" || speech.calls.Load() != 1 {
		t.Fatal("audition was not labeled or rendered")
	}
	request(t, h, "POST", "/v1/channels/ai-tech/voice-auditions", body, 200)
	request(t, h, "HEAD", audition.URL, nil, 200)
	r := httptest.NewRequest("GET", "http://127.0.0.1:8768"+audition.URL, nil)
	r.Header.Set("Range", "bytes=0-43")
	rangeResponse := httptest.NewRecorder()
	h.ServeHTTP(rangeResponse, r)
	if rangeResponse.Code != 206 || rangeResponse.Header().Get("ETag") == "" || !expectedRecordingContainer(rangeResponse.Body.Bytes(), 24000) {
		t.Fatal("audition cannot play or seek")
	}
	request(t, h, "GET", "/v1/voice-auditions/not-a-hash/audio", nil, 404)
	if speech.calls.Load() != 1 {
		t.Fatal("cached audition or GET synthesized again")
	}
	current, _ := s.Store.LatestShow(context.Background(), "ai-tech")
	if current.ID != old.ID || s.Producer.SnapshotChannel().Hosts[0].Voice != "marin" {
		t.Fatal("audition changed station settings or show")
	}
	history := request(t, h, "GET", "/v1/listeners/audition/history", nil, 200)
	if history.Body.String() != "[]\n" {
		t.Fatal("audition counted as listening")
	}
}
