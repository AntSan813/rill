package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/testutil"
	"github.com/AntSan813/rill/internal/usage"
)

var matchingAt = time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)

type matchingFixture struct {
	Articles map[string]domain.Article `json:"articles"`
	Pairs    []struct {
		Event string   `json:"event"`
		IDs   []string `json:"article_ids"`
	} `json:"pairs"`
	Groups map[string]struct {
		IDs []string `json:"article_ids"`
	} `json:"groups"`
}

func readMatchingFixture(t *testing.T) matchingFixture {
	t.Helper()
	raw, err := os.ReadFile("../curation/testdata/story_matching.json")
	var fixture matchingFixture
	if err != nil || json.Unmarshal(raw, &fixture) != nil {
		t.Fatal("missing frozen matching fixture", err)
	}
	return fixture
}

type scriptedMatcher struct {
	calls    int
	mode     string
	answer   json.RawMessage
	err      error
	choose   func(context.Context, providers.JSONRequest) (json.RawMessage, error)
	requests []providers.JSONRequest
	scopes   []usage.Operation
}

func (w *scriptedMatcher) Info() providers.Info {
	mode := w.mode
	if mode == "" {
		mode = "generated"
	}
	return providers.Info{Name: "fictional-matcher", Model: "scripted-events", Mode: mode}
}

func (w *scriptedMatcher) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	w.calls++
	w.requests = append(w.requests, request)
	w.scopes = append(w.scopes, usage.Scope(ctx))
	if w.choose != nil {
		return w.choose(ctx, request)
	}
	return w.answer, w.err
}

var matchAnswer = testutil.MatchAnswer

func matchingDatabase(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "matching.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.EnsureChannel(context.Background(), domain.DefaultChannel()); err != nil {
		t.Fatal(err)
	}
	return db, path
}

func installMatcher(db *store.Store, w providers.TextProvider, gate *usage.Gate) {
	db.SetStoryMatcher(editorial.NewStoryMatcher(db, func(context.Context) providers.TextProvider { return w }, gate), domain.DefaultChannel().ID)
}

func matchingPair() (domain.Article, domain.Article) {
	first := domain.Article{URL: "https://company.example/atlas", Publisher: "Atlas", Title: "Atlas unveils Nighthawk for robotic surgery", Excerpt: "Nighthawk launches with a surgical simulation toolkit", PublishedAt: matchingAt.Add(-time.Hour)}
	second := domain.Article{URL: "https://news.example/nighthawk", Publisher: "News", Title: "Nighthawk robot simulator arrives from Atlas", Excerpt: first.Excerpt, PublishedAt: matchingAt.Add(-30 * time.Minute)}
	return first, second
}

func importMatching(t *testing.T, db *store.Store, articles ...domain.Article) store.ImportResult {
	t.Helper()
	result, err := db.Import(context.Background(), articles, matchingAt)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func storyForArticle(article domain.Article) string {
	return domain.Hash("story", domain.Hash(article.URL))
}

func TestStoryMatchingRealPairsScriptedPlumbing(t *testing.T) {
	fixture := readMatchingFixture(t)
	for _, pair := range fixture.Pairs {
		t.Run(pair.Event, func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := fixture.Articles[pair.IDs[0]], fixture.Articles[pair.IDs[1]]
			importMatching(t, db, first)
			before, err := db.Story(context.Background(), storyForArticle(first))
			if err != nil {
				t.Fatal(err)
			}
			w := &scriptedMatcher{answer: matchAnswer(1, 0, .96)}
			installMatcher(db, w, nil)
			result := importMatching(t, db, second)
			after, _ := db.Story(context.Background(), before.ID)
			if w.calls != 1 || result.NewStories != 0 || len(after.Sources) != 2 || after.Version != before.Version+1 {
				t.Fatalf("cross-outlet attachment failed: calls=%d import=%+v story=%+v", w.calls, result, after)
			}
			incoming, _ := domain.NormalizeArticle(second, matchingAt)
			development, _ := curation.Development(incoming, before)
			wantDevelopment := before.Development()
			if development {
				wantDevelopment++
			}
			if after.Development() != wantDevelopment || !strings.HasPrefix(after.ChangeReason, "Matched by AI: same event as ") {
				t.Fatalf("changed development contract or missing admin history: %+v", after)
			}
			detail, err := db.Report(context.Background(), incoming.ID)
			if err != nil || detail.Matching == nil || detail.Matching.StoryID != before.ID || detail.Matching.Model != "scripted-events" || detail.Matching.PromptVersion != editorial.StoryMatchingPromptVersion || detail.Matching.Status != "matched" || detail.Matching.Confidence == nil || *detail.Matching.Confidence != .96 {
				t.Fatalf("missing audit detail: %+v %v", detail, err)
			}
			if w.scopes[0].Stage != "story_matching" || w.scopes[0].ResourceID != incoming.ID || w.scopes[0].StationID != domain.DefaultChannel().ID || w.requests[0].Instructions != editorial.StoryMatchingInstructions || w.requests[0].MaxOutputTokens != domain.StoryMatchOutputTokens {
				t.Fatalf("wrong matcher request or usage: %+v %+v", w.scopes, w.requests)
			}
			importMatching(t, db, second)
			second.Title += " (correction)"
			importMatching(t, db, second)
			if w.calls != 1 {
				t.Fatal("assigned report was purchased again")
			}
		})
	}
}

func TestStoryMatchingPublisherSeriesInOneAtomicBatch(t *testing.T) {
	fixture := readMatchingFixture(t)
	for _, name := range []string{"google_health_launch_2026-10-12", "world_teachers_day_2026-10-05", "amazon_data_center_nda_series", "white_house_super_intelligence_event"} {
		t.Run(name, func(t *testing.T) {
			db, _ := matchingDatabase(t)
			group := fixture.Groups[name]
			articles := []domain.Article{}
			for _, id := range group.IDs {
				articles = append(articles, fixture.Articles[id])
			}
			w := &scriptedMatcher{answer: matchAnswer(1, 0, .95)}
			installMatcher(db, w, nil)
			result := importMatching(t, db, articles...)
			stories, _ := db.Stories(context.Background())
			if result.NewStories != 1 || len(stories) != 1 || len(stories[0].Sources) != len(articles) || w.calls != len(articles)-1 {
				t.Fatalf("same-batch series fragmented: %+v, stories=%d, calls=%d", result, len(stories), w.calls)
			}
			outlets := []string{}
			for _, report := range stories[0].Sources {
				outlets = append(outlets, report.Publisher)
			}
			if len(domain.Unique(outlets)) != 1 {
				t.Fatal("publisher posts manufactured independent outlets")
			}
		})
	}
}

func TestStoryMatchingNoneLowConfidenceMalformedAndFailureRetained(t *testing.T) {
	first, second := matchingPair()
	for _, test := range []struct {
		name, status string
		answer       json.RawMessage
		err          error
	}{
		{"none", "none", matchAnswer(1, -1, .05), nil},
		{"low confidence", "low_confidence", matchAnswer(1, 0, .84), nil},
		{"extra candidate", "deferred", json.RawMessage(`{"candidates":{"C1":{"relation":"same_event","p_same_event":0.99},"C2":{"relation":"unrelated","p_same_event":0.1}},"new_facts":false,"reason":"Extra candidate"}`), nil},
		{"missing confidence", "deferred", json.RawMessage(`{"candidates":{"C1":{"relation":"unrelated"}},"new_facts":false,"reason":"Unrelated news"}`), nil},
		{"missing choice", "deferred", json.RawMessage(`{"candidates":{"C1":{"p_same_event":0.99}},"new_facts":false,"reason":"Unrelated news"}`), nil},
		{"null confidence", "deferred", json.RawMessage(`{"candidates":{"C1":{"relation":"unrelated","p_same_event":null}},"new_facts":false,"reason":"Unrelated news"}`), nil},
		{"invalid confidence", "deferred", matchAnswer(1, 0, 1.1), nil},
		{"empty reason", "none", json.RawMessage(`{"candidates":{"C1":{"relation":"unrelated","p_same_event":0.01}},"new_facts":false,"reason":" "}`), nil},
		{"malformed", "deferred", json.RawMessage(`{`), nil},
		{"multiple JSON values", "deferred", append(matchAnswer(1, -1, .05), []byte(`{}`)...), nil},
		{"unexpected field", "deferred", json.RawMessage(`{"candidates":{"C1":{"relation":"unrelated","p_same_event":0.01}},"new_facts":false,"reason":"Unrelated","ignored":true}`), nil},
		{"provider failure", "failed", nil, providers.ErrUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, path := matchingDatabase(t)
			importMatching(t, db, first)
			w := &scriptedMatcher{answer: test.answer, err: test.err}
			installMatcher(db, w, nil)
			importMatching(t, db, second)
			stories, _ := db.Stories(context.Background())
			report, _ := domain.NormalizeArticle(second, matchingAt)
			decision, err := db.StoryMatchDecision(context.Background(), report.ID)
			if err != nil || len(stories) != 2 || decision.Status != test.status || decision.StoryID != "" || w.calls != 1 {
				t.Fatalf("unsafe match or lost fallback: stories=%d decision=%+v calls=%d error=%v", len(stories), decision, w.calls, err)
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			m := editorial.NewStoryMatcher(db, func(context.Context) providers.TextProvider { return w }, nil)
			candidate, _ := db.Story(context.Background(), storyForArticle(first))
			retained := m.Match(context.Background(), report, []domain.Story{candidate}, domain.DefaultChannel().ID, matchingAt)
			if retained == nil || retained.Status != test.status || w.calls != 1 {
				t.Fatal("failed/none/uncertain decision was re-asked after reopen")
			}
		})
	}
}

func TestStoryMatchingSameCompanyDifferentNewsAndExactFastPath(t *testing.T) {
	fixture := readMatchingFixture(t)
	for _, ids := range [][]string{{"dec620cb7225d2434a9b02e6", "3d7b9aab56c8f4fe22c00cc0"}, {"a097ef0d441a7216b7cd0e23", "d6b9f5e651b1891e950e0096"}, {"6b2b07b69aa63512d190a378", "8c74b81f618ade177a2002c1"}} {
		t.Run(ids[1], func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := fixture.Articles[ids[0]], fixture.Articles[ids[1]]
			// Align dates for the otherwise eight-day-separated GPT releases so
			// this negative exercises identity, rather than only the time guard.
			first.PublishedAt, second.PublishedAt = matchingAt.Add(-time.Hour), matchingAt.Add(-30*time.Minute)
			importMatching(t, db, first)
			w := &scriptedMatcher{answer: matchAnswer(1, -1, .05)}
			installMatcher(db, w, nil)
			importMatching(t, db, second)
			stories, _ := db.Stories(context.Background())
			if len(stories) != 2 || w.calls != 1 {
				t.Fatalf("same-company negative failed: stories=%d calls=%d", len(stories), w.calls)
			}
		})
	}
	t.Run("exact fast path", func(t *testing.T) {
		db, _ := matchingDatabase(t)
		first, second := matchingPair()
		second.Title = first.Title
		w := &scriptedMatcher{err: errors.New("exact matching must not call a provider")}
		installMatcher(db, w, nil)
		result := importMatching(t, db, first, second)
		if result.NewStories != 1 || result.EvidenceOnly != 1 || w.calls != 0 {
			t.Fatalf("exact rule changed or purchased: %+v calls=%d", result, w.calls)
		}
	})
}

func TestStoryMatchingPreviewMissingNoCandidatesAndCanceledFallback(t *testing.T) {
	for _, mode := range []string{"preview", "missing", "unrelated", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			w := &scriptedMatcher{mode: "preview"}
			var provider providers.TextProvider = w
			if mode == "missing" {
				provider = nil
			}
			if mode == "unrelated" {
				w.mode = "generated"
				second.URL = "https://news.example/archaeology"
				second.Title = "Underwater archaeological discovery"
				second.Excerpt = "Ancient pottery recovered from seabed"
			}
			if mode == "canceled" {
				w.mode = "generated"
				w.choose = func(ctx context.Context, _ providers.JSONRequest) (json.RawMessage, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}
			installMatcher(db, provider, nil)
			ctx := context.Background()
			if mode == "canceled" {
				// Matching leaves settlement/audit time before the parent deadline.
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, domain.StoryMatchSettlementMargin+domain.StoryMatchStartFloor-time.Nanosecond)
				defer cancel()
			}
			started := time.Now()
			result, err := db.Import(ctx, []domain.Article{second}, matchingAt)
			if err != nil || result.NewStories != 1 || time.Since(started) > time.Second {
				t.Fatalf("optional matching blocked acquisition: %+v %v", result, err)
			}
			want := 0
			if mode == "canceled" {
				want = 0
				report, _ := domain.NormalizeArticle(second, matchingAt)
				decision, err := db.StoryMatchDecision(context.Background(), report.ID)
				if err != nil || decision.Status != "deferred" || decision.Failure != "pacing" || decision.Attempts != 0 {
					t.Fatal("timeout receipt lost", decision, err)
				}
			}
			if w.calls != want {
				t.Fatalf("wrong fallback calls: %d", w.calls)
			}
		})
	}
}

type matchingRoundTrip func(*http.Request) (*http.Response, error)

func (f matchingRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func meteredMatchingProvider(t *testing.T, db *store.Store, gate *usage.Gate, reply json.RawMessage, onSend func(*http.Request)) providers.TextProvider {
	t.Helper()
	client := &http.Client{Transport: matchingRoundTrip(func(r *http.Request) (*http.Response, error) {
		if onSend != nil {
			onSend(r)
		}
		envelope := map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]any{"text": string(reply)}}}}}, "usageMetadata": map[string]any{"promptTokenCount": 100, "candidatesTokenCount": 40}}
		raw, _ := json.Marshal(envelope)
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})}
	writer, _, err := providers.NewRegistry().Build(providers.Config{TextProvider: "gemini", SpeechProvider: "none", GeminiKey: "fictional", GeminiBaseURL: "https://matcher-fixture.invalid", TextModel: providers.DefaultGeminiTextModel}, client)
	if err != nil {
		t.Fatal(err)
	}
	providers.RecordUsage(writer, db)
	if err = providers.ConfigureAdmission(writer, gate); err != nil {
		t.Fatal(err)
	}
	return writer
}

func matchingPolicy(t *testing.T, db *store.Store) *usage.Gate {
	t.Helper()
	amount := usage.MicroUSD(1000000)
	policy := usage.ProductionPolicy{Limits: &usage.ProductionLimits{PeriodStart: matchingAt.Add(-time.Hour), PeriodEnd: matchingAt.Add(time.Hour), BudgetMicroUSD: &amount, ConcurrentJobs: 2, ConcurrentAttempts: 2, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: &amount, ConcurrentJobs: 2, ConcurrentAttempts: 2}}}}
	if _, err := db.SaveProductionPolicy(context.Background(), policy, 1); err != nil {
		t.Fatal(err)
	}
	return &usage.Gate{Repository: db, Now: func() time.Time { return matchingAt }}
}

func TestStoryMatchingUsesDurableTransportAdmissionAndFallbacks(t *testing.T) {
	for _, mode := range []string{"funded", "stop", "inactive", "exhausted", "unpriced", "busy", "stop at dispatch"} {
		t.Run(mode, func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			gate := matchingPolicy(t, db)
			calls := 0
			writer := meteredMatchingProvider(t, db, gate, matchAnswer(1, 0, .96), func(r *http.Request) {
				calls++
				reserved, ok := usage.Reservation(r.Context())
				if !ok || reserved.Stage != "story_matching" || reserved.Admission == nil || reserved.Admission.State != "reserved" {
					t.Fatal("dispatch preceded durable labeled admission", reserved)
				}
				events, err := db.UsageEvents(context.Background(), time.Time{}, domain.DefaultChannel().ID)
				if err != nil || len(events) != 1 || events[0].ID != reserved.ID {
					t.Fatal("reservation not durable before dispatch", events, err)
				}
			})
			settings, _ := db.PricingSettings(context.Background())
			settings.Rates = []usage.Rate{{Provider: writer.Info().Name, Model: writer.Info().Model, Namespace: writer.Info().Namespace, InputPerMillion: "1", OutputPerMillion: "1", Source: "fictional in-memory transport"}}
			if mode == "unpriced" {
				settings.Rates = nil
			}
			if _, err := db.SavePricing(context.Background(), settings, settings.Version); err != nil {
				t.Fatal(err)
			}
			if mode != "funded" && mode != "unpriced" && mode != "stop at dispatch" {
				policy, _ := db.ProductionPolicy(context.Background())
				switch mode {
				case "stop":
					policy.Stopped = true
				case "inactive":
					policy.Limits.PeriodEnd = matchingAt
				case "exhausted":
					zero := usage.MicroUSD(0)
					policy.Limits.Payers[0].BudgetMicroUSD = &zero
				}
				if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
					t.Fatal(err)
				}
			}
			getter := func(context.Context) providers.TextProvider { return writer }
			var releaseBusy func()
			if mode == "busy" {
				policy, _ := db.ProductionPolicy(context.Background())
				policy.Limits.ConcurrentJobs = 1
				if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
					t.Fatal(err)
				}
				_, release, err := gate.BeginJob(usage.WithScope(context.Background(), domain.DefaultChannel().ID, "other-work", ""))
				if err != nil {
					t.Fatal(err)
				}
				releaseBusy = release
				defer release()
			}
			if mode == "stop at dispatch" {
				// Read-only adapter admission still sees the current Stop policy
				// after the matching job has been admitted and its claim persisted.
				getter = func(context.Context) providers.TextProvider {
					return &stopBeforeMatchingDispatch{writer: writer, db: db}
				}
			}
			db.SetStoryMatcher(editorial.NewStoryMatcher(db, getter, gate), domain.DefaultChannel().ID)
			result := importMatching(t, db, second)
			if releaseBusy != nil {
				releaseBusy()
			}
			want := 0
			if mode == "funded" {
				want = 1
			}
			if calls != want || result.NewStories != 1-want {
				t.Fatalf("admission was bypassed or blocked feed import: %s calls=%d %+v", mode, calls, result)
			}
			events, err := db.UsageEvents(context.Background(), time.Time{}, domain.DefaultChannel().ID)
			if err != nil || len(events) != want {
				t.Fatal("bad attempt accounting", events, err)
			}
			if want == 1 && (events[0].Admission.State != "settled" || events[0].Stage != "story_matching" || events[0].EstimatedUSD == nil || events[0].Tokens == nil) {
				t.Fatal("matcher settlement missing", events)
			}
			if gate.Running().Jobs != 0 || gate.Running().Attempts != 0 {
				t.Fatal("matching leaked capacity")
			}
		})
	}
}

type stopBeforeMatchingDispatch struct {
	writer providers.TextProvider
	db     *store.Store
}

func (w *stopBeforeMatchingDispatch) Info() providers.Info { return w.writer.Info() }
func (w *stopBeforeMatchingDispatch) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	policy, err := w.db.ProductionPolicy(ctx)
	if err != nil {
		return nil, err
	}
	policy.Stopped = true
	if _, err = w.db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		return nil, err
	}
	return w.writer.GenerateJSON(ctx, request)
}

func TestStoryMatchingConcurrentImportsSeeNewOutlet(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	w := &scriptedMatcher{choose: func(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
		raw, _ := json.Marshal(request.Input)
		var input struct {
			Candidates []struct {
				ID string `json:"id"`
			} `json:"earlier_items"`
		}
		if err := json.Unmarshal(raw, &input); err != nil || len(input.Candidates) != 1 {
			return nil, fmt.Errorf("bad candidate count: %s", raw)
		}
		return matchAnswer(len(input.Candidates), 0, .95), nil
	}}
	installMatcher(db, w, nil)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, report := range []domain.Article{first, second} {
		wg.Add(1)
		go func(report domain.Article) {
			defer wg.Done()
			_, err := db.Import(context.Background(), []domain.Article{report}, matchingAt)
			errs <- err
		}(report)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	stories, _ := db.Stories(context.Background())
	if len(stories) != 1 || len(stories[0].Sources) != 2 || w.calls != 1 {
		t.Fatalf("simultaneous outlets fragmented: %+v calls=%d", stories, w.calls)
	}
}

func matchingSource(t *testing.T, db *store.Store, owner string, topic domain.Topic) (domain.Source, domain.Connection) {
	t.Helper()
	source, err := db.SaveSource(context.Background(), domain.Source{Name: "Matching " + owner, OwnerID: owner, Kind: "rss", URL: "https://feed.example/rss", Access: "public", Enabled: true}, 0, matchingAt)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := db.SaveConnection(context.Background(), domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, matchingAt)
	if err != nil {
		t.Fatal(err)
	}
	return source, connection
}

func TestStoryMatchingOwnedEvidenceAndPayerStationStayScoped(t *testing.T) {
	db, _ := matchingDatabase(t)
	ctx := context.Background()
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Everything matching", Enabled: true}, 0, matchingAt)
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]domain.Source{}
	connections := map[string]domain.Connection{}
	for _, owner := range []string{"", "alice", "bob"} {
		sources[owner], connections[owner] = matchingSource(t, db, owner, topic)
		if owner != "" {
			station := domain.DefaultChannel()
			station.ID, station.OwnerID, station.SourceIDs = "station-"+owner, owner, []string{sources[owner].ID}
			if _, err = db.EnsureChannel(ctx, station); err != nil {
				t.Fatal(err)
			}
		}
		first, _ := matchingPair()
		first.Excerpt = owner + "_SENTINEL surgical simulation toolkit for Nighthawk"
		if _, err = db.ImportSource(ctx, sources[owner], []domain.Connection{connections[owner]}, []domain.Article{first}, 0, matchingAt); err != nil {
			t.Fatal(err)
		}
	}
	w := &scriptedMatcher{choose: func(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
		raw, _ := json.Marshal(request.Input)
		var input struct {
			Article    struct{ Excerpt string }       `json:"new_item"`
			Candidates []struct{ ID, Excerpt string } `json:"earlier_items"`
		}
		if err = json.Unmarshal(raw, &input); err != nil || len(input.Candidates) != 1 {
			t.Fatal("cross-scope candidate leaked", string(raw), err)
		}
		marker := strings.Fields(input.Article.Excerpt)[0]
		if !strings.Contains(input.Candidates[0].Excerpt, marker) {
			t.Fatal("other owner's evidence reached matcher", string(raw))
		}
		return matchAnswer(len(input.Candidates), 0, .97), nil
	}}
	installMatcher(db, w, nil)
	for _, owner := range []string{"", "alice", "bob"} {
		_, second := matchingPair()
		second.AcquisitionScope = "forged-other-owner"
		second.Excerpt = owner + "_SENTINEL surgical simulation toolkit for Nighthawk"
		if _, err = db.ImportSource(ctx, sources[owner], []domain.Connection{connections[owner]}, []domain.Article{second}, 0, matchingAt); err != nil {
			t.Fatal(err)
		}
		station := domain.DefaultChannel().ID
		if owner != "" {
			station = "station-" + owner
		}
		if w.scopes[len(w.scopes)-1].StationID != station {
			t.Fatal("wrong persisted owner station for matching charge", w.scopes)
		}
	}
	stories, _ := db.Stories(ctx)
	if len(stories) != 3 || w.calls != 3 {
		t.Fatalf("scope fragment or collision: %+v calls=%d", stories, w.calls)
	}
	for _, story := range stories {
		if len(story.Sources) != 2 {
			t.Fatal("same-scope source not attached", story)
		}
		for _, report := range story.Sources {
			if report.AcquisitionScope != story.AcquisitionScope {
				t.Fatal("scope changed", story)
			}
		}
	}
}

func TestStoryMatchingSupersededSourceKeepsReceiptAndAtomicImport(t *testing.T) {
	db, _ := matchingDatabase(t)
	ctx := context.Background()
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Everything matching", Enabled: true}, 0, matchingAt)
	if err != nil {
		t.Fatal(err)
	}
	source, connection := matchingSource(t, db, "", topic)
	first, second := matchingPair()
	if _, err = db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{first}, 0, matchingAt); err != nil {
		t.Fatal(err)
	}
	w := &scriptedMatcher{choose: func(_ context.Context, _ providers.JSONRequest) (json.RawMessage, error) {
		updated := source
		updated.Name = "Edited during matching"
		if _, err = db.SaveSource(ctx, updated, source.Version, matchingAt); err != nil {
			t.Fatal(err)
		}
		return matchAnswer(1, 0, .96), nil
	}}
	installMatcher(db, w, nil)
	if _, err = db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{second}, 0, matchingAt); !errors.Is(err, store.ErrConflict) {
		t.Fatal("obsolete source result imported", err)
	}
	report, _ := domain.NormalizeArticle(second, matchingAt)
	if _, err = db.Report(ctx, report.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("failed source import leaked article", err)
	}
	decision, err := db.StoryMatchDecision(ctx, report.ID)
	if err != nil || decision.Status != "matched" {
		t.Fatal("paid matching receipt lost on import rollback", decision, err)
	}
	source, err = db.Source(ctx, source.ID)
	if err != nil {
		t.Fatal(err)
	}
	currentConnections, err := db.Connections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, current := range currentConnections {
		if current.SourceID == source.ID && current.TopicID == connection.TopicID {
			connection = current
		}
	}
	if _, err = db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{second}, 0, matchingAt); err != nil {
		t.Fatal(err)
	}
	if w.calls != 1 {
		t.Fatal("rollback repurchased matching")
	}
	stories, _ := db.Stories(ctx)
	if len(stories) != 1 || len(stories[0].Sources) != 2 {
		t.Fatal("retained receipt was not applied", stories)
	}
}

func TestStoryMatchingPendingClaimAndInvalidBatchDoNotCallAgain(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	w := &scriptedMatcher{answer: matchAnswer(1, 0, .96)}
	installMatcher(db, w, nil)
	bad := second
	bad.URL = "file:///invalid"
	if _, err := db.Import(context.Background(), []domain.Article{second, bad}, matchingAt); err == nil {
		t.Fatal("invalid batch accepted")
	}
	if w.calls != 0 {
		t.Fatal("invalid batch spent on AI")
	}
	report, _ := domain.NormalizeArticle(second, matchingAt)
	claimed, err := db.ClaimStoryMatch(context.Background(), domain.StoryMatchDecision{ArticleID: report.ID, Status: "pending", CandidateIDs: []string{storyForArticle(first)}, At: matchingAt})
	if err != nil || !claimed {
		t.Fatal("claim failed", err)
	}
	importMatching(t, db, second)
	stories, _ := db.Stories(context.Background())
	if w.calls != 0 || len(stories) != 2 {
		t.Fatal("interrupted claim purchased again or merged", stories, w.calls)
	}
}

func TestStoryMatchingCorroborationPreservesPublishedSnapshotsAndFreshness(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	ctx := context.Background()
	before, err := db.Story(ctx, storyForArticle(first))
	if err != nil {
		t.Fatal(err)
	}
	segment := domain.Segment{ID: "matching-history", StoryID: before.ID, StoryVersion: before.Version, DevelopmentVersion: before.Development(), CacheKey: "matching-history", Sources: before.Sources, Hosts: domain.DefaultChannel().Hosts, CreatedAt: matchingAt}
	show := domain.Show{ID: "matching-show", ChannelID: domain.DefaultChannel().ID, CreatedAt: matchingAt, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: before.ID}}}
	if err = db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	w := &scriptedMatcher{answer: matchAnswer(1, 0, .95)}
	installMatcher(db, w, nil)
	result := importMatching(t, db, second)
	after, _ := db.Story(ctx, before.ID)
	published, _ := db.Segment(ctx, segment.ID)
	versions, _ := db.Versions(ctx, before.ID)
	if result.EvidenceOnly != 1 || result.Developments != 0 || after.Development() != before.Development() || !after.LatestPublishedAt.Equal(before.LatestPublishedAt) || domain.JSONHash(published) != domain.JSONHash(segment) || domain.JSONHash(versions[len(versions)-1]) != domain.JSONHash(before) {
		t.Fatal("matching rewrote publication/history or manufactured freshness", result, after, published, versions)
	}
}

func TestStoryMatchingChangedReportCannotApplyRetainedDecision(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	ctx := context.Background()
	report, _ := domain.NormalizeArticle(second, matchingAt)
	confidence := .96
	decision := domain.StoryMatchDecision{ArticleID: report.ID, EvidenceKey: curation.MatchEvidenceKey(report), CandidateIDs: []string{storyForArticle(first)}, StoryID: storyForArticle(first), Confidence: &confidence, Status: "pending", At: matchingAt}
	if claimed, err := db.ClaimStoryMatch(ctx, decision); err != nil || !claimed {
		t.Fatal("claim failed", err)
	}
	decision.Status = "matched"
	if err := db.FinishStoryMatch(ctx, decision); err != nil {
		t.Fatal(err)
	}
	w := &scriptedMatcher{answer: matchAnswer(1, -1, .05)}
	installMatcher(db, w, nil)
	second.Title = "Atlas closes an unrelated factory"
	second.Excerpt = "A manufacturing facility was closed after a flood"
	result := importMatching(t, db, second)
	detail, err := db.Report(ctx, report.ID)
	if err != nil || result.NewStories != 1 || detail.StoryID == decision.StoryID || w.calls != 1 || detail.Matching.Status != "none" || detail.Matching.EvidenceChanges != 1 {
		t.Fatal("stale report receipt attached changed news or repurchased it", result, detail, w.calls, err)
	}
}

func TestStoryMatchingUnclassifiedReportCanCorroborateExistingStory(t *testing.T) {
	db, _ := matchingDatabase(t)
	ctx := context.Background()
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Robotics matching", Keywords: []string{"robotic"}, Enabled: true}, 0, matchingAt)
	if err != nil {
		t.Fatal(err)
	}
	source, connection := matchingSource(t, db, "", topic)
	first, second := matchingPair()
	if _, err = db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{first}, 0, matchingAt); err != nil {
		t.Fatal(err)
	}
	if curation.MatchesTopic(second, topic) {
		t.Fatal("fixture does not reproduce due-topic exclusion")
	}
	w := &scriptedMatcher{answer: matchAnswer(1, 0, .95)}
	installMatcher(db, w, nil)
	result, err := db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{second}, 0, matchingAt)
	stories, _ := db.Stories(ctx)
	if err != nil || result.Added != 1 || len(stories) != 1 || len(stories[0].Sources) != 2 || w.calls != 1 {
		t.Fatal("AI attachment incorrectly required a newly matched topic", result, stories, w.calls, err)
	}
	third := second
	third.URL = "https://news.example/unrelated-announcement"
	third.Title = "Atlas announces a factory"
	third.Excerpt = "A new manufacturing facility"
	w.answer = matchAnswer(1, -1, .05)
	if _, err = db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{third}, 0, matchingAt); err != nil {
		t.Fatal(err)
	}
	stories, _ = db.Stories(ctx)
	if len(stories) != 1 || len(stories[0].Sources) != 2 || w.calls != 2 {
		t.Fatal("an unmatched unclassified report created a story or was never considered", stories, w.calls)
	}
}

type delayedMatchingUsage struct{ *store.Store }

func (db delayedMatchingUsage) RecordUsage(ctx context.Context, event usage.Event) error {
	// A write longer than the detached receipt timeout exercises transport settlement separately.
	const settlementLatency = 1200 * time.Millisecond
	timer := time.NewTimer(settlementLatency)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return ctx.Err()
	}
	return db.Store.RecordUsage(ctx, event)
}

func TestStoryMatchingLateFeedLeavesTransportSettlementAndImportTime(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	gate := matchingPolicy(t, db)
	gate.Repository = delayedMatchingUsage{db}
	sends := 0
	client := &http.Client{Transport: matchingRoundTrip(func(r *http.Request) (*http.Response, error) {
		sends++
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	writer, _, err := providers.NewRegistry().Build(providers.Config{TextProvider: "gemini", SpeechProvider: "none", GeminiKey: "fictional", GeminiBaseURL: "https://matcher-fixture.invalid", TextModel: providers.DefaultGeminiTextModel}, client)
	if err != nil {
		t.Fatal(err)
	}
	if err = providers.ConfigureAdmission(writer, gate); err != nil {
		t.Fatal(err)
	}
	settings, _ := db.PricingSettings(context.Background())
	settings.Rates = []usage.Rate{{Provider: writer.Info().Name, Model: writer.Info().Model, Namespace: writer.Info().Namespace, InputPerMillion: "1", OutputPerMillion: "1", Source: "fictional slow settlement"}}
	if _, err = db.SavePricing(context.Background(), settings, settings.Version); err != nil {
		t.Fatal(err)
	}
	installMatcher(db, writer, gate)
	ctx, cancel := context.WithTimeout(context.Background(), domain.StoryMatchSettlementMargin+domain.StoryMatchStartFloor+domain.StoryMatchAuditTimeout)
	defer cancel()
	result, err := db.Import(ctx, []domain.Article{second}, matchingAt)
	if err != nil || sends != 1 || result.Added != 1 || result.NewStories != 1 {
		t.Fatal("optional AI consumed acquisition deadline during detached settlement", result, sends, err)
	}
	events, err := db.UsageEvents(context.Background(), time.Time{}, domain.DefaultChannel().ID)
	if err != nil || len(events) != 1 || events[0].Stage != "story_matching" || events[0].Outcome != "canceled" {
		t.Fatal("canceled attempt was not metered", events, err)
	}
}

func TestStoryMatchingPreviouslyUnclassifiedUnchangedReportAttaches(t *testing.T) {
	db, _ := matchingDatabase(t)
	ctx := context.Background()
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Robotics delayed matching", Keywords: []string{"robotic"}, Enabled: true}, 0, matchingAt)
	if err != nil {
		t.Fatal(err)
	}
	source, connection := matchingSource(t, db, "", topic)
	first, second := matchingPair()
	w := &scriptedMatcher{answer: matchAnswer(1, 0, .95)}
	installMatcher(db, w, nil)
	if _, err = db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{second}, 0, matchingAt); err != nil {
		t.Fatal(err)
	}
	report, _ := domain.NormalizeArticle(second, matchingAt)
	detail, err := db.Report(ctx, report.ID)
	if err != nil || detail.StoryID != "" || len(detail.Versions) != 1 || w.calls != 0 {
		t.Fatal("unclassified report was not retained without a story", detail, w.calls, err)
	}
	importMatching(t, db, first)
	result, err := db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{second}, 0, matchingAt)
	detail, readErr := db.Report(ctx, report.ID)
	story, storyErr := db.Story(ctx, storyForArticle(first))
	if err != nil || readErr != nil || storyErr != nil || result.Unchanged != 1 || result.EvidenceOnly != 1 || w.calls != 1 || detail.StoryID != story.ID || len(story.Sources) != 2 || story.Version != 2 {
		t.Fatal("unchanged unclassified report bought a match without attaching", result, detail, story, w.calls, err, readErr, storyErr)
	}
	importMatchingAgain, err := db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{second}, 0, matchingAt)
	if err != nil || importMatchingAgain.EvidenceOnly != 0 || w.calls != 1 {
		t.Fatal("already attached report was reconsidered", importMatchingAgain, w.calls, err)
	}
}
