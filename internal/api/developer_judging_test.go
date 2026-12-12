package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/client"
)

type developerJudgeCall struct {
	title      string
	scope      usage.Operation
	background bool
}

type developerStoryJudge struct {
	calls  []developerJudgeCall
	run    func(context.Context) error
	answer string
}

func (*developerStoryJudge) Info() providers.Info {
	return providers.Info{Name: "local-story-judge", Model: "fixture", Mode: "generated"}
}

func (p *developerStoryJudge) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	if request.Task != "story_judge" {
		return nil, fmt.Errorf("unexpected judge task %q", request.Task)
	}
	raw, err := json.Marshal(request.Input)
	if err != nil {
		return nil, err
	}
	var input struct{ Title string }
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	p.calls = append(p.calls, developerJudgeCall{input.Title, usage.Scope(ctx), usage.IsBackground(ctx)})
	if p.run != nil {
		if err := p.run(ctx); err != nil {
			return nil, err
		}
	}
	if p.answer != "" {
		return json.RawMessage(p.answer), nil
	}
	return json.RawMessage(`{"fit":true,"weight":"skip","kind":"news","reason":"A lightweight fictional item."}`), nil
}

func developerJudgingFixture(t *testing.T) (*Server, *developerStoryJudge) {
	t.Helper()
	s, _, _ := developerPreparationFixture(t)
	channel := s.Producer.SnapshotChannel()
	channel.Labels = []string{"judge-fixture"}
	curation := channel.CurationSettings()
	curation.MaxAgeHours = 7 * 24
	channel.Curation = &curation
	var err error
	channel, err = s.Store.SaveChannel(context.Background(), channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	s.Producer.SetChannel(channel)
	judge := &developerStoryJudge{}
	s.Producer.JudgeTextProvider = func(context.Context) providers.TextProvider { return judge }
	return s, judge
}

func developerJudgeReport(title string, published time.Time) domain.Article {
	return domain.Article{URL: "https://judge.fixture/" + domain.Hash(title), Publisher: "Judge fixture", Title: title, Excerpt: "A fictional report for " + title + ".", PublishedAt: published, Labels: []string{"judge-fixture"}}
}

func developerJudgeImport(t *testing.T, s *Server, report domain.Article, seen time.Time) {
	t.Helper()
	if _, err := s.Store.Import(context.Background(), []domain.Article{report}, seen); err != nil {
		t.Fatal(err)
	}
}

func TestDeveloperJudgingDefaultOffRecentStationsAndCacheReuse(t *testing.T) {
	s, judge := developerJudgingFixture(t)
	ctx := context.Background()
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-20*24*time.Hour), 500)
	for _, item := range []struct {
		id  string
		age time.Duration
		ms  int64
	}{{"idle", -30*24*time.Hour - time.Second, 500}, {"opened-only", -time.Hour, 0}} {
		other := channel
		other.ID, other.Name = item.id, item.id
		other, err := s.Store.CreateChannel(ctx, other)
		if err != nil {
			t.Fatal(err)
		}
		developerRecordPlayed(t, s, other, developerPreparationAt.Add(item.age), item.ms)
	}
	developerJudgeImport(t, s, developerJudgeReport("New fixture", developerPreparationAt.Add(-time.Hour)), developerPreparationAt.Add(-time.Hour))
	developerJudgeImport(t, s, developerJudgeReport("Older fixture", developerPreparationAt.Add(-2*time.Hour)), developerPreparationAt.Add(-2*time.Hour))
	s.prepareDeveloperStories(ctx)
	if len(judge.calls) != 0 {
		t.Fatal("default on_play purchased judgments", judge.calls)
	}
	developerSetPreparation(t, s, "ahead_of_time")
	s.prepareDeveloperStories(ctx)
	s.prepareDeveloperStories(ctx)
	if len(judge.calls) != 2 {
		t.Fatal("recent station was not judged once per eligible story", judge.calls)
	}
	for _, call := range judge.calls {
		if !call.background || call.scope.StationID != channel.ID || call.scope.ResourceID == "" || call.scope.Stage != "story_judge" || !usage.SharedStage(call.scope.Stage) {
			t.Fatal("judgment lost background priority, station scope or Shared billing", call)
		}
	}
	if segments, err := s.Store.LastPublishedSegment(ctx, judge.calls[0].scope.ResourceID, channel.ID); err == nil {
		t.Fatal("30-day judging expanded seven-day recording preparation", segments)
	}
	developerSetPreparation(t, s, "on_play")
	developerJudgeImport(t, s, developerJudgeReport("Disabled arrival", developerPreparationAt), developerPreparationAt)
	s.prepareDeveloperStories(ctx)
	if len(judge.calls) != 2 {
		t.Fatal("disabled preparation kept judging", judge.calls)
	}
}

func TestDeveloperJudgingNewestFirstWindowAndEligibility(t *testing.T) {
	s, judge := developerJudgingFixture(t)
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-20*24*time.Hour), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	for _, item := range []struct {
		title     string
		seen, pub time.Duration
	}{
		{"Old first observation", -48*time.Hour - time.Second, -49 * time.Hour},
		{"Window boundary", -48 * time.Hour, -50 * time.Hour},
		{"Published later but seen earlier", -2 * time.Hour, -2 * time.Hour},
		{"Newest first observation", -time.Hour, -24 * time.Hour},
		{"Too old for station", -time.Hour, -8 * 24 * time.Hour},
		{"Future publication", 0, time.Minute},
	} {
		developerJudgeImport(t, s, developerJudgeReport(item.title, developerPreparationAt.Add(item.pub)), developerPreparationAt.Add(item.seen))
	}
	// An evidence edit is not a new first observation.
	updated := developerJudgeReport("Old first observation", developerPreparationAt.Add(-time.Minute))
	updated.Excerpt = "A corrected fictional detail."
	developerJudgeImport(t, s, updated, developerPreparationAt)
	outside := developerJudgeReport("Outside station topics", developerPreparationAt)
	outside.Labels = []string{"unrelated-fixture"}
	developerJudgeImport(t, s, outside, developerPreparationAt)
	s.prepareDeveloperStories(context.Background())
	got := []string{}
	for _, call := range judge.calls {
		got = append(got, call.title)
	}
	want := []string{"Newest first observation", "Published later but seen earlier", "Window boundary"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("judged %v; want %v", got, want)
	}
}

func TestDeveloperJudgingBatchBoundAcrossStations(t *testing.T) {
	for _, durable := range []bool{false, true} {
		t.Run(fmt.Sprintf("durable_%t", durable), func(t *testing.T) {
			developerJudgingBatchBoundAcrossStations(t, durable)
		})
	}
}

func developerJudgingBatchBoundAcrossStations(t *testing.T, durable bool) {
	s, judge := developerJudgingFixture(t)
	if durable {
		s.Workflows = developerJudgeWorkflows{}
	}
	ctx := context.Background()
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-20*24*time.Hour), 500)
	other := channel
	other.ID, other.Name = "second-station", "Second station"
	other, err := s.Store.CreateChannel(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	developerRecordPlayed(t, s, other, developerPreparationAt.Add(-24*time.Hour), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	for i := range 25 {
		seen := developerPreparationAt.Add(-time.Duration(i) * time.Minute)
		developerJudgeImport(t, s, developerJudgeReport(fmt.Sprintf("Separate fixture %02d", i), seen), seen)
	}
	s.prepareDeveloperStories(ctx)
	if len(judge.calls) != 20 {
		t.Fatalf("pass judged %d stories; want 20", len(judge.calls))
	}
	for i, call := range judge.calls {
		if call.title != fmt.Sprintf("Separate fixture %02d", i) || call.scope.StationID != channel.ID {
			t.Fatal("batch did not follow newest unjudged stories", i, call)
		}
	}
	if durable {
		producer, err := s.channelProducer(ctx, other.ID)
		if err != nil {
			t.Fatal(err)
		}
		selection, err := s.resolveListeningSelection(ctx, producer, "", "", false, editorial.ListeningOptions{RankForProduction: true})
		if err != nil || selection.Selected == nil {
			t.Fatal("missing pending durable recording target", selection, err)
		}
		_, err = s.Store.LatestWorkflow(ctx, s.stationWorkflowID(ctx, producer, *selection.Selected))
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatal("exhausted pass enqueued a durable judgment beyond its cap", err)
		}
	}
	s.prepareDeveloperStories(ctx)
	if len(judge.calls) != 40 {
		t.Fatal("cache hits consumed the next pass or batch bound was exceeded", len(judge.calls))
	}
	seen := map[string]bool{}
	for _, call := range judge.calls {
		key := call.scope.StationID + ":" + call.scope.ResourceID
		if seen[key] {
			t.Fatal("cached judgment bought twice", call)
		}
		seen[key] = true
	}
}

func TestDeveloperJudgingDefersPendingFullerEvidence(t *testing.T) {
	s, judge := developerJudgingFixture(t)
	ctx := context.Background()
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-20*24*time.Hour), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	source, err := s.Store.SaveSource(ctx, domain.Source{Name: "Pending article", Kind: "rss", URL: "https://judge.fixture/rss", Access: "public", Enabled: true, FullerEvidence: &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"judge.fixture"}, PermissionNote: "Local fixture"}}, 0, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	topic, err := s.Store.SaveTopic(ctx, domain.Topic{Name: "judge-fixture", Enabled: true}, 0, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := s.Store.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 60}, 0, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	channel.SourceIDs = []string{source.ID}
	channel.TopicIDs = []string{topic.ID}
	channel, err = s.Store.SaveChannel(ctx, channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	s.Producer.SetChannel(channel)
	report := developerJudgeReport("Awaiting article text", developerPreparationAt)
	if _, err := s.Store.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{report}, 0, developerPreparationAt); err != nil {
		t.Fatal(err)
	}
	preview, err := s.Producer.Preview(ctx)
	if err != nil || preview.EligibleStories != 1 {
		t.Fatal("fixture needs one eligible story awaiting article text", preview, err)
	}
	s.prepareDeveloperStories(ctx)
	if len(judge.calls) != 0 {
		t.Fatal("excerpt judged before pending article text", judge.calls)
	}
	// Disabling article capture makes the excerpt the complete available input.
	source.FullerEvidence.Enabled = false
	if _, err := s.Store.SaveSource(ctx, source, source.Version, developerPreparationAt); err != nil {
		t.Fatal(err)
	}
	s.prepareDeveloperStories(ctx)
	if len(judge.calls) != 1 || judge.calls[0].title != report.Title {
		t.Fatal("deferred story was claimed or never judged after capture ceased", judge.calls)
	}
}

type developerJudgeWorkflows struct{}

func (developerJudgeWorkflows) Status() workflows.Status {
	return workflows.Status{Enabled: true}
}

func (developerJudgeWorkflows) Execute(context.Context, string, string, any) (client.WorkflowRun, error) {
	return nil, errors.New("offline workflow fixture must not execute")
}

func TestDeveloperJudgingYieldsToListenerAndSwitchOff(t *testing.T) {
	for _, trigger := range []string{"listener", "durable_listener", "switch_off"} {
		t.Run(trigger, func(t *testing.T) {
			s, judge := developerJudgingFixture(t)
			developerRecordPlayed(t, s, s.Producer.SnapshotChannel(), developerPreparationAt.Add(-time.Minute), 500)
			developerSetPreparation(t, s, "ahead_of_time")
			developerJudgeImport(t, s, developerJudgeReport("Cancelable advice", developerPreparationAt), developerPreparationAt)
			started := make(chan struct{})
			judge.run = func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			go func() { s.prepareDeveloperStories(ctx); close(done) }()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("background judge did not start")
			}
			if trigger == "listener" {
				s.prioritizeListeningPreparation("listener-target")
			} else if trigger == "durable_listener" {
				s.Workflows = developerJudgeWorkflows{}
				pool, err := s.Producer.ListeningPool(context.Background(), "fixture-listener", false, developerPreparationAt)
				if err != nil || len(pool) != 1 {
					t.Fatal("missing durable listener candidate", pool, err)
				}
				body := fmt.Sprintf(`{"expected_coverage_id":%q,"selection":{}}`, pool[0].CoverageID)
				r := httptest.NewRequest(http.MethodPost, "/v1/listeners/fixture-listener/stations/ai-tech/prepare", strings.NewReader(body))
				r.SetPathValue("id", "fixture-listener")
				r.SetPathValue("station", s.Producer.SnapshotChannel().ID)
				r.Header.Set("X-FinalFM-Listener", "fixture-listener")
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				s.prepareStationSelection(w, r)
				if w.Code != http.StatusAccepted {
					t.Fatal("durable listener prepare failed", w.Code, w.Body.String())
				}
			} else {
				settings, err := s.Store.DeveloperSettings(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				body := fmt.Sprintf(`{"revision":%d,"prepare_stories":"on_play"}`, settings.Revision)
				r := httptest.NewRequest(http.MethodPatch, "/v1/admin/settings/developer", strings.NewReader(body))
				r.Header.Set("X-FinalFM-Admin", "true")
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				s.updateDeveloperSettings(w, r)
				if w.Code != http.StatusOK {
					t.Fatal("switch-off save failed", w.Code, w.Body.String())
				}
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("judge did not yield")
			}
			if len(judge.calls) != 1 || s.NewsStatus().Producing {
				t.Fatal("canceled judge continued or retained active status", judge.calls)
			}
		})
	}
}

func TestDeveloperJudgingStopsWhenAnotherServerDisablesPreparation(t *testing.T) {
	s, judge := developerJudgingFixture(t)
	ctx := context.Background()
	developerRecordPlayed(t, s, s.Producer.SnapshotChannel(), developerPreparationAt.Add(-20*24*time.Hour), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	for i := range 3 {
		at := developerPreparationAt.Add(-time.Duration(i) * time.Hour)
		developerJudgeImport(t, s, developerJudgeReport(fmt.Sprintf("Cross-slot fixture %d", i), at), at)
	}
	// The other server's local cancellation cannot reach this server's batch.
	other := &Server{Store: s.Store, Now: s.Now}
	judge.run = func(work context.Context) error {
		if len(judge.calls) != 1 {
			return nil
		}
		settings, err := other.Store.DeveloperSettings(work)
		if err != nil {
			return err
		}
		body := fmt.Sprintf(`{"revision":%d,"prepare_stories":"on_play"}`, settings.Revision)
		r := httptest.NewRequest(http.MethodPatch, "/v1/admin/settings/developer", strings.NewReader(body))
		r.Header.Set("X-FinalFM-Admin", "true")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		other.updateDeveloperSettings(w, r)
		if w.Code != http.StatusOK {
			return fmt.Errorf("other server switch-off failed: %d %s", w.Code, w.Body.String())
		}
		return work.Err()
	}
	s.prepareDeveloperStories(ctx)
	settings, err := s.Store.DeveloperSettings(ctx)
	if err != nil || settings.PrepareStories != "on_play" {
		t.Fatal("other server did not persist switch-off", settings, err)
	}
	if len(judge.calls) != 1 || s.NewsStatus().Producing {
		t.Fatal("persisted switch-off did not stop the background batch", judge.calls)
	}
	s.prepareDeveloperStories(ctx)
	if len(judge.calls) != 1 {
		t.Fatal("disabled preparation resumed judging", judge.calls)
	}
}

func TestDeveloperJudgingDoesNotQueueBehindForegroundWriter(t *testing.T) {
	s, writer, _ := developerPreparationFixture(t)
	ctx := context.Background()
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-20*24*time.Hour), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	judge := &developerStoryJudge{answer: `{"fit":true,"weight":"segment","kind":"news","reason":"Useful fictional reporting."}`}
	s.Producer.JudgeTextProvider = func(context.Context) providers.TextProvider { return judge }
	pool, err := s.Producer.ListeningPool(ctx, "", false, developerPreparationAt)
	if err != nil || len(pool) == 0 {
		t.Fatal("missing foreground candidate", pool, err)
	}
	writer.started = make(chan struct{})
	release := make(chan struct{})
	writer.release = release
	defer close(release)
	done := make(chan error, 1)
	go func() {
		_, err := s.Producer.PrepareListening(ctx, pool[0].CoverageID, "", false)
		done <- err
	}()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("foreground writer did not start")
	}
	before := len(judge.calls)
	developerJudgeImport(t, s, developerJudgeReport("Unjudged arrival during writing", developerPreparationAt), developerPreparationAt)
	backgroundDone := make(chan struct{})
	go func() { s.prepareDeveloperStories(ctx); close(backgroundDone) }()
	select {
	case <-backgroundDone:
	case <-time.After(time.Second):
		t.Fatal("optional judging queued behind foreground writing")
	}
	if len(judge.calls) != before {
		t.Fatal("optional judge ran while foreground held the station writer")
	}
	// Release the foreground before fixture cleanup closes its store.
	release <- struct{}{}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func developerMeteredJudge(t *testing.T, s *Server, judge *developerStoryJudge) providers.TextProvider {
	t.Helper()
	client := &http.Client{Transport: developerPreparationRoundTrip(func(r *http.Request) (*http.Response, error) {
		var request struct{ Input string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			return nil, err
		}
		var input map[string]any
		if err := json.Unmarshal([]byte(request.Input), &input); err != nil {
			return nil, err
		}
		raw, err := judge.GenerateJSON(r.Context(), providers.JSONRequest{Task: "story_judge", Input: input})
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(map[string]any{"output": []any{map[string]any{"content": []any{map[string]any{"type": "output_text", "text": string(raw)}}}}, "usage": map[string]int{"input_tokens": 20, "output_tokens": 10}})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	rpm := 1.0
	definition := providers.ProviderDefinition{ID: "openai", Name: "Local fixture", APIType: "openai", BaseURL: "https://judge.fixture.invalid/v1", Limits: providers.ProviderLimits{RequestsPerMinute: &rpm, MaxAttempts: 1, MaxRetryWaitSeconds: 60}}
	provider, _, err := providers.NewRegistry().Build(providers.Config{TextProvider: "openai", TextModel: "fixture-judge", SpeechProvider: "none", OpenAIKey: "fictional", ProviderDefinitions: map[string]providers.ProviderDefinition{"openai": definition}}, client)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pricing, err := s.Store.PricingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	info := provider.Info()
	pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "2", Source: "fictional fixture"})
	if _, err := s.Store.SavePricing(ctx, pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	budget := usage.MicroUSD(1_000_000)
	policy := usage.ProductionPolicy{Limits: &usage.ProductionLimits{PeriodStart: developerPreparationAt.Add(-time.Hour), PeriodEnd: developerPreparationAt.Add(time.Hour), BudgetMicroUSD: &budget, ConcurrentAttempts: 2, ConcurrentJobs: 2, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: &budget, ConcurrentAttempts: 2, ConcurrentJobs: 2}}}, Weekly: &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 0, SharedMicroUSD: 100_000}}
	current, _ := s.Store.ProductionPolicy(ctx)
	if _, err := s.Store.SaveProductionPolicy(ctx, policy, current.Version); err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: s.Store, Now: func() time.Time { return developerPreparationAt }}
	if err := providers.ConfigureAdmission(provider, gate); err != nil {
		t.Fatal(err)
	}
	s.Production, s.Producer.Admission = gate, gate
	s.Producer.JudgeTextProvider = func(context.Context) providers.TextProvider { return provider }
	return provider
}

func TestDeveloperJudgingAdmissionPacingAndSharedBilling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, judge := developerJudgingFixture(t)
		ctx := context.Background()
		channel := s.Producer.SnapshotChannel()
		developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-20*24*time.Hour), 500)
		developerSetPreparation(t, s, "ahead_of_time")
		for i := range 2 {
			at := developerPreparationAt.Add(-time.Duration(i) * time.Hour)
			developerJudgeImport(t, s, developerJudgeReport(fmt.Sprintf("Paced fixture %d", i), at), at)
		}
		developerMeteredJudge(t, s, judge)
		_, release, err := s.Production.BeginJob(usage.WithScope(ctx, channel.ID, "listener", "story_judge"))
		if err != nil {
			t.Fatal(err)
		}
		s.prepareDeveloperStories(ctx)
		if len(judge.calls) != 0 {
			t.Fatal("background judge consumed the listener's reserved slot")
		}
		release()
		started := time.Now()
		s.prepareDeveloperStories(ctx)
		s.prepareDeveloperStories(ctx)
		if len(judge.calls) != 1 || time.Since(started) != 0 || s.Production.Running().Jobs != 0 {
			t.Fatal("judge bought duplicate advice or held admission waiting for pacing", judge.calls, s.Production.Running())
		}
		_, release, err = s.Production.BeginJob(usage.WithScope(ctx, channel.ID, "listener", "story_judge"))
		if err != nil {
			t.Fatal("deferred judge retained the listener's slot", err)
		}
		release()
		time.Sleep(time.Minute)
		s.prepareDeveloperStories(ctx)
		s.prepareDeveloperStories(ctx)
		events, err := s.Store.UsageEvents(ctx, time.Time{}, channel.ID)
		if err != nil || len(events) != 2 || len(judge.calls) != 2 {
			t.Fatal("deferred claim did not recover or cached judgments were repurchased", len(events), judge.calls, err)
		}
		for _, event := range events {
			if event.Stage != "story_judge" || event.Admission == nil || event.Admission.State != "settled" || event.EstimatedUSD == nil || !usage.SharedStage(event.Stage) {
				t.Fatal("judge lost Shared accounting", event)
			}
		}
		for _, call := range judge.calls {
			if !call.background {
				t.Fatal("judge lost pacing priority", call)
			}
		}
	})
}

func TestDeveloperJudgingFailedReceiptDoesNotBuyAgain(t *testing.T) {
	s, judge := developerJudgingFixture(t)
	developerRecordPlayed(t, s, s.Producer.SnapshotChannel(), developerPreparationAt.Add(-20*24*time.Hour), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	developerJudgeImport(t, s, developerJudgeReport("Failed advice fixture", developerPreparationAt), developerPreparationAt)
	judge.run = func(context.Context) error { return errors.New("fixture dispatched failure") }
	s.prepareDeveloperStories(context.Background())
	s.prepareDeveloperStories(context.Background())
	if len(judge.calls) != 1 {
		t.Fatal("failed judge receipt became an automatic paid loop", judge.calls)
	}
}

func TestDeveloperJudgingProductionControls(t *testing.T) {
	for _, scenario := range []string{"stopped", "shared_empty", "single_job_slot", "judge_disabled"} {
		t.Run(scenario, func(t *testing.T) {
			s, judge := developerJudgingFixture(t)
			ctx := context.Background()
			developerRecordPlayed(t, s, s.Producer.SnapshotChannel(), developerPreparationAt.Add(-20*24*time.Hour), 500)
			developerSetPreparation(t, s, "ahead_of_time")
			developerJudgeImport(t, s, developerJudgeReport("Blocked advice fixture", developerPreparationAt), developerPreparationAt)
			developerMeteredJudge(t, s, judge)
			policy, err := s.Store.ProductionPolicy(ctx)
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "stopped":
				policy.Stopped = true
			case "shared_empty":
				policy.Weekly.SharedMicroUSD = 0
			case "single_job_slot":
				policy.Limits.ConcurrentJobs = 1
			case "judge_disabled":
				enabled := false
				policy.AIStoryJudge = &enabled
			}
			if _, err := s.Store.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
				t.Fatal(err)
			}
			s.prepareDeveloperStories(ctx)
			events, err := s.Store.UsageEvents(ctx, time.Time{}, "")
			if err != nil || len(events) != 0 || len(judge.calls) != 0 || s.Production.Running().Jobs != 0 {
				t.Fatal("blocked judge dispatched, charged or held a job", events, judge.calls, s.Production.Running(), err)
			}
		})
	}
}

func TestDeveloperJudgingReusesRequestJudgment(t *testing.T) {
	s, judge := developerJudgingFixture(t)
	ctx := context.Background()
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-20*24*time.Hour), 500)
	developerJudgeImport(t, s, developerJudgeReport("Shared advice fixture", developerPreparationAt), developerPreparationAt)
	judge.answer = `{"fit":true,"weight":"segment","kind":"news","reason":"Useful fictional reporting."}`
	pool, err := s.Producer.ListeningPool(ctx, "", false, developerPreparationAt)
	if err != nil || len(pool) != 1 {
		t.Fatal("missing explicit preparation candidate", pool, err)
	}
	prepared, err := s.Producer.PrepareListening(ctx, pool[0].CoverageID, "", false)
	if err != nil || len(judge.calls) != 1 || judge.calls[0].background {
		t.Fatal("explicit preparation did not judge its story", prepared, judge.calls, err)
	}
	developerSetPreparation(t, s, "ahead_of_time")
	s.prepareDeveloperStories(ctx)
	if len(judge.calls) != 1 {
		t.Fatal("background path bought the explicit path's cached judgment again", judge.calls)
	}
	developerJudgeImport(t, s, developerJudgeReport("Background advice fixture", developerPreparationAt), developerPreparationAt)
	s.prepareDeveloperStories(ctx)
	pool, err = s.Producer.ListeningPool(ctx, "", false, developerPreparationAt)
	if err != nil || len(judge.calls) != 2 || !judge.calls[1].background {
		t.Fatal("background path did not judge the arrival", pool, judge.calls, err)
	}
	for _, candidate := range pool {
		if candidate.Title == "Background advice fixture" {
			if _, err := s.Producer.PrepareListening(ctx, candidate.CoverageID, "", false); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(judge.calls) != 2 {
		t.Fatal("explicit path bought the background path's cached judgment again", judge.calls)
	}
}

func TestDeveloperJudgingStationFailureDoesNotStarveOtherStations(t *testing.T) {
	s, judge := developerJudgingFixture(t)
	ctx := context.Background()
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-20*24*time.Hour), 500)
	other := channel
	other.ID, other.Name = "healthy-later-station", "Healthy later station"
	other, err := s.Store.CreateChannel(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	developerRecordPlayed(t, s, other, developerPreparationAt.Add(-20*24*time.Hour), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	developerJudgeImport(t, s, developerJudgeReport("Independent station advice", developerPreparationAt), developerPreparationAt)
	judge.run = func(ctx context.Context) error {
		if usage.Scope(ctx).StationID == channel.ID {
			return errors.New("fixture station-specific failure")
		}
		return nil
	}
	s.prepareDeveloperStories(ctx)
	if len(judge.calls) != 2 || judge.calls[0].scope.StationID != channel.ID || judge.calls[1].scope.StationID != other.ID {
		t.Fatal("one station's failure starved another station", judge.calls)
	}
}
