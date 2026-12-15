package api_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/audio/audiotest"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type recordingSpeech struct{ calls atomic.Int32 }

func (p *recordingSpeech) Info() providers.Info {
	return providers.Info{Name: "recording-fixture", Model: "dialogue", Mode: "generated"}
}
func (p *recordingSpeech) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	panic("fixture expects one complete conversation")
}
func (p *recordingSpeech) SynthesizeDialogue(context.Context, providers.DialogueSpeechRequest) (providers.Audio, error) {
	p.calls.Add(1)
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

func TestStationSpeechIsDemandOnlyAndSavedRecordingsAreShared(t *testing.T) {
	provider := &recordingSpeech{}
	s, handler := setup(t, provider)
	articles := []domain.Article{
		{URL: "https://example.com/a", Publisher: "Example", Title: "A fictional research announcement", PublishedAt: now.Add(-time.Hour)},
		{URL: "https://example.com/b", Publisher: "Example", Title: "A separate technology event", PublishedAt: now.Add(-time.Hour)},
	}
	request(t, handler, "POST", "/v1/sources/import", map[string]any{"articles": articles}, 200)
	w := preparedRequest(t, s, handler, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 2}, 200)
	var show domain.Show
	if err := json.Unmarshal(w.Body.Bytes(), &show); err != nil || len(show.Items) != 2 {
		t.Fatal("expected two scripted segments", err)
	}
	first := "/v1/segments/" + show.Items[0].SegmentID + "/audio"
	second := "/v1/segments/" + show.Items[1].SegmentID + "/audio"
	bridge := "/v1/shows/" + show.ID + "/bridges/0/audio"
	for _, path := range []string{"/v1/channels", "/v1/stories", "/v1/admin/pipeline", "/v1/shows/" + show.ID} {
		request(t, handler, "GET", path, nil, 200)
	}
	for _, path := range []string{first, second} {
		request(t, handler, "GET", path, nil, 409)
		request(t, handler, "HEAD", path, nil, 409)
	}
	request(t, handler, "HEAD", bridge, nil, 404)
	if provider.calls.Load() != 0 {
		t.Fatal("scripts or metadata inspection eagerly generated speech")
	}
	// The first listener requests the active story. Another listener sees the
	// same recording; the unrelated story and handoff remain unvoiced.
	request(t, handler, "POST", first, map[string]any{}, 200)
	request(t, handler, "GET", first, nil, 200)
	request(t, handler, "POST", first, map[string]any{}, 200)
	request(t, handler, "HEAD", first, nil, 200)
	request(t, handler, "HEAD", second, nil, 409)
	request(t, handler, "HEAD", bridge, nil, 404)
	if provider.calls.Load() != 1 {
		t.Fatal("later listener or unread queue consumed speech")
	}
	next := preparedRequest(t, s, handler, "POST", "/v1/channels/ai-tech/produce", map[string]any{"exclude_story_ids": []string{show.Items[0].StoryID}}, 200)
	var continued domain.Show
	if err := json.Unmarshal(next.Body.Bytes(), &continued); err != nil || len(continued.Items) != 1 || continued.Items[0].SegmentID != show.Items[1].SegmentID {
		t.Fatal("continuation did not retain the next saved conversation", err)
	}
	if provider.calls.Load() != 1 {
		t.Fatal("refilling the script queue consumed speech")
	}
	request(t, handler, "POST", second, map[string]any{}, 200)
	request(t, handler, "POST", second, map[string]any{}, 200)
	if provider.calls.Load() != 2 {
		t.Fatal("the requested next story was not recorded once")
	}
}

// toneSpeech voices a conversation as tone bursts with short pauses, so the
// voice map has speech and handoffs to find.
type toneSpeech struct{ calls atomic.Int32 }

func (p *toneSpeech) Info() providers.Info {
	return providers.Info{Name: "tone-fixture", Model: "dialogue", Mode: "generated"}
}
func (p *toneSpeech) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	panic("fixture expects one complete conversation")
}
func (p *toneSpeech) SynthesizeDialogue(_ context.Context, request providers.DialogueSpeechRequest) (providers.Audio, error) {
	p.calls.Add(1)
	pcm := []byte{}
	for i := range request.Turns {
		for n := 0; n < 24000; n++ {
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(12000*math.Sin(2*math.Pi*220*float64(n)/24000))))
		}
		if i+1 < len(request.Turns) {
			pcm = append(pcm, make([]byte, 24000*2*200/1000)...)
		}
	}
	return providers.Audio{PCM: pcm, SampleRate: 24000, Channels: 1}, nil
}

func TestSegmentVoiceMapDescribesTheSavedRecordingWithoutVoicingIt(t *testing.T) {
	provider := &toneSpeech{}
	s, handler := setup(t, provider)
	request(t, handler, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{{URL: "https://example.com/a", Publisher: "Example", Title: "A fictional research announcement", PublishedAt: now.Add(-time.Hour)}}}, 200)
	w := preparedRequest(t, s, handler, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 200)
	var show domain.Show
	if err := json.Unmarshal(w.Body.Bytes(), &show); err != nil || len(show.Items) != 1 {
		t.Fatal("expected one scripted segment", err)
	}
	segment, err := s.Store.Segment(context.Background(), show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/segments/" + segment.ID
	request(t, handler, "GET", path+"/voice-map", nil, 409)
	if provider.calls.Load() != 0 {
		t.Fatal("asking for a voice map voiced the script")
	}
	var rendered struct {
		URL   string      `json:"url"`
		Audio audio.Asset `json:"audio"`
	}
	if err := json.Unmarshal(request(t, handler, "POST", path+"/audio", map[string]any{}, 200).Body.Bytes(), &rendered); err != nil || rendered.URL == "" {
		t.Fatal("recording response lost its exact URL", err)
	}
	recordingEntries, err := os.ReadDir(s.Audio.Dir)
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		FrameMilliseconds int   `json:"frame_ms"`
		Levels            []int `json:"levels"`
		Turns             []struct {
			HostID     string `json:"host_id"`
			Start, End float64
		} `json:"turns"`
	}
	mapPath := path + "/voice-map?key=" + rendered.URL[len(path+"/audio?key="):]
	for range 2 {
		w = request(t, handler, "GET", mapPath, nil, 200)
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		if value.FrameMilliseconds != 50 || len(value.Levels) == 0 || len(value.Turns) != len(segment.Turns) {
			t.Fatalf("voice map lost its shape: %d levels, %d turns for %d script turns", len(value.Levels), len(value.Turns), len(segment.Turns))
		}
		for i, turn := range value.Turns {
			if turn.HostID != segment.Turns[i].HostID || turn.End < turn.Start || i > 0 && turn.Start != value.Turns[i-1].End {
				t.Fatalf("turn %d does not follow the script in order: %+v", i, value.Turns)
			}
		}
	}
	if provider.calls.Load() != 1 || w.Header().Get("ETag") == "" {
		t.Fatal("the voice map voiced again or lost its recording identity")
	}
	r := httptest.NewRequest("GET", "http://127.0.0.1:8768"+mapPath, nil)
	r.Header.Set("If-None-Match", w.Header().Get("ETag"))
	cached := httptest.NewRecorder()
	handler.ServeHTTP(cached, r)
	if cached.Code != 304 || cached.Body.Len() != 0 {
		t.Fatalf("a cached voice map was sent again: %d", cached.Code)
	}
	// Complete dialogue also retains its final-input PCM in the existing turns
	// subdirectory. Reading a voice map must not add or alter the file layout.
	entries, err := os.ReadDir(s.Audio.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 || len(entries) != len(recordingEntries) || rendered.Audio.Key == "" {
		t.Fatalf("voice map changed the recording's media/metadata pair: %d entries", len(entries))
	}
	suffix, _ := audiotest.StoredFormat(audio.WriteOpusRecordings, rendered.Audio.SampleRate)
	for i, entry := range entries {
		if entry.Name() != recordingEntries[i].Name() || entry.IsDir() != recordingEntries[i].IsDir() {
			t.Fatal("voice-map read changed the recording directory")
		}
		if entry.Name() == "turns" && entry.IsDir() {
			continue
		}
		if entry.Name() != rendered.Audio.Key+suffix && entry.Name() != rendered.Audio.Key+".json" {
			t.Fatalf("the voice map left %s in the recordings directory", entry.Name())
		}
	}
}
