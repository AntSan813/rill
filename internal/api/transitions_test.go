package api_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

const fixtureSegue = "From benchmarks, we turn to university research and its practical questions."

type segueWriter struct {
	calls   atomic.Int32
	started chan usage.Operation
	release chan struct{}
	invalid bool
}

func (p *segueWriter) Info() providers.Info {
	return providers.Info{Name: "segue-fixture", Model: "short-line", Mode: "generated"}
}
func (p *segueWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	p.calls.Add(1)
	if p.started != nil {
		p.started <- usage.Scope(ctx)
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	brief, ok := request.Input.(editorial.TransitionBrief)
	if !ok || request.Task != "transition_dialogue" || request.MaxOutputTokens != 512 || !json.Valid(request.Schema) {
		return nil, errors.New("invalid provider-neutral segue request")
	}
	text := fixtureSegue
	if p.invalid {
		text = strings.Repeat("university research ", 20)
	}
	return json.Marshal(editorial.TransitionDialogue{HostID: brief.Host.ID, Text: text})
}

type segueSpeech struct {
	calls    atomic.Int32
	fail     atomic.Bool
	requests chan providers.SpeechRequest
	scopes   chan usage.Operation
	seconds  int
}

func (p *segueSpeech) Info() providers.Info {
	return providers.Info{Name: "segue-fixture", Model: "short-speech", Mode: "generated"}
}
func (p *segueSpeech) Synthesize(ctx context.Context, request providers.SpeechRequest) (providers.Audio, error) {
	p.calls.Add(1)
	if p.fail.Load() {
		return providers.Audio{}, providers.ErrUnavailable
	}
	if p.requests != nil {
		p.requests <- request
	}
	if p.scopes != nil {
		p.scopes <- usage.Scope(ctx)
	}
	bytes := 4800
	if p.seconds > 0 {
		bytes = 48000 * p.seconds
	}
	return providers.Audio{PCM: make([]byte, bytes), SampleRate: 24000, Channels: 1}, nil
}

func publishedTransition(t *testing.T, s *api.Server, stationID string, legacyCast bool) (domain.Show, []domain.Segment, string) {
	t.Helper()
	ctx := context.Background()
	station, err := s.Store.Channel(ctx, stationID)
	if err != nil {
		t.Fatal(err)
	}
	articles := []domain.Article{
		{URL: "https://example.com/segue-benchmarks", Publisher: "Fixture", Title: "Model benchmarks compare compact inference setups", Excerpt: "A bounded evaluation is described.", PublishedAt: now.Add(-time.Hour)},
		{URL: "https://example.com/segue-robotics", Publisher: "Fixture", Title: "University research explores robotics evaluation methods", Excerpt: "Researchers discuss the evaluation methods.", PublishedAt: now.Add(-2 * time.Hour)},
	}
	if _, err = s.Store.Import(ctx, articles, now); err != nil {
		t.Fatal(err)
	}
	stories, err := s.Store.Stories(ctx)
	if err != nil || len(stories) != 2 {
		t.Fatal("segue fixture lost distinct stories", err)
	}
	cast := append([]domain.Host{}, station.Hosts...)
	cast[0].Name, cast[0].Delivery = "Mara published", "Measured, with room for the topic."
	cast[1].Name, cast[1].Delivery = "Jules published", "Curious, without a hurried introduction."
	show := domain.Show{ID: domain.Hash("segue-show", stationID), ChannelID: stationID, CreatedAt: now, Hosts: cast}
	segments := []domain.Segment{}
	for i, story := range stories {
		segment := domain.Segment{ID: domain.Hash("segue-story", stationID, story.ID), ChannelID: stationID, CacheKey: domain.Hash("segue-cache", stationID, story.ID), StoryID: story.ID, StoryVersion: story.Version, Title: story.Title, CreatedAt: now, Hosts: cast, Sources: story.Sources, Turns: []domain.Turn{{HostID: cast[0].ID, Kind: "commentary", Text: story.Summary}, {HostID: cast[1].ID, Kind: "question", Text: "What are the practical implications?"}}}
		if legacyCast {
			segment.Hosts = nil
		}
		segments = append(segments, segment)
		show.Items = append(show.Items, domain.ShowItem{Position: i, SegmentID: segment.ID, StoryID: story.ID, Title: story.Title})
	}
	if err = s.Store.Publish(ctx, show, segments); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/v1/channels/%s/transitions/%s/%s/0/audio", stationID, segments[0].ID, segments[1].ID)
	return show, segments, path
}

func transitionAwait[T any](t *testing.T, channel <-chan T) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("segue work did not finish")
		var zero T
		return zero
	}
}

func asyncTransition(h http.Handler, ctx context.Context, actor, path string) <-chan *httptest.ResponseRecorder {
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8768"+path, strings.NewReader("{}")).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-FinalFM-Listener", actor)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		result <- w
	}()
	return result
}

type segueResponse struct {
	Audio    audio.Asset `json:"audio"`
	URL      string      `json:"url"`
	Text     string      `json:"text"`
	HostID   string      `json:"host_id"`
	HostName string      `json:"host_name"`
}

func decodeSegue(t *testing.T, w *httptest.ResponseRecorder) segueResponse {
	t.Helper()
	var value segueResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &value) != nil || value.Audio.Key == "" || value.Text != fixtureSegue || !strings.Contains(value.URL, "?key=") {
		t.Fatalf("bad prepared segue: %d %s", w.Code, w.Body.String())
	}
	return value
}

func TestTransitionSharingCancellationAndPersistentCacheKeepPublishedHistory(t *testing.T) {
	speech := &segueSpeech{requests: make(chan providers.SpeechRequest, 2), scopes: make(chan usage.Operation, 2)}
	s, h := setup(t, speech)
	writer := &segueWriter{started: make(chan usage.Operation, 4), release: make(chan struct{})}
	s.Producer.Text = writer
	show, segments, path := publishedTransition(t, s, "ai-tech", false)
	before := domain.JSONHash(segments)
	request(t, h, http.MethodHead, path, nil, 409)
	request(t, h, http.MethodGet, path, nil, 409)
	if writer.calls.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("missing read prepared a host segue")
	}
	ctx, cancel := context.WithCancel(context.Background())
	first := asyncTransition(h, ctx, "alice", path)
	writeScope := transitionAwait(t, writer.started)
	if writeScope.StationID != "ai-tech" || writeScope.Stage != "transition_dialogue" || writeScope.ResourceID == "" {
		t.Fatal("writer lost segue attribution")
	}
	cancel()
	if response := transitionAwait(t, first); response.Code != 504 {
		t.Fatal("departing caller kept waiting", response.Code)
	}
	results := []<-chan *httptest.ResponseRecorder{}
	for range 8 {
		results = append(results, asyncTransition(h, context.Background(), "alice", path))
	}
	close(writer.release)
	var saved segueResponse
	for _, result := range results {
		value := decodeSegue(t, transitionAwait(t, result))
		if saved.Audio.Key != "" && saved.Audio.Key != value.Audio.Key {
			t.Fatal("listeners received different shared WAVs")
		}
		saved = value
	}
	request(t, h, http.MethodPost, path, map[string]any{}, 200)
	if writer.calls.Load() != 1 || speech.calls.Load() != 1 {
		t.Fatal("concurrent/canceled listeners duplicated providers")
	}
	speechScope := transitionAwait(t, speech.scopes)
	if speechScope.StationID != "ai-tech" || speechScope.Stage != "transition_audio" || speechScope.ResourceID != writeScope.ResourceID {
		t.Fatal("speech lost the same station/segue identity")
	}
	spoken := transitionAwait(t, speech.requests)
	if spoken.Voice != show.Hosts[0].Voice || !strings.Contains(spoken.Instructions, show.Hosts[0].Delivery) || saved.HostName != show.Hosts[0].Name {
		t.Fatal("segue did not use the upcoming immutable cast")
	}
	head := request(t, h, http.MethodHead, path, nil, 200)
	if head.Header().Get("Content-Location") != saved.URL {
		t.Fatal("cached HEAD did not pin its exact recording URL")
	}
	// A new manager and writer simulate the relevant process restart boundary.
	newWriter, newSpeech := &segueWriter{}, &segueSpeech{}
	s.Producer.Text = newWriter
	restarted := &api.Server{Store: s.Store, Producer: s.Producer, Audio: &audio.Manager{Dir: s.Audio.Dir, Speech: newSpeech}, Now: s.Now}
	decodeSegue(t, request(t, restarted.Handler(), http.MethodPost, path, map[string]any{}, 200))
	if newWriter.calls.Load() != 0 || newSpeech.calls.Load() != 0 {
		t.Fatal("restart lost the persisted script or recording")
	}
	current, _ := s.Store.LatestShow(context.Background(), "ai-tech")
	stored := []domain.Segment{}
	for _, segment := range segments {
		value, err := s.Store.Segment(context.Background(), segment.ID)
		if err != nil {
			t.Fatal(err)
		}
		stored = append(stored, value)
	}
	history, err := s.Store.History(context.Background(), "alice")
	if err != nil || len(history) != 0 || current.ID != show.ID || domain.JSONHash(stored) != before {
		t.Fatal("segue modified published stories, queue or listener history")
	}
}

func TestTransitionPrivateNativeReadsMembershipAndPublishedCast(t *testing.T) {
	speech := &segueSpeech{requests: make(chan providers.SpeechRequest, 3)}
	s, h := setup(t, speech)
	s.Producer.Text = &segueWriter{}
	sources, topics := stationCatalog(t, s)
	station := newStation(t, h, "alice", "private", "Private segue", []string{sources[0].ID}, []string{topics["Research"].ID})
	show, segments, path := publishedTransition(t, s, station.ID, true)
	_, foreign, _ := publishedTransition(t, s, "ai-tech", false)
	wrong := strings.Replace(path, segments[1].ID, foreign[1].ID, 1)
	actorRequest(t, h, "alice", http.MethodPost, wrong, map[string]any{}, 404)
	actorRequest(t, h, "bob", http.MethodPost, path, map[string]any{}, 404)
	request(t, h, http.MethodPost, path+"?listener=alice", map[string]any{}, 404)
	request(t, h, http.MethodHead, path+"?listener=alice", nil, 409)
	// Change saved station settings after publication. Legacy cast resolution
	// must still use the original manifest, including personality and delivery.
	station.Hosts[0].Name, station.Hosts[0].Voice = "Different current host", "Puck"
	if _, err := s.Store.SaveChannel(context.Background(), station, station.SettingsVersion); err != nil {
		t.Fatal(err)
	}
	prepared := decodeSegue(t, actorRequest(t, h, "alice", http.MethodPost, path, map[string]any{}, 200))
	if spoken := transitionAwait(t, speech.requests); spoken.Voice != show.Hosts[0].Voice || !strings.Contains(spoken.Instructions, show.Hosts[0].Delivery) || prepared.HostName != show.Hosts[0].Name {
		t.Fatal("a settings draft replaced the historical segue cast")
	}
	otherVariant := strings.Replace(path, "/0/audio", "/1/audio", 1)
	second := decodeSegue(t, actorRequest(t, h, "alice", http.MethodPost, otherVariant, map[string]any{}, 200))
	if second.HostID != show.Hosts[1].ID || second.Audio.Key == prepared.Audio.Key {
		t.Fatal("the second finite variant did not retain its selected published host")
	}
	actorRequest(t, h, "alice", http.MethodPost, strings.Replace(path, "/0/audio", "/2/audio", 1), map[string]any{}, 400)
	server := httptest.NewServer(h)
	defer server.Close()
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		for _, actor := range []string{"alice", "bob", ""} {
			url := server.URL + prepared.URL
			if actor != "" {
				url += "&listener=" + actor
			}
			r, _ := http.NewRequest(method, url, nil)
			response, err := server.Client().Do(r)
			if err != nil {
				t.Fatal(err)
			}
			body, readErr := io.ReadAll(response.Body)
			response.Body.Close()
			want := 404
			if actor == "alice" {
				want = 200
			}
			if readErr != nil || response.StatusCode != want || want == 200 && (response.Header.Get("Content-Location") != prepared.URL || method == http.MethodGet && !expectedRecordingContainer(body, 24000) || method == http.MethodHead && len(body) != 0) {
				t.Fatal("private native recording lost actor/cache/HEAD semantics", response.StatusCode)
			}
		}
	}
	// Pinned URLs remain readable when provider configuration changes. The
	// current-provider path cannot silently describe that earlier recording.
	s.Producer.Text = providers.Preview{}
	s.Audio.Speech = providers.DisabledSpeech{}
	reconfigured := &api.Server{Store: s.Store, Producer: s.Producer, Audio: s.Audio, Now: s.Now}
	reconfiguredHandler := reconfigured.Handler()
	request(t, reconfiguredHandler, http.MethodHead, prepared.URL+"&listener=alice", nil, 200)
	request(t, reconfiguredHandler, http.MethodHead, path+"?listener=alice", nil, 409)
	wrongKey := strings.Replace(path, segments[1].ID, foreign[1].ID, 1) + "?" + strings.Split(prepared.URL, "?")[1] + "&listener=alice"
	request(t, reconfiguredHandler, http.MethodHead, wrongKey, nil, 404)
}

func TestInvalidTransitionAndOversizedSpeechConsumeTheirVariantWithoutRetrying(t *testing.T) {
	for _, scenario := range []string{"long line", "long speech", "preview", "disabled speech"} {
		t.Run(scenario, func(t *testing.T) {
			speech := &segueSpeech{}
			s, h := setup(t, speech)
			writer := &segueWriter{invalid: scenario == "long line"}
			s.Producer.Text = writer
			_, _, path := publishedTransition(t, s, "ai-tech", false)
			status := 422
			switch scenario {
			case "long speech":
				speech.seconds = 13
			case "preview":
				s.Producer.Text = providers.Preview{}
				status = 503
			case "disabled speech":
				s.Audio.Speech = providers.DisabledSpeech{}
				status = 503
			}
			for range 3 {
				request(t, h, http.MethodPost, path, map[string]any{}, status)
				request(t, h, http.MethodHead, path, nil, 409)
			}
			wantText, wantSpeech := int32(1), int32(0)
			if scenario == "long speech" {
				wantSpeech = 1
			}
			if status == 503 {
				wantText = 0
			}
			if writer.calls.Load() != wantText || speech.calls.Load() != wantSpeech {
				t.Fatal("unavailable/rejected segue repeatedly attempted providers", writer.calls.Load(), speech.calls.Load())
			}
		})
	}
}

func TestTransitionShutdownAndOriginalDeadlineDrainTheWholePreparation(t *testing.T) {
	for _, scenario := range []string{"shutdown", "deadline"} {
		t.Run(scenario, func(t *testing.T) {
			speech := &segueSpeech{}
			s, h := setup(t, speech)
			writer := &segueWriter{started: make(chan usage.Operation, 1), release: make(chan struct{})}
			s.Producer.Text = writer
			_, _, path := publishedTransition(t, s, "ai-tech", false)
			lifecycle, stop := context.WithCancel(context.Background())
			defer stop()
			s.Audio.Context = lifecycle
			requestCtx := context.Background()
			if scenario == "deadline" {
				var cancel context.CancelFunc
				requestCtx, cancel = context.WithTimeout(requestCtx, 150*time.Millisecond)
				defer cancel()
			}
			result := asyncTransition(h, requestCtx, "alice", path)
			transitionAwait(t, writer.started)
			if scenario == "shutdown" {
				stop()
			}
			if response := transitionAwait(t, result); response.Code != 504 {
				t.Fatal("canceled preparation survived its lifecycle/deadline", response.Code)
			}
			drain, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := s.Audio.Wait(drain); err != nil || speech.calls.Load() != 0 || writer.calls.Load() != 1 {
				t.Fatal("shared preparation failed to drain before store shutdown", err)
			}
			request(t, h, http.MethodHead, path, nil, 409)
		})
	}
}

func TestTransitionSpeechRetryReusesSavedValidatedText(t *testing.T) {
	speech := &segueSpeech{}
	speech.fail.Store(true)
	s, h := setup(t, speech)
	writer := &segueWriter{}
	s.Producer.Text = writer
	_, _, path := publishedTransition(t, s, "ai-tech", false)
	request(t, h, http.MethodPost, path, map[string]any{}, 503)
	request(t, h, http.MethodHead, path, nil, 409)
	speech.fail.Store(false)
	decodeSegue(t, request(t, h, http.MethodPost, path, map[string]any{}, 200))
	if writer.calls.Load() != 1 || speech.calls.Load() != 2 {
		t.Fatal("speech retry regenerated the validated line")
	}
}

func TestTransitionProviderAdaptersRecordExactStationStagesAndBoundWriterOutput(t *testing.T) {
	var textCalls, speechCalls atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Contents         []struct{ Parts []struct{ Text string } }
			GenerationConfig struct{ MaxOutputTokens int }
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Contents) != 1 {
			t.Error("invalid fixture adapter payload")
		}
		if strings.Contains(r.URL.Path, "tts") {
			speechCalls.Add(1)
			if len(body.Contents[0].Parts) != 1 || body.Contents[0].Parts[0].Text != fixtureSegue {
				t.Error("segue speech was not the exact validated line")
			}
			raw := make([]byte, 52)
			copy(raw, "RIFF")
			binary.LittleEndian.PutUint32(raw[4:8], 44)
			copy(raw[8:], "WAVEfmt ")
			binary.LittleEndian.PutUint32(raw[16:20], 16)
			binary.LittleEndian.PutUint16(raw[20:22], 1)
			binary.LittleEndian.PutUint16(raw[22:24], 1)
			binary.LittleEndian.PutUint32(raw[24:28], 24000)
			binary.LittleEndian.PutUint32(raw[28:32], 48000)
			binary.LittleEndian.PutUint16(raw[32:34], 2)
			binary.LittleEndian.PutUint16(raw[34:36], 16)
			copy(raw[36:], "data")
			binary.LittleEndian.PutUint32(raw[40:44], 8)
			json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]any{"inlineData": map[string]string{"mimeType": "audio/wav", "data": base64.StdEncoding.EncodeToString(raw)}}}}}}, "usageMetadata": map[string]int{"promptTokenCount": 6, "candidatesTokenCount": 4}})
			return
		}
		if textCalls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"error":"temporary local fixture failure"}`))
			return
		}
		if body.GenerationConfig.MaxOutputTokens != 512 {
			t.Error("segue writer retained the full conversation output budget")
		}
		var brief editorial.TransitionBrief
		if len(body.Contents[0].Parts) != 1 || json.Unmarshal([]byte(body.Contents[0].Parts[0].Text), &brief) != nil {
			t.Error("writer lost grounded published context")
		}
		line, _ := json.Marshal(editorial.TransitionDialogue{HostID: brief.Host.ID, Text: fixtureSegue})
		json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]string{"text": string(line)}}}}}, "usageMetadata": map[string]int{"promptTokenCount": 15, "candidatesTokenCount": 10}})
	}))
	defer fixture.Close()
	text, speech, err := providers.NewRegistry().Build(providers.Config{TextProvider: "gemini", SpeechProvider: "gemini", TextModel: "gemini-segue-fixture", SpeechModel: "gemini-segue-tts", GeminiKey: "fixture", GeminiBaseURL: fixture.URL}, fixture.Client())
	if err != nil {
		t.Fatal(err)
	}
	s, h := setup(t, speech)
	s.Producer.Text = text
	providers.RecordUsage(text, s.Store)
	providers.RecordUsage(speech, s.Store)
	sources, topics := stationCatalog(t, s)
	station := newStation(t, h, "alice", "private", "Metered segue", []string{sources[0].ID}, []string{topics["Research"].ID})
	actorRequest(t, h, "alice", http.MethodPatch, "/v1/channels/"+station.ID+"/hosts", map[string]any{
		"settings_version": station.SettingsVersion,
		"hosts": []map[string]string{
			{"id": station.Hosts[0].ID, "voice": "Sulafat", "delivery": station.Hosts[0].Delivery},
			{"id": station.Hosts[1].ID, "voice": "Puck", "delivery": station.Hosts[1].Delivery},
		},
	}, 200)
	_, _, path := publishedTransition(t, s, station.ID, false)
	prepared := decodeSegue(t, actorRequest(t, h, "alice", http.MethodPost, path, map[string]any{}, 200))
	actorRequest(t, h, "alice", http.MethodPost, path, map[string]any{}, 200)
	actorRequest(t, h, "alice", http.MethodHead, prepared.URL, nil, 200)
	events, err := s.Store.UsageEvents(context.Background(), time.Time{}, "")
	if err != nil || len(events) != 3 || textCalls.Load() != 2 || speechCalls.Load() != 1 {
		t.Fatal("cache/read made untracked or duplicate provider attempts", len(events), err)
	}
	stages, resource := map[string]bool{}, events[0].ResourceID
	failed, retried := false, false
	for _, event := range events {
		stages[event.Stage] = true
		if event.StationID != station.ID || event.ResourceID != resource || event.ResourceID == "" {
			t.Fatalf("segue usage did not retain its exact private station: %+v", event)
		}
		if event.HTTPStatus == 503 {
			failed = event.Stage == "transition_dialogue" && event.Attempt == 1 && event.Tokens == nil
		} else if event.HTTPStatus != 200 || event.Tokens == nil {
			t.Fatal("successful fixture attempt lost response usage")
		} else if event.Stage == "transition_dialogue" {
			retried = event.Attempt == 2
		}
	}
	if !stages["transition_dialogue"] || !stages["transition_audio"] || !failed || !retried {
		t.Fatal("vendor transport overwrote contextual segue stages")
	}
}
