package editorial_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func matchingReceipt(t *testing.T, db *store.Store, article domain.Article) domain.StoryMatchDecision {
	t.Helper()
	report, err := domain.NormalizeArticle(article, matchingAt)
	if err != nil {
		t.Fatal(err)
	}
	decision, err := db.StoryMatchDecision(context.Background(), report.ID)
	if err != nil {
		t.Fatal(err)
	}
	return decision
}

func TestStoryMatchingOutputLimitUsesSingleFormatRetry(t *testing.T) {
	for _, recover := range []bool{false, true} {
		t.Run(fmt.Sprint(recover), func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			calls := 0
			client := &http.Client{Transport: matchingRoundTrip(func(*http.Request) (*http.Response, error) {
				calls++
				stop := "max_tokens"
				if recover && calls > 1 {
					stop = "end_turn"
				}
				// Even complete, valid JSON cannot authorize attachment after an output-limit stop.
				body, _ := json.Marshal(map[string]any{"stop_reason": stop, "content": []any{map[string]any{"type": "text", "text": string(matchAnswer(1, 0, .9))}}})
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(body)))}, nil
			})}
			writer, _, err := providers.NewRegistry().Build(providers.Config{TextProvider: "anthropic", TextModel: providers.DefaultAnthropicTextModel, SpeechProvider: "none", AnthropicKey: "fixture", AnthropicBaseURL: "http://127.0.0.1/fixture"}, client)
			if err != nil {
				t.Fatal(err)
			}
			w := &scriptedMatcher{choose: func(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
				request.Effort = "none"
				return writer.GenerateJSON(ctx, request)
			}}
			installMatcher(db, w, nil)
			importMatching(t, db, second)
			d := matchingReceipt(t, db, second)
			if d.Status != "deferred" || d.Failure != "output_limit" || d.MalformedAttempts != 1 || d.Confidence != nil || d.NewFacts != nil || d.StoryID != "" || calls != 1 {
				t.Fatal("output-limited JSON was parsed or lost its format retry", d, calls)
			}
			if _, err := db.Import(context.Background(), nil, d.RetryAt); err != nil {
				t.Fatal(err)
			}
			d = matchingReceipt(t, db, second)
			if recover {
				if d.Status != "matched" || d.Failure != "" || d.MalformedAttempts != 1 {
					t.Fatal("valid format retry did not recover", d)
				}
			} else if d.Status != "failed" || d.Failure != "output_limit" || d.MalformedAttempts != domain.StoryMatchFormatRetries+1 || d.Confidence != nil {
				t.Fatal("repeated output limit was not final", d)
			}
			if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Hour)); err != nil || calls != domain.StoryMatchFormatRetries+1 {
				t.Fatal("format retry was not bounded to one", d, calls, err)
			}
		})
	}
}

func TestStoryMatchingBurstClearsWithPreflightExhausted(t *testing.T) {
	const (
		// The application fetches at most twenty reports from each feed per refresh.
		burstSize = 20
		// Replay median latency models the ordinary thinking-off matcher response.
		medianLatency = 1500 * time.Millisecond
		// Replay p95 latency checks progress when each answer is slower than usual.
		p95Latency = 2300 * time.Millisecond
	)
	for _, latency := range []time.Duration{medianLatency, p95Latency} {
		t.Run(latency.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, _ := matchingDatabase(t)
				first, _ := matchingPair()
				importMatching(t, db, first)
				reports := make([]domain.Article, burstSize)
				for i := range reports {
					reports[i] = domain.Article{URL: fmt.Sprintf("https://burst.example/%d", i), Publisher: "Fixture", Title: fmt.Sprintf("Nighthawk Alpha%d Beta%d Gamma%d Delta%d", i, i, i, i), Excerpt: "Nighthawk robotics", PublishedAt: matchingAt}
				}
				w := &scriptedMatcher{choose: func(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
					raw, _ := json.Marshal(request.Input)
					var input struct {
						EarlierItems []json.RawMessage `json:"earlier_items"`
					}
					if err := json.Unmarshal(raw, &input); err != nil || len(input.EarlierItems) == 0 {
						t.Fatal("missing burst shortlist", err)
					}
					select {
					case <-time.After(latency):
						return matchAnswer(len(input.EarlierItems), -1, .05), nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}}
				installMatcher(db, w, nil)
				ctx := store.WithStoryMatchingBudget(context.Background())
				_, stop := store.StoryMatchingContext(ctx)
				time.Sleep(domain.StoryMatchPreflightBudget)
				stop()
				if _, err := db.Import(ctx, reports, matchingAt); err != nil || w.calls != 0 {
					t.Fatal("exhausted preflight dispatched a burst", err, w.calls)
				}
				perPass := min(int((domain.StoryMatchRetryBudget-domain.StoryMatchStartFloor)/latency)+1, domain.StoryMatchRetryAttemptLimit)
				passes := (len(reports) + perPass - 1) / perPass
				for cycle := range passes {
					at := matchingAt.Add(time.Duration(cycle+1) * domain.StoryMatchRetryBaseDelay)
					before := w.calls
					db.RetryStoryMatches(store.WithStoryMatchingBudget(context.Background()), at)
					if w.calls-before != min(perPass, len(reports)-before) {
						t.Fatal("oldest-due burst lost its expected progress", cycle, w.calls-before, perPass)
					}
				}
				for _, report := range reports {
					if d := matchingReceipt(t, db, report); d.Status != "none" || d.Attempts != 1 {
						t.Fatal("burst report starved or was repurchased", d)
					}
				}
				t.Logf("%d reports cleared in %d refreshes at %s per answer", len(reports), passes, latency)
			})
		})
	}
}
func TestStoryMatchingV2AttachmentAndShadow(t *testing.T) {
	for _, p := range []float64{.9, .6, .1} {
		t.Run(fmt.Sprint(p), func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			writer := &scriptedMatcher{answer: matchAnswer(1, 0, p)}
			installMatcher(db, writer, nil)
			result := importMatching(t, db, second)
			d := matchingReceipt(t, db, second)
			if d.Status != curation.MatchStatus(p, domain.StoryMatchAttachThreshold) || d.ProposedStoryID != storyForArticle(first) || d.AttachThreshold != domain.StoryMatchAttachThreshold || d.NewFacts == nil || !*d.NewFacts || len(d.Candidates) != 1 || d.Candidates[0].ReportID != domain.Hash(first.URL) || d.Candidates[0].Relation != domain.RelationSameEvent || *d.Candidates[0].PSameEvent != p || d.PromptVersion != "story-matching-v2" || d.Failure != "" {
				t.Fatal("incomplete v2 decision", d)
			}
			attached := p >= domain.StoryMatchAttachThreshold
			if (d.StoryID != "") != attached || (result.NewStories == 0) != attached || writer.calls != 1 {
				t.Fatal("wrong live attachment", d, result, writer.calls)
			}
			if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Hour)); err != nil || writer.calls != 1 {
				t.Fatal("answered row repurchased", err, writer.calls)
			}
		})
	}
}
func TestStoryMatchingMalformedGetsOneRetry(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	w := &scriptedMatcher{answer: json.RawMessage(`{}`)}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	if d := matchingReceipt(t, db, second); d.Status != "deferred" || d.Failure != "malformed" {
		t.Fatal(d)
	}
	for attempt := 1; attempt <= domain.StoryMatchFormatRetries+2; attempt++ {
		if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Duration(attempt)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	d := matchingReceipt(t, db, second)
	if w.calls != domain.StoryMatchFormatRetries+1 || d.Attempts != domain.StoryMatchFormatRetries+1 || d.Status != "failed" || d.Failure != "malformed" {
		t.Fatal("malformed retry was not bounded", d, w.calls)
	}
}

func TestStoryMatchingFormatRetryIsShared(t *testing.T) {
	for _, firstLimit := range []bool{false, true} {
		t.Run(fmt.Sprint(firstLimit), func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			failures := []error{providers.ErrMalformed, &providers.OutputLimitError{}}
			if firstLimit {
				failures[0], failures[1] = failures[1], failures[0]
			}
			w := &scriptedMatcher{err: failures[0]}
			installMatcher(db, w, nil)
			importMatching(t, db, second)
			d := matchingReceipt(t, db, second)
			if d.Status != "deferred" {
				t.Fatal("first format failure lost its retry", d)
			}
			w.err = failures[1]
			if _, err := db.Import(context.Background(), nil, d.RetryAt); err != nil {
				t.Fatal(err)
			}
			d = matchingReceipt(t, db, second)
			if d.Status != "failed" || d.MalformedAttempts != domain.StoryMatchFormatRetries+1 || w.calls != domain.StoryMatchFormatRetries+1 {
				t.Fatal("different format failures renewed the retry", d, w.calls)
			}
		})
	}
}

func TestStoryMatchingRefusalIsFinal(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	w := &scriptedMatcher{err: providers.ErrRefusal}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if d := matchingReceipt(t, db, second); d.Status != "failed" || d.Failure != "refusal" || w.calls != 1 {
		t.Fatal("permanent refusal lost its failure code or was retried", d, w.calls)
	}
}

func TestStoryMatchingMalformedRetrySurvivesOtherFailures(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	w := &scriptedMatcher{err: &providers.RequestError{Status: 503, Transient: true}}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	w.err, w.answer = nil, json.RawMessage(`{}`)
	if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if d := matchingReceipt(t, db, second); d.Status != "deferred" || d.Attempts != 2 || d.MalformedAttempts != 1 {
		t.Fatal("transient attempt used up the malformed retry", d)
	}
	w.err = &providers.PacingDeferred{Delay: domain.StoryMatchRetryBaseDelay}
	if _, err := db.Import(context.Background(), nil, matchingAt.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	w.err = nil
	for i := 3; i <= 4; i++ {
		if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	d := matchingReceipt(t, db, second)
	if d.Status != "failed" || d.Failure != "malformed" || d.Attempts != 3 || d.MalformedAttempts != domain.StoryMatchFormatRetries+1 || w.calls != 4 {
		t.Fatal("pacing renewed the one malformed retry", d, w.calls)
	}
}
func TestStoryMatchingSkippedReceiptRecovers(t *testing.T) {
	for _, mode := range []string{"missing", "preview", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			w := &scriptedMatcher{mode: "preview", answer: matchAnswer(1, 0, .9)}
			var writer providers.TextProvider = w
			if mode == "missing" {
				writer = nil
			}
			if mode == "canceled" {
				w.mode = "generated"
				report, _ := domain.NormalizeArticle(second, matchingAt)
				all, _ := db.Stories(context.Background())
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				matcher := editorial.NewStoryMatcher(db, func(context.Context) providers.TextProvider { return w }, nil)
				if matcher.Match(ctx, report, all, domain.DefaultChannel().ID, matchingAt) == nil {
					t.Fatal("canceled preclaim lost its receipt")
				}
				importMatching(t, db, second)
			} else {
				installMatcher(db, writer, nil)
				importMatching(t, db, second)
			}
			d := matchingReceipt(t, db, second)
			failure := "unavailable"
			if mode == "canceled" {
				failure = "pacing"
			}
			if d.Status != "deferred" || d.Failure != failure || d.Attempts != 0 || !d.FirstAttemptAt.IsZero() || !d.RetryAt.Equal(matchingAt.Add(domain.StoryMatchRetryBaseDelay)) || w.calls != 0 {
				t.Fatal("skip was not durable and free", d, w.calls)
			}
			w.mode = "generated"
			installMatcher(db, w, nil)
			if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			if d = matchingReceipt(t, db, second); d.Status != "matched" || d.Attempts != 1 || w.calls != 1 {
				t.Fatal("skipped report never recovered", d, w.calls)
			}
		})
	}
}
func TestStoryMatchingEditedEvidenceRetriesAtMostThreeChanges(t *testing.T) {
	for _, answered := range []bool{false, true} {
		t.Run(fmt.Sprint(answered), func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			w := &scriptedMatcher{err: &providers.RequestError{Status: 503, Transient: true}}
			if answered {
				w.err = nil
				w.answer = matchAnswer(1, -1, .05)
			}
			installMatcher(db, w, nil)
			importMatching(t, db, second)
			initial := matchingReceipt(t, db, second)
			for change := 1; change <= domain.StoryMatchEvidenceRefreshLimit+1; change++ {
				second.Excerpt = fmt.Sprintf("Nighthawk launches with a surgical simulation toolkit; revised wording %d", change)
				if _, err := db.Import(context.Background(), []domain.Article{second}, matchingAt.Add(time.Duration(change)*time.Hour)); err != nil {
					t.Fatal(err)
				}
				d := matchingReceipt(t, db, second)
				if answered {
					if w.calls != 1 || d.Status != "none" || d.EvidenceChanges != 0 {
						t.Fatal("answered none bought another decision", d, w.calls)
					}
				} else {
					if d.EvidenceChanges != min(change, domain.StoryMatchEvidenceRefreshLimit) || !d.FirstAttemptAt.Equal(initial.FirstAttemptAt) || d.Attempts != min(change+1, domain.StoryMatchEvidenceRefreshLimit+1) || w.calls != min(change+1, domain.StoryMatchEvidenceRefreshLimit+1) {
						t.Fatal("evidence retry lost bound or history", d, w.calls)
					}
					if change > domain.StoryMatchEvidenceRefreshLimit && d.Status != "retained" {
						t.Fatal("fourth change was not retained", d)
					}
				}
			}
		})
	}
}
func TestStoryMatchingEditedEvidenceUsesCurrentInput(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	w := &scriptedMatcher{err: &providers.RequestError{Status: 503, Transient: true}}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	second.Excerpt = "Nighthawk surgery simulator adds a newly measured safety outcome"
	w.err = nil
	w.choose = func(_ context.Context, r providers.JSONRequest) (json.RawMessage, error) {
		raw, _ := json.Marshal(r.Input)
		var input struct {
			NewItem struct {
				Excerpt string `json:"excerpt"`
			} `json:"new_item"`
		}
		if json.Unmarshal(raw, &input) != nil || input.NewItem.Excerpt != second.Excerpt {
			t.Fatal("old evidence sent to model", string(raw))
		}
		return matchAnswer(1, 0, .9), nil
	}
	if _, err := db.Import(context.Background(), []domain.Article{second}, matchingAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	d := matchingReceipt(t, db, second)
	if d.Status != "matched" || d.EvidenceChanges != 1 || d.Attempts != 2 || w.calls != 2 {
		t.Fatal("edited deferred report was never decided", d, w.calls)
	}
}
func TestStoryMatchingEditedEvidenceWithNoCandidatesEndsDeferredReceipt(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	second.URL = "https://news.example/report"
	importMatching(t, db, first)
	w := &scriptedMatcher{err: &providers.RequestError{Status: 503, Transient: true}}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	initial := matchingReceipt(t, db, second)
	if initial.Status != "deferred" || initial.Failure != "transient" || w.calls != 1 {
		t.Fatal("fixture did not defer a transient matching failure", initial, w.calls)
	}

	second.Title, second.Excerpt = "Coral reef conservation workshop opens", "Marine biologists share coastal restoration lessons"
	report, err := domain.NormalizeArticle(second, matchingAt)
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := db.Story(context.Background(), storyForArticle(first))
	if err != nil || len(curation.MatchCandidates(report, []domain.Story{candidate})) != 0 {
		t.Fatal("edited evidence still has a candidate", candidate, err)
	}
	if _, err = db.Import(context.Background(), []domain.Article{second}, matchingAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	d := matchingReceipt(t, db, second)
	if d.Status != "none" || d.Failure != "no_candidates" || d.Reason == "" || !d.RetryAt.IsZero() || len(d.CandidateIDs) != 0 || len(d.Candidates) != 0 {
		t.Fatal("no-candidate receipt did not become terminal within one pass", d)
	}
	if w.calls != 1 || d.Attempts != initial.Attempts || !d.FirstAttemptAt.Equal(initial.FirstAttemptAt) || d.EvidenceChanges != 1 || d.EvidenceKey != curation.MatchEvidenceKey(report) {
		t.Fatal("no-candidate result bought another attempt or lost evidence history", d, w.calls)
	}
	if _, err = db.Import(context.Background(), nil, matchingAt.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if saved := matchingReceipt(t, db, second); domain.JSONHash(saved) != domain.JSONHash(d) || w.calls != 1 {
		t.Fatal("terminal no-candidate receipt was retried", saved, w.calls)
	}
}

func TestStoryMatchingGateSkipsWithoutUsageOrAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, _ := matchingDatabase(t)
		first, second := matchingPair()
		importMatching(t, db, first)
		gate := matchingPolicy(t, db)
		sends := 0
		writer := meteredMatchingProvider(t, db, gate, matchAnswer(1, 0, .9), func(_ *http.Request) { sends++; time.Sleep(domain.StoryMatchStartFloor + time.Nanosecond) })
		settings, _ := db.PricingSettings(context.Background())
		info := writer.Info()
		settings.Rates = []usage.Rate{{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "1", Source: "fixture"}}
		if _, err := db.SavePricing(context.Background(), settings, settings.Version); err != nil {
			t.Fatal(err)
		}
		installMatcher(db, writer, gate)
		ctx := store.WithStoryMatchingBudget(context.Background())
		_, stop := store.StoryMatchingContext(ctx)
		time.Sleep(domain.StoryMatchPreflightBudget - domain.StoryMatchStartFloor)
		stop()
		if _, err := db.Import(ctx, []domain.Article{second}, matchingAt); err != nil {
			t.Fatal(err)
		}
		d := matchingReceipt(t, db, second)
		if d.Status != "matched" || sends != 1 {
			t.Fatal("started call canceled", d, sends)
		}
		third := second
		third.URL = "https://new.example/third"
		third.Title = "Atlas Nighthawk safety simulator report"
		if _, err := db.Import(ctx, []domain.Article{third}, matchingAt); err != nil {
			t.Fatal(err)
		}
		d = matchingReceipt(t, db, third)
		events, err := db.UsageEvents(context.Background(), time.Time{}, "")
		if err != nil || d.Status != "deferred" || d.Failure != "pacing" || d.Attempts != 0 || !d.FirstAttemptAt.IsZero() || sends != 1 || len(events) != 1 {
			t.Fatal("gate rejection consumed a call", d, sends, events, err)
		}
	})
}
func TestStoryMatchingQueriesReviewAndHealth(t *testing.T) {
	db, path := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	installMatcher(db, &scriptedMatcher{answer: matchAnswer(1, 0, .6)}, nil)
	if _, err := db.Import(context.Background(), []domain.Article{second}, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	ledger, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	for _, name := range []string{"story-match-review.sql", "story-match-health.sql"} {
		query, err := os.ReadFile("../../scripts/queries/" + name)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := ledger.Query(string(query))
		if err != nil {
			t.Fatal(err)
		}
		columns, _ := rows.Columns()
		if !rows.Next() {
			t.Fatal("query omitted v2 shadow decision", name, rows.Err())
		}
		cells := make([]any, len(columns))
		refs := make([]any, len(columns))
		for i := range cells {
			refs[i] = &cells[i]
		}
		if err := rows.Scan(refs...); err != nil {
			t.Fatal(err)
		}
		values := map[string]any{}
		for i, key := range columns {
			values[key] = cells[i]
		}
		if name == "story-match-review.sql" {
			if values["status"] != "low_confidence" || values["p_best"] != .6 || values["threshold"] != domain.StoryMatchAttachThreshold || values["relation"] != "same_event" || values["new_facts"] != int64(1) || values["new_report"] != second.Publisher+": "+second.Title || values["candidate_report"] != first.Publisher+": "+first.Title {
				t.Fatal("review query lost evidence", values)
			}
		} else if values["decisions"] != int64(1) || values["p_ge_05"] != int64(1) || values["p_ge_07"] != int64(0) || values["new_facts_true"] != int64(1) {
			t.Fatal("health counts wrong", values)
		}
		if rows.Next() {
			t.Fatal("unexpected extra review row", name)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
}
