package audio_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type modelAudioTransport func(*http.Request) (*http.Response, error)

func (transport modelAudioTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func TestModelSwitchRetainsSharedSpeechTurnsMetadataAndExactHistoricalCache(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "model-audio.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	started, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	models := []string{}
	client := &http.Client{Transport: modelAudioTransport(func(request *http.Request) (*http.Response, error) {
		var payload struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			return nil, err
		}
		mu.Lock()
		models = append(models, payload.Model)
		count := len(models)
		mu.Unlock()
		if count == 1 {
			close(started)
			select {
			case <-release:
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(make([]byte, 4800))), Request: request}, nil
	})}
	config := providers.Config{TextProvider: "preview", SpeechProvider: "openai", SpeechModel: "fixture-old-speech", OpenAIKey: "fixture"}
	registry := providers.NewRegistry()
	writer, speech, err := registry.Build(config, client)
	if err != nil {
		t.Fatal(err)
	}
	state := providers.InitialModelState(writer.Info(), speech.Info())
	settings := providers.ModelSettings{Revision: 1, Text: state.Text, Speech: state.Speech}
	runtime, err := providers.NewRuntime(registry, config, client, db, nil, settings, state)
	if err != nil {
		t.Fatal(err)
	}
	manager := &audio.Manager{Dir: t.TempDir(), Models: runtime, Speech: speech}
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "model-shared-segment", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "First fixture turn"}, {HostID: hosts[1].ID, Text: "Second fixture turn"}}}
	pinned := runtime.Pin(usage.WithScope(ctx, "ai-tech", segment.ID, "story_audio"))
	waiter, cancel := context.WithCancel(pinned)
	first := make(chan error, 1)
	go func() { _, err := manager.RenderSegment(waiter, segment, hosts); first <- err }()
	await(t, started)
	newPair, err := runtime.Prepare(state.Text, providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAISpeechModel})
	if err != nil {
		t.Fatal(err)
	}
	state, err = state.WithSelections(state.Text, providers.Selection(newPair.Speech.Info()), newPair.Speech.Info())
	if err != nil {
		t.Fatal(err)
	}
	runtime.Publish(2, newPair, state.SpeechIdentities)
	secondAsset, secondError := make(chan audio.Asset, 1), make(chan error, 1)
	go func() {
		asset, err := manager.RenderSegment(pinned, segment, hosts)
		secondAsset <- asset
		secondError <- err
	}()
	cancel()
	if err := await(t, first); !errors.Is(err, context.Canceled) {
		t.Fatal("departing listener did not cancel its wait", err)
	}
	close(release)
	asset, err := await(t, secondAsset), await(t, secondError)
	if err != nil || asset.Provider.Model != "fixture-old-speech" {
		t.Fatal("in-flight speech metadata changed", asset, err)
	}
	deadline, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if err := manager.Wait(deadline); err != nil {
		t.Fatal("shared manager did not drain", err)
	}
	mu.Lock()
	captured := append([]string(nil), models...)
	mu.Unlock()
	if len(captured) != 2 || captured[0] != "fixture-old-speech" || captured[1] != captured[0] {
		t.Fatal("switch duplicated shared job or changed a later turn", captured)
	}
	events, err := db.UsageEvents(ctx, time.Time{}, "")
	if err != nil || len(events) != 2 {
		t.Fatal("missing scoped speech attempts", events, err)
	}
	for _, event := range events {
		if event.Model != "fixture-old-speech" || event.Stage != "story_audio" || event.StationID != "ai-tech" {
			t.Fatal("speech scope or model changed", event)
		}
	}
	if cached, err := manager.RenderSegment(ctx, segment, hosts); err != nil || cached.Key != asset.Key {
		t.Fatal("model switch lost complete recording", cached, err)
	}
	uncached := segment
	uncached.ID = "new-model-segment"
	uncached.Turns = []domain.Turn{{HostID: hosts[0].ID, Text: "A newly prepared story"}}
	newAsset, err := manager.RenderSegment(ctx, uncached, hosts)
	if err != nil || newAsset.Provider.Model != providers.DefaultOpenAISpeechModel {
		t.Fatal("new job retained obsolete speech provider", newAsset, err)
	}
	if _, err := manager.SegmentAssetContext(ctx, uncached, hosts, asset.Key); !errors.Is(err, audio.ErrNotReady) {
		t.Fatal("pinned key crossed scripts", err)
	}
	changed := append([]domain.Host(nil), hosts...)
	changed[0].Voice = "unsupported-voice"
	if _, err := manager.SegmentAssetContext(ctx, segment, changed, asset.Key); !errors.Is(err, audio.ErrNotReady) {
		t.Fatal("historical lookup crossed casts", err)
	}
	mu.Lock()
	beforeInvalid := len(models)
	mu.Unlock()
	if _, err := manager.RenderSegment(ctx, uncached, changed); !errors.Is(err, providers.ErrVoiceIncompatible) {
		t.Fatal("unsupported historical cast reached transport", err)
	}
	mu.Lock()
	afterInvalid := len(models)
	mu.Unlock()
	if afterInvalid != beforeInvalid {
		t.Fatal("invalid voices billed transport")
	}
	none, err := runtime.Prepare(state.Text, providers.ModelSelection{Provider: "none"})
	if err != nil {
		t.Fatal(err)
	}
	state, err = state.WithSelections(state.Text, providers.Selection(none.Speech.Info()), none.Speech.Info())
	if err != nil {
		t.Fatal(err)
	}
	settings = providers.ModelSettings{Revision: 3, Text: state.Text, Speech: state.Speech}
	restored, err := providers.NewRuntime(registry, config, client, db, nil, settings, state)
	if err != nil {
		t.Fatal(err)
	}
	reopened := &audio.Manager{Dir: manager.Dir, Models: restored}
	if historical, err := reopened.SegmentAssetContext(ctx, segment, hosts, asset.Key); err != nil || historical.Key != asset.Key || historical.Provider != asset.Provider {
		t.Fatal("restored disabled provider lost exact history", historical, err)
	}
}
