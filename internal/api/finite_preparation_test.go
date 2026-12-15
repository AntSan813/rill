package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

type finitePreparationTransport struct {
	rejectReviews            int
	malformedDrafts          int
	malformedSpeech          int
	assessment               atomic.Int32
	dialogue, review, speech atomic.Int32
	reviewStarted            chan struct{}
	speechStarted            chan struct{}
	releaseReview            chan struct{}
	releaseSpeech            chan struct{}
	reviewOnce, speechOnce   sync.Once
	finishReviewOnce         sync.Once
	finishSpeechOnce         sync.Once
}

func (f *finitePreparationTransport) finishReview() {
	f.finishReviewOnce.Do(func() { close(f.releaseReview) })
}

func (f *finitePreparationTransport) finishSpeech() {
	f.finishSpeechOnce.Do(func() { close(f.releaseSpeech) })
}

func (f *finitePreparationTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var part any
	switch usage.Scope(r.Context()).Stage {
	case "story_frame":
		f.assessment.Add(1)
		part = map[string]string{"text": `{"group":false}`}
	case "dialogue":
		attempt := f.dialogue.Add(1)
		if int(attempt) <= f.malformedDrafts {
			part = map[string]string{"text": "invalid JSON from the local fixture"}
			break
		}
		var payload struct {
			Contents []struct{ Parts []struct{ Text string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Contents) != 1 || len(payload.Contents[0].Parts) != 1 {
			return nil, errors.New("invalid local dialogue fixture input")
		}
		var brief providers.Brief
		input := []byte(payload.Contents[0].Parts[0].Text)
		var correction struct {
			Brief json.RawMessage `json:"brief"`
		}
		_ = json.Unmarshal(input, &correction)
		if len(correction.Brief) > 0 {
			input = correction.Brief
		}
		if err := json.Unmarshal(input, &brief); err != nil {
			return nil, err
		}
		raw, err := (providers.Preview{}).GenerateJSON(r.Context(), providers.JSONRequest{Task: "dialogue", Input: brief})
		if err != nil {
			return nil, err
		}
		part = map[string]string{"text": string(raw)}
	case "editorial_review":
		reviewNumber := f.review.Add(1)
		f.reviewOnce.Do(func() { close(f.reviewStarted) })
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-f.releaseReview:
		}
		if int(reviewNumber) <= f.rejectReviews {
			part = map[string]string{"text": `{"approved":false,"issues":["Fixture objection: remove the unsupported measurement."]}`}
		} else {
			part = map[string]string{"text": `{"approved":true,"issues":[]}`}
		}
	case "speech", "story_audio":
		attempt := f.speech.Add(1)
		if int(attempt) <= f.malformedSpeech {
			part = map[string]string{"text": "local fixture without audio"}
			break
		}
		f.speechOnce.Do(func() { close(f.speechStarted) })
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-f.releaseSpeech:
		}
		wav := audio.WAV(providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1})
		part = map[string]any{"inlineData": map[string]string{"mimeType": "audio/wav", "data": base64.StdEncoding.EncodeToString(wav)}}
	default:
		return nil, errors.New("unexpected local fixture provider stage")
	}
	data, err := json.Marshal(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{part}}}}, "usageMetadata": map[string]int{"promptTokenCount": 5, "candidatesTokenCount": 4}})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data)), Request: r}, nil
}

func finitePreparationFixture(t *testing.T, s *api.Server, allowance int64) (*finitePreparationTransport, *usage.Gate, context.CancelFunc) {
	t.Helper()
	f := &finitePreparationTransport{reviewStarted: make(chan struct{}), speechStarted: make(chan struct{}), releaseReview: make(chan struct{}), releaseSpeech: make(chan struct{})}
	channel := s.Producer.SnapshotChannel()
	channel.Hosts[0].Voice, channel.Hosts[1].Voice = "Sulafat", "Puck"
	channel, err := s.Store.SaveChannel(context.Background(), channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	s.Producer.SetChannel(channel)
	text, speech, err := providers.NewRegistry().Build(providers.Config{TextProvider: "gemini", SpeechProvider: "gemini", TextModel: "gemini-local-fixture", SpeechModel: "gemini-local-fixture-tts", GeminiKey: "local-fixture-only", GeminiBaseURL: "https://local-fixture.example"}, &http.Client{Transport: f})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := s.Store.ProductionPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	policy.Stopped = false
	policy.Limits = &usage.ProductionLimits{PeriodStart: now.Add(-time.Hour), PeriodEnd: now.Add(time.Hour), BudgetMicroUSD: testBudget(allowance * 1_000_000), ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: testBudget(allowance * 1_000_000), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
	if _, err := s.Store.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	pricing, _ := s.Store.PricingSettings(context.Background())
	for _, provider := range []interface{ Info() providers.Info }{text, speech} {
		info := provider.Info()
		pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", Source: "fictional fixture"})
	}
	if _, err := s.Store.SavePricing(context.Background(), pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: s.Store, RequireAccount: s.Auth != nil, Now: func() time.Time { return now }}
	for _, provider := range []interface{ Info() providers.Info }{text, speech} {
		providers.RecordUsage(provider, s.Store)
		if err := providers.ConfigureAdmission(provider, gate); err != nil {
			t.Fatal(err)
		}
	}
	lifecycle, stop := context.WithCancel(context.Background())
	s.Producer.Text, s.Producer.Admission = text, gate
	s.Audio.Speech, s.Audio.Admission, s.Audio.Context = speech, gate, lifecycle
	s.Production = gate
	t.Cleanup(func() {
		stop()
		f.finishReview()
		f.finishSpeech()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := s.Audio.Wait(ctx); err != nil {
			t.Error("local preparation did not drain", err)
		}
	})
	return f, gate, stop
}

func importFinitePreparationReport(t *testing.T, s *api.Server) {
	t.Helper()
	sources, _ := stationCatalog(t, s)
	report := domain.Article{URL: "https://example.com/finite-lifecycle-fixture", Publisher: sources[0].Name, Title: "A fictional university AI experiment reports measured results", Excerpt: "The locally invented fixture reports a bounded evaluation method and its limits.", PublishedAt: now.Add(-time.Minute)}
	importStationReports(t, s, sources[0], []domain.Article{report})
}

func asyncFinitePreparation(t *testing.T, h http.Handler, ctx context.Context, path, coverage string, cookie *http.Cookie, options ...editorial.ListeningOptions) <-chan *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"expected_coverage_id": coverage}
	if len(options) > 0 {
		body["selection"] = options[0]
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8768"+path+"/prepare", bytes.NewReader(data)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		r.AddCookie(cookie)
		r.Header.Set("Origin", secureOrigin)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		done <- w
	}()
	return done
}

func finitePreparedResult(t *testing.T, w *httptest.ResponseRecorder) struct {
	editorial.ListeningPrepared
	Audio            *audio.Asset `json:"audio"`
	PreparationError *struct {
		Code string `json:"code"`
	} `json:"preparation_error"`
} {
	t.Helper()
	var value struct {
		editorial.ListeningPrepared
		Audio            *audio.Asset `json:"audio"`
		PreparationError *struct {
			Code string `json:"code"`
		} `json:"preparation_error"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &value) != nil {
		t.Fatalf("exact preparation failed: %d %s", w.Code, w.Body.String())
	}
	return value
}

func TestFiniteBusyPreparationStatusWaitsAndStopStillBlocks(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, gate, _ := finitePreparationFixture(t, s, 10)
	importFinitePreparationReport(t, s)
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
	done := asyncFinitePreparation(t, h, context.Background(), path, selected.Selected.CoverageID, nil)
	transitionAwait(t, f.reviewStarted)
	check := func(scriptReady bool) {
		t.Helper()
		running := gate.Running()
		if running.Jobs != 1 || running.Attempts != 1 || running.PayerJobs["platform"] != 1 || running.PayerAttempts["platform"] != 1 {
			t.Fatalf("fixture did not fill job and attempt capacity: %+v", running)
		}
		w := request(t, h, "GET", path+"/selection", nil, 200)
		value := readSelection(t, w.Body.Bytes())
		if value.State != "preparing" || value.Selected == nil || value.Selected.ScriptReady != scriptReady || value.Selected.AudioReady || strings.Contains(w.Body.String(), "production_block") {
			t.Fatalf("busy preparation stopped listening: %s", w.Body.String())
		}
		status := request(t, h, "GET", "/v1/channels/ai-tech/production", nil, 200)
		if !strings.Contains(status.Body.String(), `"state":"ready"`) || strings.Contains(status.Body.String(), "generation_busy") {
			t.Fatalf("read-only production status treated capacity as a block: %s", status.Body.String())
		}
		news := request(t, h, "GET", "/v1/news/status?channel_id=ai-tech", nil, 200)
		if strings.Contains(news.Body.String(), "production_block") || strings.Contains(news.Body.String(), "generation_busy") {
			t.Fatalf("news status treated capacity as a block: %s", news.Body.String())
		}
	}
	check(false)
	f.finishReview()
	transitionAwait(t, f.speechStarted)
	check(true)
	policy, err := s.Store.ProductionPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	policy.Stopped = true
	if _, err := s.Store.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	w := request(t, h, "GET", path+"/selection", nil, 200)
	if readSelection(t, w.Body.Bytes()).State != "production_blocked" || !strings.Contains(w.Body.String(), "production_stopped") {
		t.Fatalf("Stop no longer blocked missing audio: %s", w.Body.String())
	}
	for _, endpoint := range []string{"/v1/channels/ai-tech/production", "/v1/news/status?channel_id=ai-tech"} {
		if w := request(t, h, "GET", endpoint, nil, 200); !strings.Contains(w.Body.String(), "production_stopped") {
			t.Fatalf("Stop disappeared from %s: %s", endpoint, w.Body.String())
		}
	}
	f.finishSpeech()
	result := finitePreparedResult(t, transitionAwait(t, done))
	if result.Audio == nil || result.Candidate.CoverageID != selected.Selected.CoverageID {
		t.Fatal("already admitted recording did not finish after Stop")
	}
	report, err := s.Store.ProductionReport(context.Background())
	if err != nil || report.Totals.Charged != 4 || f.assessment.Load() != 1 || f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
		t.Fatal("status reads changed attempt accounting or dispatched work", report, err)
	}
}

func TestFiniteStationPreparationRetainsReviewAndSharesPublishedSpeechAfterFirstListenerLeaves(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, gate, _ := finitePreparationFixture(t, s, 10)
	importFinitePreparationReport(t, s)
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
	if selected.Selected == nil || selected.Selected.ScriptReady {
		t.Fatal("fixture requires an unprepared exact coverage")
	}
	coverage := selected.Selected.CoverageID
	ctx, leave := context.WithCancel(context.Background())
	first := asyncFinitePreparation(t, h, ctx, path, coverage, nil)
	transitionAwait(t, f.reviewStarted)
	if gate.Running().Jobs != 1 {
		t.Fatal("nested dialogue/review allocated another job slot")
	}
	leave()
	if w := transitionAwait(t, first); w.Code != 504 {
		t.Fatalf("departing waiter did not return promptly: %d %s", w.Code, w.Body.String())
	}
	second := asyncFinitePreparation(t, h, context.Background(), "/v1/listeners/bob/stations/ai-tech", coverage, nil)
	f.finishReview()
	transitionAwait(t, f.speechStarted)
	ready := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
	if ready.Selected == nil || !ready.Selected.ScriptReady || ready.Selected.AudioReady || ready.Selected.CoverageID != coverage {
		t.Fatal("review did not retain the exact published script before speech")
	}
	third := asyncFinitePreparation(t, h, context.Background(), "/v1/listeners/carol/stations/ai-tech", coverage, nil)
	if gate.Running().Jobs != 1 {
		t.Fatal("composite speech allocated another job slot")
	}
	f.finishSpeech()
	secondResult := finitePreparedResult(t, transitionAwait(t, second))
	thirdResult := finitePreparedResult(t, transitionAwait(t, third))
	if secondResult.Audio == nil || thirdResult.Audio == nil || secondResult.Audio.Key != thirdResult.Audio.Key || secondResult.Candidate.PublicationID != thirdResult.Candidate.PublicationID || secondResult.Segment.ID != thirdResult.Segment.ID || secondResult.Candidate.CoverageID != coverage {
		t.Fatal("joined waiters did not receive the same exact publication/audio")
	}
	if f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
		t.Fatal("leaving or joining duplicated provider work", f.dialogue.Load(), f.review.Load(), f.speech.Load())
	}
	policy, _ := s.Store.ProductionPolicy(context.Background())
	policy.Stopped = true
	if _, err := s.Store.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	cached := finitePreparedResult(t, request(t, h, "POST", path+"/prepare", map[string]string{"expected_coverage_id": coverage}, 200))
	if cached.Audio == nil || cached.Audio.Key != secondResult.Audio.Key {
		t.Fatal("Stop hid the completed exact preparation")
	}
	report, err := s.Store.ProductionReport(context.Background())
	if err != nil || report.Totals.Charged != 4 || f.assessment.Load() != 1 || f.speech.Load() != 1 || gate.Running().Jobs != 0 {
		t.Fatal("cache/joins changed attempt accounting or retained a slot", report, gate.Running(), err)
	}
}

// The deadline case runs in a synctest bubble: its clock advances only once
// every goroutine is blocked, so the original 150 ms request deadline can fire
// solely while the retained review is held open, however slow the machine is.
func TestFiniteStationPreparationHonorsShutdownAndOriginalDeadline(t *testing.T) {
	for _, scenario := range []string{"shutdown", "deadline"} {
		run := func(t *testing.T) {
			s, h := setup(t, testSpeech{})
			f, gate, stop := finitePreparationFixture(t, s, 10)
			importFinitePreparationReport(t, s)
			path := "/v1/listeners/alice/stations/ai-tech"
			selected := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
			ctx := context.Background()
			if scenario == "deadline" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 150*time.Millisecond)
				defer cancel()
			}
			done := asyncFinitePreparation(t, h, ctx, path, selected.Selected.CoverageID, nil)
			transitionAwait(t, f.reviewStarted)
			if scenario == "shutdown" {
				stop()
			}
			if w := transitionAwait(t, done); w.Code != 504 {
				t.Fatal("lifecycle/deadline did not stop retained preparation", w.Code, w.Body.String())
			}
			drain, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := s.Audio.Wait(drain); err != nil {
				t.Fatal(err)
			}
			selection := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
			if selection.Selected == nil || selection.Selected.ScriptReady || f.speech.Load() != 0 || gate.Running().Jobs != 0 {
				t.Fatal("canceled review published or voiced partial work")
			}
			events, err := s.Store.UsageEvents(context.Background(), now.Add(-time.Hour), "")
			if err != nil || len(events) != 3 || events[0].Stage != "editorial_review" || events[0].Outcome != "canceled" || events[0].Admission.State != "settled" || events[0].EstimatedUSD != nil || events[2].Stage != "story_frame" || events[2].Outcome != "response" {
				t.Fatal("canceled paid attempt was lost or given a known zero cost", events, err)
			}
		}
		t.Run(scenario, func(t *testing.T) {
			if scenario == "deadline" {
				synctest.Test(t, run)
				return
			}
			run(t)
		})
	}
}

func TestFiniteStationPreparationKeepsPublicationWhenSpeechBudgetIsExhausted(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, gate, _ := finitePreparationFixture(t, s, 2)
	pricing, _ := s.Store.PricingSettings(context.Background())
	pricing.Rates[1].OutputPerMillion = "10000"
	if _, err := s.Store.SavePricing(context.Background(), pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
	body := map[string]string{"expected_coverage_id": selected.Selected.CoverageID}
	first := finitePreparedResult(t, request(t, h, "POST", path+"/prepare", body, 200))
	second := finitePreparedResult(t, request(t, h, "POST", path+"/prepare", body, 200))
	if first.Audio != nil || second.Audio != nil || first.PreparationError == nil || first.PreparationError.Code != "platform_cap" || first.Candidate.PublicationID != second.Candidate.PublicationID || first.Segment.ID != second.Segment.ID || !second.Candidate.ScriptReady || second.Candidate.AudioReady {
		t.Fatalf("speech allowance failure lost/replaced the exact saved publication: first=%+v second=%+v", first, second)
	}
	report, err := s.Store.ProductionReport(context.Background())
	if err != nil || report.Totals.Charged != 3 || f.assessment.Load() != 1 || f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 0 || gate.Running().Jobs != 0 {
		t.Fatal("voice denial regenerated text or dispatched speech", report, err)
	}
}

func TestFiniteStationPreparationRechecksEachJoinedAccountBeforeResponding(t *testing.T) {
	f := invitedFixture(t)
	transport, _, _ := finitePreparationFixture(t, f.server, 10)
	importFinitePreparationReport(t, f.server)
	alicePath := "/v1/listeners/" + f.alice.ListenerID + "/stations/ai-tech"
	bobPath := "/v1/listeners/" + f.bob.ListenerID + "/stations/ai-tech"
	selected := readSelection(t, secureRequest(t, f.handler, f.aliceCookie, "GET", alicePath+"/selection", nil, 200, nil).Body.Bytes())
	options := editorial.ListeningOptions{}
	for _, coverage := range selected.KnownCoverage {
		if coverage != selected.Selected.CoverageID {
			options.PassedCoverageIDs = append(options.PassedCoverageIDs, coverage)
		}
	}
	first := asyncFinitePreparation(t, f.handler, context.Background(), alicePath, selected.Selected.CoverageID, f.aliceCookie)
	transitionAwait(t, transport.reviewStarted)
	transport.finishReview()
	transitionAwait(t, transport.speechStarted)
	second := asyncFinitePreparation(t, f.handler, context.Background(), bobPath, selected.Selected.CoverageID, f.bobCookie, options)
	if err := f.server.Store.RevokeAccount(context.Background(), f.alice.AccountID, now); err != nil {
		t.Fatal(err)
	}
	transport.finishSpeech()
	if w := transitionAwait(t, first); w.Code != 401 || strings.Contains(w.Body.String(), "turns") || strings.Contains(w.Body.String(), "audio_url") {
		t.Fatal("revoked first waiter received shared content", w.Code, w.Body.String())
	}
	value := finitePreparedResult(t, transitionAwait(t, second))
	if value.Audio == nil || !value.Candidate.AudioReady || transport.dialogue.Load() != 1 || transport.review.Load() != 1 || transport.speech.Load() != 1 {
		t.Fatal("authorized joined waiter lost or regenerated shared work")
	}
}

type finiteRegistrationGapRepository struct {
	auth.Repository
	firstSession string
	calls        atomic.Int32
	started      chan struct{}
	release      chan struct{}
}

func (f *finiteRegistrationGapRepository) AuthSession(ctx context.Context, hash string, at time.Time) (auth.Session, error) {
	if hash == f.firstSession && f.calls.Add(1) == 3 {
		close(f.started)
		select {
		case <-ctx.Done():
			return auth.Session{}, ctx.Err()
		case <-f.release:
		}
	}
	return f.Repository.AuthSession(ctx, hash, at)
}

func TestFiniteStationPreparationPublishedCallerJoinsBeforeWAVRegistration(t *testing.T) {
	f := invitedFixture(t)
	transport, gate, _ := finitePreparationFixture(t, f.server, 10)
	transport.finishReview()
	importFinitePreparationReport(t, f.server)
	alicePath := "/v1/listeners/" + f.alice.ListenerID + "/stations/ai-tech"
	bobPath := "/v1/listeners/" + f.bob.ListenerID + "/stations/ai-tech"
	selected := readSelection(t, secureRequest(t, f.handler, f.aliceCookie, "GET", alicePath+"/selection", nil, 200, nil).Body.Bytes())
	options := editorial.ListeningOptions{}
	for _, coverage := range selected.KnownCoverage {
		if coverage != selected.Selected.CoverageID {
			options.PassedCoverageIDs = append(options.PassedCoverageIDs, coverage)
		}
	}
	gap := &finiteRegistrationGapRepository{Repository: f.server.Auth.Repository, firstSession: auth.HashSecret(f.aliceCookie.Value), started: make(chan struct{}), release: make(chan struct{})}
	f.server.Auth.Repository = gap
	var once sync.Once
	release := func() { once.Do(func() { close(gap.release) }) }
	t.Cleanup(release)
	first := asyncFinitePreparation(t, f.handler, context.Background(), alicePath, selected.Selected.CoverageID, f.aliceCookie)
	transitionAwait(t, gap.started)
	selection := readSelection(t, secureRequest(t, f.handler, f.bobCookie, "POST", bobPath+"/selection", options, 200, nil).Body.Bytes())
	if selection.Selected == nil || !selection.Selected.ScriptReady || selection.Selected.AudioReady || selection.Selected.CoverageID != selected.Selected.CoverageID {
		t.Fatal("fixture did not hold publication before WAV registration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	joined := asyncFinitePreparation(t, f.handler, ctx, bobPath, selected.Selected.CoverageID, f.bobCookie, options)
	if w := transitionAwait(t, joined); w.Code != 504 {
		t.Fatal("published caller tried new admission instead of joining the composite", w.Code, w.Body.String())
	}
	if gate.Running().Jobs != 1 || transport.speech.Load() != 0 {
		t.Fatal("joining the pre-WAV composite started another job or speech")
	}
	release()
	transitionAwait(t, transport.speechStarted)
	transport.finishSpeech()
	value := finitePreparedResult(t, transitionAwait(t, first))
	if value.Audio == nil || transport.dialogue.Load() != 1 || transport.review.Load() != 1 || transport.speech.Load() != 1 {
		t.Fatal("timed-out joiner discarded or duplicated the original preparation")
	}
}

func TestFiniteStationPreparationRejectsReplacedSettingsBeforePublication(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 10)
	importFinitePreparationReport(t, s)
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
	done := asyncFinitePreparation(t, h, context.Background(), path, selected.Selected.CoverageID, nil)
	transitionAwait(t, f.reviewStarted)
	channel := s.Producer.SnapshotChannel()
	channel.Hosts[0].Delivery = "A revised delivery setting."
	channel, err := s.Store.SaveChannel(context.Background(), channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	s.Producer.SetChannel(channel)
	f.finishReview()
	if w := transitionAwait(t, done); w.Code != 409 || !strings.Contains(w.Body.String(), "selection_changed") {
		t.Fatal("replaced cast/settings were published", w.Code, w.Body.String())
	}
	if f.speech.Load() != 0 {
		t.Fatal("rejected publication still dispatched speech")
	}
}
