package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

const modelSettingsPath = "/v1/admin/settings/models"

type modelResponse struct {
	Settings providers.ModelSettings `json:"settings"`
	Active   struct {
		Text   providers.Info                   `json:"text"`
		Speech providers.Info                   `json:"speech"`
		Roles  map[domain.AIRole]providers.Info `json:"roles"`
	} `json:"active"`
	Catalog struct {
		Text   []providers.ModelChoice `json:"text"`
		Speech []struct {
			providers.SpeechModelChoice
			Compatibility providers.VoiceCompatibility `json:"voice_compatibility"`
		} `json:"speech"`
	} `json:"catalog"`
	ReadinessScope string `json:"readiness_scope"`
	AppliesTo      string `json:"applies_to"`
	Roles          []struct {
		ID               domain.AIRole `json:"id"`
		CoreInstructions string        `json:"core_instructions"`
	} `json:"roles"`
}

func modelUpdate(revision int64, text, speech providers.ModelSelection, acknowledge bool) any {
	return map[string]any{"revision": revision, "text": text, "speech": speech, "allow_incompatible_voices": acknowledge}
}

func decodeModels(t *testing.T, response *httptest.ResponseRecorder) modelResponse {
	t.Helper()
	var value modelResponse
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil || value.Settings.Revision < 1 || value.ReadinessScope != "local_configuration" || value.AppliesTo != "new_jobs" || response.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("invalid model settings response", response.Body.String(), err)
	}
	return value
}

func attachModelRuntime(t *testing.T, s *api.Server, config providers.Config, client *http.Client) *providers.Runtime {
	t.Helper()
	registry := providers.NewRegistry()
	text, speech, err := registry.Build(config, client)
	if err != nil {
		t.Fatal(err)
	}
	settings, state, err := s.Store.InitializeModelSettings(context.Background(), text.Info(), speech.Info(), now)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := providers.NewRuntime(registry, config, client, s.Store, s.Production, settings, state)
	if err != nil {
		t.Fatal(err)
	}
	s.Models, s.Producer.Models, s.Audio.Models = runtime, runtime, runtime
	return runtime
}

func TestModelSettingsLocalCatalogCASAuditAndNoGeneration(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	channel := s.Producer.SnapshotChannel()
	channel.Hosts[0].Voice, channel.Hosts[1].Voice = "Sulafat", "Puck"
	channel, err := s.Store.SaveChannel(context.Background(), channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	s.Producer.SetChannel(channel)
	var calls atomic.Int32
	client := &http.Client{Transport: productionTransport(func(request *http.Request) (*http.Response, error) {
		if request.Method != http.MethodGet {
			calls.Add(1)
		}
		return nil, errors.New("no generation authorized in settings fixture")
	})}
	runtime := attachModelRuntime(t, s, providers.Config{TextProvider: "openai", TextModel: "configured-text-model", SpeechProvider: "gemini", OpenAIKey: "private-fixture-openai-key", GeminiKey: "private-fixture-gemini-key", OpenAIBaseURL: "https://private-fixture-endpoint.example/v1"}, client)
	beforeFingerprint := s.Producer.Fingerprint()
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	request(t, h, "GET", modelSettingsPath, nil, 403)
	initial := decodeModels(t, secureRequest(t, h, nil, "GET", modelSettingsPath, nil, 200, admin))
	if len(initial.Catalog.Text) != 7 || len(initial.Catalog.Speech) != 3 || initial.Active.Text.Model != "configured-text-model" {
		t.Fatal("explicit configured model missing", initial)
	}
	for _, choice := range initial.Catalog.Speech {
		if choice.Provider == "gemini" && !choice.Compatibility.Compatible {
			t.Fatal("selected Gemini voices reported incompatible", choice)
		}
		if choice.Provider == "openai" && (choice.Compatibility.Compatible || len(choice.Compatibility.IncompatibleStations) != 1) {
			t.Fatal("saved Gemini cast conflict was omitted", choice)
		}
	}
	text, speech := providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAITextModel}, providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAISpeechModel}
	setFixtureModelRates(t, s, text, speech)
	unknown := secureRequest(t, h, nil, "PUT", modelSettingsPath, modelUpdate(1, providers.ModelSelection{Provider: "openai", Model: "invalid model id"}, speech, true), 400, admin)
	if !strings.Contains(unknown.Body.String(), `"unsupported_model"`) {
		t.Fatal(unknown.Body.String())
	}
	conflict := secureRequest(t, h, nil, "PUT", modelSettingsPath, modelUpdate(1, text, speech, false), 409, admin)
	var incompatible struct {
		Error         string                       `json:"error"`
		Compatibility providers.VoiceCompatibility `json:"voice_compatibility"`
	}
	if json.Unmarshal(conflict.Body.Bytes(), &incompatible) != nil || incompatible.Error != "voice_incompatible" || incompatible.Compatibility.Compatible || len(incompatible.Compatibility.IncompatibleStations) != 1 {
		t.Fatal("missing typed compatibility conflict", conflict.Body.String())
	}
	updated := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, modelUpdate(1, text, speech, true), 200, admin))
	if updated.Settings.Revision != 2 || updated.Active.Speech.Name != "openai" || updated.Active.Text.Model != text.Model {
		t.Fatal("saved model not active", updated)
	}
	secureRequest(t, h, nil, "PUT", modelSettingsPath, modelUpdate(1, text, speech, true), 409, admin)
	active := runtime.Current()
	noop := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, modelUpdate(2, text, speech, true), 200, admin))
	if noop.Settings.Revision != 2 || runtime.Current().Text != active.Text || runtime.Current().Speech != active.Speech || s.Producer.Fingerprint() != beforeFingerprint {
		t.Fatal("no-op/saved model replaced jobs or scheduling baseline")
	}
	station, err := s.Store.Channel(context.Background(), channel.ID)
	if err != nil || domain.JSONHash(station) != domain.JSONHash(channel) {
		t.Fatal("save rewrote station voices", station, err)
	}
	revisions, err := s.Store.SystemSettingsRevisions(context.Background(), store.ProductionModelsSetting, 50)
	if err != nil || len(revisions) != 1 || revisions[0].Revision != 2 || revisions[0].ActorID != "local-admin" {
		t.Fatal("accepted save audit incorrect", revisions, err)
	}
	for _, body := range []string{string(revisions[0].Data), conflict.Body.String(), secureRequest(t, h, nil, "GET", modelSettingsPath, nil, 200, admin).Body.String()} {
		if strings.Contains(body, "private-fixture-openai-key") || strings.Contains(body, "private-fixture-gemini-key") {
			t.Fatal("settings leaked credentials")
		}
	}
	if strings.Contains(string(revisions[0].Data), "https://") || initial.Active.Text.Namespace != domain.Hash("https://private-fixture-endpoint.example/v1") {
		t.Fatal("immutable model identity contains an address or lost its namespace")
	}
	if calls.Load() != 0 {
		t.Fatal("settings called a provider", calls.Load())
	}
	events, _ := s.Store.UsageEvents(context.Background(), time.Time{}, "")
	if len(events) != 0 {
		t.Fatal("settings created provider accounting")
	}
}

func TestModelSettingsMissingServiceAndUnavailableSelection(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	missing := secureRequest(t, h, nil, "GET", modelSettingsPath, nil, 503, admin)
	if !strings.Contains(missing.Body.String(), `"model_settings_unavailable"`) {
		t.Fatal(missing.Body.String())
	}
	attachModelRuntime(t, s, providers.Config{TextProvider: "preview", SpeechProvider: "none"}, nil)
	value := decodeModels(t, secureRequest(t, h, nil, "GET", modelSettingsPath, nil, 200, admin))
	for _, choice := range value.Catalog.Text {
		if choice.Provider != "preview" && (choice.Ready || choice.UnavailableReason == "") {
			t.Fatal("missing credentials reported ready", choice)
		}
	}
	notReady := secureRequest(t, h, nil, "PUT", modelSettingsPath, modelUpdate(1, providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAITextModel}, value.Settings.Speech, false), 503, admin)
	if !strings.Contains(notReady.Body.String(), `"provider_not_ready"`) {
		t.Fatal(notReady.Body.String())
	}
	settings, _, _ := s.Store.ModelSettings(context.Background())
	if settings.Revision != 1 {
		t.Fatal("failed save changed durable settings")
	}
}

func TestModelSettingsInvitedAuthorityOriginAndSpoofedStartupRejected(t *testing.T) {
	f := invitedFixture(t)
	attachModelRuntime(t, f.server, providers.Config{TextProvider: "preview", SpeechProvider: "none"}, nil)
	admin, err := f.server.Auth.CreateAccount(context.Background(), "model-operator", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	forged := map[string]string{"X-FinalFM-Admin": "true", "X-FinalFM-Listener": admin.ListenerID}
	secureRequest(t, f.handler, nil, "GET", modelSettingsPath, nil, 401, forged)
	secureRequest(t, f.handler, f.aliceCookie, "GET", modelSettingsPath, nil, 403, forged)
	value := decodeModels(t, secureRequest(t, f.handler, cookie, "GET", modelSettingsPath, nil, 200, nil))
	body := modelUpdate(1, value.Settings.Text, value.Settings.Speech, false)
	secureRequest(t, f.handler, f.aliceCookie, "PUT", modelSettingsPath, body, 403, forged)
	secureRequest(t, f.handler, cookie, "PUT", modelSettingsPath, body, 403, map[string]string{"Origin": ""})
	for _, field := range []string{"actor_id", "action", "speech_identities", "scheduling_text"} {
		spoof := modelUpdate(1, value.Settings.Text, value.Settings.Speech, false).(map[string]any)
		spoof[field] = "system-startup"
		secureRequest(t, f.handler, cookie, "PUT", modelSettingsPath, spoof, 400, nil)
	}
	decodeModels(t, secureRequest(t, f.handler, cookie, "PUT", modelSettingsPath, body, 200, nil))
	if err := f.server.Store.RevokeAccount(context.Background(), admin.AccountID, now); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, cookie, "GET", modelSettingsPath, nil, 401, forged)
	secureRequest(t, f.handler, cookie, "PUT", modelSettingsPath, body, 401, forged)
}

func modelJSONResponse(request *http.Request, raw json.RawMessage) *http.Response {
	encoded, _ := json.Marshal(map[string]any{"output": []any{map[string]any{"content": []any{map[string]any{"type": "output_text", "text": string(raw)}}}}})
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(encoded)), Request: request}
}

func TestModelSwitchRetainsInflightDialogueReviewAndStableQueue(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	started, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	models := []string{}
	client := &http.Client{Transport: productionTransport(func(request *http.Request) (*http.Response, error) {
		if request.Method == http.MethodGet {
			return modelListResponse(request, providers.DefaultOpenAITextModel), nil
		}
		var payload struct {
			Model string `json:"model"`
			Input string `json:"input"`
			Text  struct {
				Format struct {
					Name string `json:"name"`
				} `json:"format"`
			} `json:"text"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			return nil, err
		}
		mu.Lock()
		models = append(models, payload.Model)
		mu.Unlock()
		if payload.Text.Format.Name == "editorial_review" {
			return modelJSONResponse(request, json.RawMessage(`{"approved":true,"issues":[]}`)), nil
		}
		if payload.Model == "configured-old-text" {
			close(started)
			select {
			case <-release:
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
		}
		var brief providers.Brief
		if err := json.Unmarshal([]byte(payload.Input), &brief); err != nil {
			return nil, err
		}
		raw, err := (providers.Preview{}).GenerateJSON(request.Context(), providers.JSONRequest{Task: "dialogue", Input: brief})
		return modelJSONResponse(request, raw), err
	})}
	attachModelRuntime(t, s, providers.Config{TextProvider: "openai", TextModel: "configured-old-text", SpeechProvider: "none", OpenAIKey: "fixture", GeminiKey: "fixture"}, client)
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{{URL: "https://example.com/model-switch", Publisher: "Example", Title: "A fictional AI research report", Excerpt: "A bounded fictional source.", PublishedAt: now.Add(-time.Hour)}}}, 200)
	pool, err := s.Producer.ListeningPool(context.Background(), "", false, now)
	if err != nil || len(pool) != 1 {
		t.Fatal("model fixture selection", pool, err)
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		prepared, err := s.Producer.PrepareListening(context.Background(), pool[0].CoverageID, "", false)
		w := httptest.NewRecorder()
		if err != nil {
			w.WriteHeader(500)
			_, _ = w.WriteString(err.Error())
		} else {
			_ = json.NewEncoder(w).Encode(prepared.Show)
		}
		result <- w
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("dialogue fixture did not start")
	}
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	setFixtureModelRates(t, s, providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAITextModel})
	updated := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, modelUpdate(1, providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAITextModel}, providers.ModelSelection{Provider: "none"}, false), 200, admin))
	if updated.Active.Text.Model != providers.DefaultOpenAITextModel {
		t.Fatal("new writer inactive")
	}
	close(release)
	response := <-result
	if response.Code != 200 {
		t.Fatal("in-flight publication failed", response.Body.String())
	}
	var show domain.Show
	if err := json.Unmarshal(response.Body.Bytes(), &show); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	captured := append([]string(nil), models...)
	mu.Unlock()
	if len(captured) != 2 || captured[0] != "configured-old-text" || captured[1] != captured[0] {
		t.Fatal("review used a changed writer", captured)
	}
	events, err := s.Store.UsageEvents(context.Background(), time.Time{}, "")
	if err != nil || len(events) != 2 {
		t.Fatal("lost generation attempts", events, err)
	}
	for _, event := range events {
		if event.Model != "configured-old-text" || event.StationID != "ai-tech" || event.EstimatedUSD != nil {
			t.Fatal("in-flight accounting changed identity or inferred a price", event)
		}
	}
	before, _ := s.Store.Segment(context.Background(), show.Items[0].SegmentID)
	if before.Review != "model-reviewed" {
		t.Fatal("provider output not reviewed")
	}
	preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 200)
	mu.Lock()
	count := len(models)
	mu.Unlock()
	if count != 2 {
		t.Fatal("model-only switch regenerated unchanged coverage", count)
	}
	after, _ := s.Store.Segment(context.Background(), before.ID)
	if domain.JSONHash(before) != domain.JSONHash(after) {
		t.Fatal("model switch rewrote immutable script")
	}
	// A later real cast or depth edit must still apply to new shared queues.
	channel := s.Producer.SnapshotChannel()
	hosts := []map[string]string{}
	for i, host := range channel.Hosts {
		delivery := host.Delivery
		if i == 0 {
			delivery = "Measured fixture delivery after the model switch."
		}
		hosts = append(hosts, map[string]string{"id": host.ID, "voice": host.Voice, "delivery": delivery})
	}
	secureRequest(t, h, nil, "PATCH", "/v1/channels/ai-tech/hosts", map[string]any{"settings_version": channel.SettingsVersion, "hosts": hosts}, 200, admin)
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{{URL: "https://example.com/model-switch", Publisher: "Example", Title: "A fictional AI research report", Excerpt: "Correction: the research trial was canceled after new measurements.", PublishedAt: now.Add(-time.Hour)}}}, 200)
	castResponse := preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 200)
	var castShow domain.Show
	if err := json.Unmarshal(castResponse.Body.Bytes(), &castShow); err != nil {
		t.Fatal(err)
	}
	castSegment, err := s.Store.Segment(context.Background(), castShow.Items[0].SegmentID)
	if err != nil || castSegment.ID == before.ID || castSegment.Hosts[0].Delivery != hosts[0]["delivery"] {
		t.Fatal("model switch suppressed a later cast edit", castSegment, err)
	}
	channel = s.Producer.SnapshotChannel()
	policy := channel.CurationSettings()
	policy.PreferredDepth = "brief"
	secureRequest(t, h, nil, "PATCH", "/v1/channels/ai-tech/curation", map[string]any{"settings_version": channel.SettingsVersion, "labels": channel.Labels, "curation": policy}, 200, admin)
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{{URL: "https://example.com/model-switch", Publisher: "Example", Title: "A fictional AI research report", Excerpt: "Correction: the research trial will resume with a revised experimental dataset.", PublishedAt: now.Add(-time.Hour)}}}, 200)
	capResponse := preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 200)
	var capShow domain.Show
	if err := json.Unmarshal(capResponse.Body.Bytes(), &capShow); err != nil {
		t.Fatal(err)
	}
	capSegment, err := s.Store.Segment(context.Background(), capShow.Items[0].SegmentID)
	if err != nil || capSegment.ID == castSegment.ID || capSegment.DialogueConfigFingerprint == castSegment.DialogueConfigFingerprint {
		t.Fatal("model switch suppressed a later depth edit", capSegment, err)
	}
	mu.Lock()
	finalCount := len(models)
	mu.Unlock()
	if finalCount != 6 {
		t.Fatal("real edits did not each prepare and review one new publication", finalCount)
	}
}

func TestModelHistoricalAudioPinnedAndStillAuthorizedWhenSpeechDisabled(t *testing.T) {
	f := invitedFixture(t)
	var calls atomic.Int32
	client := &http.Client{Transport: productionTransport(func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(make([]byte, 4800))), Request: request}, nil
	})}
	attachModelRuntime(t, f.server, providers.Config{TextProvider: "preview", SpeechProvider: "openai", OpenAIKey: "fixture"}, client)
	path := "/v1/segments/" + f.segment.ID + "/audio"
	prepared := secureRequest(t, f.handler, f.aliceCookie, "POST", path, map[string]any{}, 200, nil)
	var recording struct {
		Audio audio.Asset `json:"audio"`
		URL   string      `json:"url"`
	}
	if err := json.Unmarshal(prepared.Body.Bytes(), &recording); err != nil || !strings.Contains(recording.URL, "?key="+recording.Audio.Key) {
		t.Fatal("missing immutable recording URL", prepared.Body.String(), err)
	}
	first := secureRequest(t, f.handler, f.aliceCookie, "GET", recording.URL, nil, 200, nil)
	firstCalls := calls.Load()
	admin, err := f.server.Auth.CreateAccount(context.Background(), "history-model-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	decodeModels(t, secureRequest(t, f.handler, cookie, "PUT", modelSettingsPath, modelUpdate(1, providers.ModelSelection{Provider: "preview"}, providers.ModelSelection{Provider: "none"}, false), 200, nil))
	capabilities := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/capabilities", nil, 200, nil)
	if !strings.Contains(capabilities.Body.String(), `"recorded_audio":true`) || !strings.Contains(capabilities.Body.String(), `"speech_generation_available":false`) || !strings.Contains(capabilities.Body.String(), `"name":"none"`) {
		t.Fatal("cached history became unavailable", capabilities.Body.String())
	}
	again := secureRequest(t, f.handler, f.aliceCookie, "GET", recording.URL, nil, 200, nil)
	if again.Header().Get("ETag") != first.Header().Get("ETag") || again.Body.String() != first.Body.String() {
		t.Fatal("pinned audio changed after model switch")
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path, map[string]any{}, 200, nil)
	secureRequest(t, f.handler, f.aliceCookie, "GET", path+"?key="+domain.Hash("unrelated-recording"), nil, 409, nil)
	secureRequest(t, f.handler, f.aliceCookie, "GET", path+"?key=../secret", nil, 400, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", recording.URL, nil, 404, map[string]string{"X-FinalFM-Listener": f.alice.ListenerID})
	if err := f.server.Store.RevokeAccount(context.Background(), f.alice.AccountID, now); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.aliceCookie, "GET", recording.URL, nil, 401, nil)
	if firstCalls == 0 || calls.Load() != firstCalls {
		t.Fatal("cache/capabilities/settings made transport work", calls.Load(), firstCalls)
	}
}
