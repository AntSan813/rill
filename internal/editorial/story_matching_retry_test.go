package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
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

func TestStoryMatchingTransientDeferredThenReattachesUsingDevelopment(t *testing.T) {
	for _, failure := range []struct {
		name string
		err  error
	}{
		{"rate limit", &providers.RequestError{Status: 429, Transient: true}},
		{"unavailable", &providers.RequestError{Status: 503, Transient: true}},
		{"network", &providers.RequestError{Transient: true}},
		{"network wrapper", &net.DNSError{Err: "fictional network failure", IsTemporary: true}},
		{"budget canceled", context.DeadlineExceeded},
		{"canceled", context.Canceled},
	} {
		t.Run(failure.name, func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			before, _ := db.Story(context.Background(), storyForArticle(first))
			w := &scriptedMatcher{err: failure.err}
			installMatcher(db, w, nil)
			importMatching(t, db, second)
			incoming, _ := domain.NormalizeArticle(second, matchingAt)
			detail, _ := db.Report(context.Background(), incoming.ID)
			if detail.Matching == nil || detail.Matching.Status != "deferred" || detail.Matching.Attempts != 1 || detail.StoryID == before.ID {
				t.Fatal("transient failure was final or lost fallback", detail)
			}
			w.err, w.answer = nil, matchAnswer(1, 0, .96)
			// An early refresh cannot repurchase the transient attempt.
			importMatching(t, db, first)
			if w.calls != 1 {
				t.Fatal("deferred match retried before due")
			}
			// The retry works even when the deferred article fell out of the feed.
			result, err := db.Import(context.Background(), []domain.Article{first}, matchingAt.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			all, _ := db.Stories(context.Background())
			after, _ := db.Story(context.Background(), before.ID)
			detail, _ = db.Report(context.Background(), incoming.ID)
			old, _ := db.Story(context.Background(), storyForArticle(second))
			versions, _ := db.Versions(context.Background(), old.ID)
			if w.calls != 2 || len(all) != 1 || len(after.Sources) != 2 || detail.StoryID != before.ID || detail.Matching.Status != "matched" || detail.Matching.Attempts != 2 || old.MergedIntoStoryID != before.ID || len(versions) != 2 || len(detail.Versions) != 1 {
				t.Fatal("late same-story answer did not reattach atomically", result, all, detail, old, w.calls)
			}
			if after.Development() != before.Development() || !after.LatestPublishedAt.Equal(before.LatestPublishedAt) {
				t.Fatal("late corroboration manufactured development/freshness", after)
			}
			if _, err = db.Import(context.Background(), []domain.Article{second}, matchingAt.Add(2*time.Minute)); err != nil || w.calls != 2 {
				t.Fatal("accepted retry was repurchased", err, w.calls)
			}
		})
	}
}

func TestStoryMatchingHealthyFiveSecondResponseUsesActiveBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, _ := matchingDatabase(t)
		first, second := matchingPair()
		importMatching(t, db, first)
		w := &scriptedMatcher{choose: func(ctx context.Context, _ providers.JSONRequest) (json.RawMessage, error) {
			select {
			case <-time.After(5 * time.Second):
				return matchAnswer(1, 0, .96), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}}
		installMatcher(db, w, nil)
		ctx, cancel := context.WithTimeout(store.WithStoryMatchingBudget(context.Background()), 30*time.Second)
		defer cancel()
		started := time.Now()
		if _, err := db.Import(ctx, []domain.Article{second}, matchingAt); err != nil {
			t.Fatal(err)
		}
		report, _ := domain.NormalizeArticle(second, matchingAt)
		receipt, _ := db.StoryMatchDecision(ctx, report.ID)
		if receipt.Status != "matched" || receipt.Attempts != 1 || w.calls != 1 || time.Since(started) != 5*time.Second {
			t.Fatal("healthy slow provider was canceled or repurchased", receipt, w.calls, time.Since(started))
		}
	})
}

func TestStoryMatchingLateFairTurnPreservesActiveResponseBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, _ := matchingDatabase(t)
		first, second := matchingPair()
		importMatching(t, db, first)
		installMatcher(db, &scriptedMatcher{err: &providers.RequestError{Status: 503, Transient: true}}, nil)
		importMatching(t, db, second)
		matchingCalls := 0
		client := &http.Client{Transport: matchingRoundTrip(func(request *http.Request) (*http.Response, error) {
			answer := json.RawMessage(`{}`)
			if usage.Scope(request.Context()).Stage == "story_matching" {
				matchingCalls++
				select {
				case <-time.After(5 * time.Second):
					answer = matchAnswer(1, 0, .96)
				case <-request.Context().Done():
					return nil, request.Context().Err()
				}
			}
			body, _ := json.Marshal(map[string]any{"output": []any{map[string]any{"content": []any{map[string]any{"type": "output_text", "text": string(answer)}}}}})
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})}
		writer, _, err := providers.NewRegistry().Build(providers.Config{TextProvider: "openai", SpeechProvider: "none", OpenAIKey: "fixture", OpenAIBaseURL: "https://fixture.invalid", ProviderDefinitions: map[string]providers.ProviderDefinition{"openai": {ID: "openai", Name: "OpenAI", APIType: "openai", BaseURL: "https://fixture.invalid", Limits: providers.ProviderLimits{RequestsPerMinute: func() *float64 { v := 12.0; return &v }(), MaxAttempts: 3, MaxRetryWaitSeconds: 60}}}}, client)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 4; i++ {
			if _, err := writer.GenerateJSON(usage.WithScope(context.Background(), domain.DefaultChannel().ID, "foreground", "dialogue"), providers.JSONRequest{Task: "dialogue"}); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(2 * time.Minute)
		if _, err := writer.GenerateJSON(usage.WithScope(context.Background(), domain.DefaultChannel().ID, "foreground", "dialogue"), providers.JSONRequest{Task: "dialogue"}); err != nil {
			t.Fatal(err)
		}
		installMatcher(db, writer, nil)
		started := time.Now()
		if _, err := db.Import(context.Background(), nil, matchingAt.Add(2*time.Minute)); err != nil {
			t.Fatal(err)
		}
		report, _ := domain.NormalizeArticle(second, matchingAt)
		receipt, _ := db.StoryMatchDecision(context.Background(), report.ID)
		if receipt.Status != "matched" || matchingCalls != 1 || time.Since(started) != 10*time.Second {
			t.Fatal("late matching starved or quota waiting shortened its response budget", receipt, matchingCalls, time.Since(started))
		}
	})
}

func TestStoryMatchingRetryPreservesConcurrentNewEvidence(t *testing.T) {
	for _, mode := range []string{"excerpt", "capture"} {
		t.Run(mode, func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			w := &scriptedMatcher{err: &providers.RequestError{Status: 503, Transient: true}}
			installMatcher(db, w, nil)
			importMatching(t, db, second)
			newer := second
			if mode == "excerpt" {
				newer.Excerpt = "A new independently reported safety result changes this evidence."
			} else {
				text := "Fictional permitted evidence arrived while the match was running."
				newer.FullerEvidence = &domain.FullerEvidence{Status: "acquired", SourceID: "fictional-source", SourceVersion: 1, PolicySHA256: domain.SHA256Bytes([]byte("fixture-policy")), URL: second.URL, CheckedAt: matchingAt, AcquiredAt: matchingAt, Extractor: "html-main-v1", Text: text, ContentSHA256: domain.SHA256Bytes([]byte("fixture-html")), TextSHA256: domain.SHA256Bytes([]byte(text))}
			}
			w.err = nil
			w.choose = func(context.Context, providers.JSONRequest) (json.RawMessage, error) {
				if _, err := db.Import(context.Background(), []domain.Article{newer}, matchingAt.Add(time.Minute)); err != nil {
					t.Fatal(err)
				}
				return matchAnswer(1, 0, .96), nil
			}
			if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			report, _ := domain.NormalizeArticle(second, matchingAt)
			detail, err := db.Report(context.Background(), report.ID)
			if err != nil || detail.Report.Excerpt != newer.Excerpt || domain.JSONHash(detail.Report.FullerEvidence) != domain.JSONHash(newer.FullerEvidence) {
				t.Fatal("retry settlement overwrote newer report evidence", detail, err)
			}
			if mode == "excerpt" {
				old, _ := db.Story(context.Background(), storyForArticle(second))
				if detail.StoryID != storyForArticle(second) || detail.Matching.Status != "matched" || detail.Matching.RetryAt.IsZero() || old.MergedIntoStoryID != "" || len(old.Sources) != 1 || old.Sources[0].Excerpt != newer.Excerpt {
					t.Fatal("retry applied an obsolete answer to changed evidence", detail, old)
				}
			} else {
				target, _ := db.Story(context.Background(), storyForArticle(first))
				if detail.StoryID != target.ID || detail.Matching.Status != "matched" {
					t.Fatal("capture-only change invalidated unchanged matching evidence", detail)
				}
				found := false
				for _, source := range target.Sources {
					if source.ID == report.ID {
						found = domain.JSONHash(source.FullerEvidence) == domain.JSONHash(newer.FullerEvidence)
					}
				}
				if !found {
					t.Fatal("late attachment lost the concurrent capture", target)
				}
			}
		})
	}
}

func TestStoryMatchingRepeatedTimeoutsBackOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, _ := matchingDatabase(t)
		first, second := matchingPair()
		importMatching(t, db, first)
		w := &scriptedMatcher{choose: func(ctx context.Context, _ providers.JSONRequest) (json.RawMessage, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		installMatcher(db, w, nil)
		for attempt := 1; attempt <= 3; attempt++ {
			at := matchingAt.Add(time.Duration(attempt-1) * time.Minute)
			started := time.Now()
			if _, err := db.Import(context.Background(), []domain.Article{second}, at); err != nil {
				t.Fatal(err)
			}
			report, _ := domain.NormalizeArticle(second, at)
			receipt, _ := db.StoryMatchDecision(context.Background(), report.ID)
			wantDelay := domain.StoryMatchRetryBaseDelay * time.Duration(1<<(attempt-1))
			if w.calls != attempt || receipt.Status != "deferred" || receipt.Attempts != attempt || receipt.RetryAt.Sub(at) != wantDelay || time.Since(started) != domain.StoryMatchCallTimeout {
				t.Fatal("timeouts did not retain their full budget and increasing cooldown", w.calls, receipt, time.Since(started))
			}
			if _, err := db.Import(context.Background(), nil, at.Add(wantDelay-time.Second)); err != nil || w.calls != attempt {
				t.Fatal("timeout retry bought another premature attempt", err, w.calls)
			}
		}
	})
}

type rollbackMatchingStore struct {
	*store.Store
	retired domain.Story
}

func (db rollbackMatchingStore) Stories(ctx context.Context) ([]domain.Story, error) {
	all, err := db.Store.Stories(ctx)
	// 1619e23 decodes neither the retirement marker nor its list filter.
	old := db.retired
	old.MergedIntoStoryID = ""
	return append(all, old), err
}

func TestStoryMatchingRetirementIsSafeFor1619e23SelectionAndReimport(t *testing.T) {
	db, _ := matchingDatabase(t)
	ctx := context.Background()
	first, second := matchingPair()
	importMatching(t, db, first)
	w := &scriptedMatcher{err: &providers.RequestError{Status: 503, Transient: true}}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	before, _ := db.Story(ctx, storyForArticle(second))
	channel, _ := db.Channel(ctx, domain.DefaultChannel().ID)
	p := &editorial.Producer{Store: db, Channel: channel, Text: &providers.Preview{}, Now: func() time.Time { return matchingAt }}
	pool, err := p.ListeningPool(ctx, "listener", false, matchingAt)
	if err != nil || len(pool) != 2 {
		t.Fatal("missing rollback fixture candidates", pool, err)
	}
	captured := ""
	for _, candidate := range pool {
		if candidate.StoryID == before.ID {
			captured = candidate.CoverageID
		}
	}
	w.err, w.answer = nil, matchAnswer(1, 0, .96)
	if _, err := db.Import(ctx, nil, matchingAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	retired, _ := db.Story(ctx, before.ID)
	versions, _ := db.Versions(ctx, before.ID)
	if len(versions) != 2 || domain.JSONHash(versions[1]) != domain.JSONHash(before) {
		t.Fatal("rollback-safe retirement lost inspectable history", versions)
	}
	oldDB := rollbackMatchingStore{db, retired}
	p.Store = oldDB
	all, _ := oldDB.Stories(ctx)
	// These scoping and preparation paths are unchanged from 1619e23.
	scoped, err := oldDB.ScopeStories(ctx, channel, all)
	if err != nil || len(scoped) != 1 || scoped[0].ID == retired.ID {
		t.Fatal("1619e23 could select the retired fallback's moved evidence", scoped, err)
	}
	eligible, err := p.EligibleStories(ctx)
	if err != nil || len(eligible) != 1 || eligible[0].ID == retired.ID {
		t.Fatal("1619e23 library made the duplicate playable", eligible, err)
	}
	pool, err = p.ListeningPool(ctx, "listener", false, matchingAt)
	if err != nil || len(pool) != 1 || pool[0].StoryID == retired.ID {
		t.Fatal("1619e23 selected duplicate listening coverage", pool, err)
	}
	forbidden := &scriptedMatcher{choose: func(context.Context, providers.JSONRequest) (json.RawMessage, error) {
		t.Fatal("1619e23 attempted to write retired coverage")
		return nil, nil
	}}
	p.Text = forbidden
	if _, err := p.PrepareListening(ctx, captured, "listener", false); !errors.Is(err, editorial.ErrListeningSelectionChanged) || forbidden.calls != 0 {
		t.Fatal("1619e23 accepted captured retired selection", err, forbidden.calls)
	}
	oldAlias := all[len(all)-1]
	newReport, _ := domain.NormalizeArticle(domain.Article{URL: "https://fresh.example/same-headline", Publisher: "New outlet", Title: before.Title, Excerpt: before.Summary, PublishedAt: matchingAt}, matchingAt)
	if curation.Match(newReport, []domain.Story{oldAlias}) >= 0 || len(curation.MatchCandidates(newReport, []domain.Story{oldAlias})) != 0 {
		t.Fatal("1619e23 could revive the source-less fallback during a later import", oldAlias)
	}
}

func TestStoryMatchingTransientRetriesStayDeferredWithCooldown(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	w := &scriptedMatcher{err: &providers.RequestError{Status: 429, Transient: true, RetryAfter: 2 * time.Minute}}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	for _, minute := range []int{1, 2, 3, 4, 5, 6, 7, 10, 18, 34, 64, 90} {
		if _, err := db.Import(context.Background(), []domain.Article{first}, matchingAt.Add(time.Duration(minute)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	report, _ := domain.NormalizeArticle(second, matchingAt)
	receipt, _ := db.StoryMatchDecision(context.Background(), report.ID)
	if w.calls != 8 || receipt.Attempts != 8 || receipt.Status != "deferred" || !receipt.RetryAt.Equal(matchingAt.Add(94*time.Minute)) {
		t.Fatal("transient retries became final or ignored cooldown/advice", w.calls, receipt)
	}
	w.err, w.answer = nil, matchAnswer(1, 0, .96)
	if _, err := db.Import(context.Background(), nil, matchingAt.Add(94*time.Minute)); err != nil {
		t.Fatal(err)
	}
	detail, _ := db.Report(context.Background(), report.ID)
	if w.calls != 9 || detail.StoryID != storyForArticle(first) || detail.Matching.Status != "matched" {
		t.Fatal("long transient outage permanently abandoned the report", w.calls, detail)
	}
}

func TestStoryMatchingPermanentResponseIsNotRetried(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 422} {
		t.Run(netStatus(status), func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			w := &scriptedMatcher{err: &providers.RequestError{Status: status}}
			installMatcher(db, w, nil)
			importMatching(t, db, second)
			if _, err := db.Import(context.Background(), []domain.Article{first}, matchingAt.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			report, _ := domain.NormalizeArticle(second, matchingAt)
			receipt, _ := db.StoryMatchDecision(context.Background(), report.ID)
			if w.calls != 1 || receipt.Status != "failed" || receipt.Failure != "rejected" {
				t.Fatal("permanent failure purchased again", w.calls, receipt)
			}
		})
	}
}

func netStatus(status int) string { return (&providers.RequestError{Status: status}).Error() }

func TestStoryMatchingDeferredPreservesWrittenStoryAndHistory(t *testing.T) {
	for _, mode := range []string{"published", "reviewed", "writing", "editorial override"} {
		t.Run(mode, func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first)
			w := &scriptedMatcher{err: &providers.RequestError{Status: 503, Transient: true}}
			installMatcher(db, w, nil)
			importMatching(t, db, second)
			ctx := context.Background()
			own, _ := db.Story(ctx, storyForArticle(second))
			segment := domain.Segment{ID: "saved-match-story", StoryID: own.ID, StoryVersion: own.Version, DevelopmentVersion: own.Development(), Sources: own.Sources, CacheKey: "saved-match-story", CreatedAt: matchingAt}
			switch mode {
			case "published":
				show := domain.Show{ID: "saved-match-show", ChannelID: domain.DefaultChannel().ID, CreatedAt: matchingAt, Items: []domain.ShowItem{{StoryID: own.ID, SegmentID: segment.ID}}}
				if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
					t.Fatal(err)
				}
			case "reviewed":
				if err := db.CacheReviewedSegment(ctx, segment); err != nil {
					t.Fatal(err)
				}
			case "writing":
				if err := db.RecordPipelineEvent(ctx, domain.PipelineEvent{At: matchingAt, Kind: "segment_writing", StoryID: own.ID}); err != nil {
					t.Fatal(err)
				}
			case "editorial override":
				var err error
				own, err = db.SetEditorial(ctx, own.ID, .9, true)
				if err != nil {
					t.Fatal(err)
				}
			}
			w.err, w.answer = nil, matchAnswer(1, 0, .99)
			if _, err := db.Import(ctx, []domain.Article{first}, matchingAt.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			report, _ := domain.NormalizeArticle(second, matchingAt)
			detail, _ := db.Report(ctx, report.ID)
			after, _ := db.Story(ctx, own.ID)
			all, _ := db.Stories(ctx)
			if w.calls != 1 || len(all) != 2 || detail.StoryID != own.ID || detail.Matching.Status != "retained" || domain.JSONHash(after) != domain.JSONHash(own) {
				t.Fatal("late matching changed a saved story identity/history", mode, w.calls, detail, after)
			}
			if mode == "published" {
				saved, err := db.Segment(ctx, segment.ID)
				if err != nil || domain.JSONHash(saved) != domain.JSONHash(segment) {
					t.Fatal("publication was rewritten", saved, err)
				}
			}
		})
	}
}

func TestStoryMatchingRetiredFallbackRejectsLateScripts(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	w := &scriptedMatcher{err: &providers.RequestError{Status: 429, Transient: true}}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	own, _ := db.Story(context.Background(), storyForArticle(second))
	w.err, w.answer = nil, matchAnswer(1, 0, .96)
	if _, err := db.Import(context.Background(), []domain.Article{first}, matchingAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	segment := domain.Segment{ID: "late-match-script", CacheKey: "late-match-script", StoryID: own.ID, StoryVersion: own.Version, Sources: own.Sources}
	if err := db.CacheReviewedSegment(context.Background(), segment); !errors.Is(err, store.ErrConflict) {
		t.Fatal("late reviewed script revived merged story", err)
	}
	if _, err := db.CachedSegment(context.Background(), segment.CacheKey); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("refused late script was still cached", err)
	}
	show := domain.Show{ID: "late-match-show", ChannelID: domain.DefaultChannel().ID, CreatedAt: matchingAt, Items: []domain.ShowItem{{StoryID: own.ID, SegmentID: segment.ID}}}
	if err := db.Publish(context.Background(), show, []domain.Segment{segment}); !errors.Is(err, store.ErrConflict) {
		t.Fatal("late publication revived merged story", err)
	}
	if _, err := db.Segment(context.Background(), segment.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("late publication partly committed", err)
	}
}

func TestStoryMatchingDeferredOldestFirst(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	third := second
	third.URL, third.Title, third.Excerpt = "https://third.example/trial", "Atlas hospitals test robotic simulator", "Robotic surgery hospitals begin evaluating Nighthawk"
	importMatching(t, db, first)
	w := &scriptedMatcher{err: &providers.RequestError{Status: 429, Transient: true}}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	if _, err := db.Import(context.Background(), []domain.Article{third}, matchingAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	w.err = nil
	var order []string
	w.choose = func(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
		raw, _ := json.Marshal(request.Input)
		var input struct {
			Article struct {
				Title string `json:"title"`
			} `json:"new_item"`
			Candidates []any `json:"earlier_items"`
		}
		if err := json.Unmarshal(raw, &input); err != nil {
			t.Fatal(err)
		}
		order = append(order, input.Article.Title)
		return matchAnswer(len(input.Candidates), 0, .96), nil
	}
	if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(order) != 2 || order[0] != second.Title || order[1] != third.Title {
		t.Fatal("retry order was not oldest-first", order)
	}
}

func TestStoryMatchingPacedDeferralDoesNotReserveOrConsumeAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, _ := matchingDatabase(t)
		first, second := matchingPair()
		third := second
		third.URL, third.Title, third.Excerpt = "https://queued.example/robotics", "Atlas hospital simulation training trial", "Nighthawk robotic surgery simulator training"
		importMatching(t, db, first)
		sends, shortlistSize := 0, 1
		client := &http.Client{Transport: matchingRoundTrip(func(*http.Request) (*http.Response, error) {
			sends++
			status, raw := 429, `{}`
			headers := make(http.Header)
			headers.Set("Retry-After", "60")
			if sends > 1 {
				status = 200
				data, _ := json.Marshal(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]string{"text": string(matchAnswer(shortlistSize, 0, .96))}}}}}})
				raw = string(data)
			}
			return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(raw))}, nil
		})}
		writer, _, err := providers.NewRegistry().Build(providers.Config{TextProvider: "gemini", SpeechProvider: "none", GeminiKey: "fixture", GeminiBaseURL: "https://fixture.invalid"}, client)
		if err != nil {
			t.Fatal(err)
		}
		providers.RecordUsage(writer, db)
		installMatcher(db, writer, nil)
		ctx := store.WithStoryMatchingBudget(context.Background())
		if _, err = db.Import(ctx, []domain.Article{second, third}, matchingAt); err != nil {
			t.Fatal(err)
		}
		queued, _ := domain.NormalizeArticle(third, matchingAt)
		receipt, _ := db.StoryMatchDecision(ctx, queued.ID)
		events, _ := db.UsageEvents(ctx, time.Time{}, "")
		if sends != 1 || len(events) != 1 || events[0].HTTPStatus != 429 || receipt.Status != "deferred" || receipt.Attempts != 0 {
			t.Fatal("queued work spent an attempt or lost waiting receipt", sends, events, receipt)
		}
		// A refresh doing other work for a minute still has its active budget.
		time.Sleep(time.Minute)
		fourth := third
		fourth.URL, fourth.Title = "https://new.example/training", "Nighthawk software provides Atlas medical training"
		all, _ := db.Stories(ctx)
		normalized, _ := domain.NormalizeArticle(fourth, matchingAt)
		shortlistSize = len(curation.MatchCandidates(normalized, all))
		if _, err = db.Import(ctx, []domain.Article{fourth}, matchingAt.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		article, _ := domain.NormalizeArticle(fourth, matchingAt)
		detail, _ := db.Report(ctx, article.ID)
		events, _ = db.UsageEvents(ctx, time.Time{}, "")
		if sends != 2 || len(events) != 2 || detail.Matching == nil || detail.Matching.Status != "matched" {
			t.Fatal("idle pacer time exhausted refresh budget", sends, events, detail)
		}
	})
}

func TestStoryMatchingLegacyTransientReceiptRecoversAtRefresh(t *testing.T) {
	for _, status := range []string{"failed", "deferred"} {
		t.Run(status, func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first, second)
			article, _ := domain.NormalizeArticle(second, matchingAt)
			decision := domain.StoryMatchDecision{ArticleID: article.ID, EvidenceKey: curation.MatchEvidenceKey(article), StationID: domain.DefaultChannel().ID, CandidateIDs: []string{storyForArticle(first)}, Status: "pending", At: matchingAt, PromptVersion: "story-matching-v1"}
			if claimed, err := db.ClaimStoryMatch(context.Background(), decision); err != nil || !claimed {
				t.Fatal("legacy receipt claim failed", err)
			}
			decision.Status = status
			if status == "deferred" {
				decision.Attempts, decision.FirstAttemptAt = 1, matchingAt
			}
			if err := db.FinishStoryMatch(context.Background(), decision); err != nil {
				t.Fatal(err)
			}
			if err := db.RecordUsage(context.Background(), usage.Event{Operation: usage.Operation{Provider: "gemini", Model: "fixture", StationID: decision.StationID, ResourceID: article.ID, Stage: "story_matching"}, At: matchingAt, Attempt: 1, HTTPStatus: 429, Outcome: "http_error"}); err != nil {
				t.Fatal(err)
			}
			w := &scriptedMatcher{answer: matchAnswer(1, 0, .96)}
			installMatcher(db, w, nil)
			if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			detail, _ := db.Report(context.Background(), article.ID)
			if w.calls != 1 || detail.StoryID != storyForArticle(first) || detail.Matching.Attempts != 2 || detail.Matching.PromptVersion != editorial.StoryMatchingPromptVersion || detail.Matching.AttachThreshold != domain.StoryMatchAttachThreshold || detail.Matching.NewFacts == nil {
				t.Fatal("legacy transient failure remained permanent", w.calls, detail)
			}
		})
	}
}

func TestStoryMatchingInterruptedClaimPreservesAttempts(t *testing.T) {
	for _, attempts := range []int{2, 3, 7} {
		t.Run(netStatus(attempts), func(t *testing.T) {
			db, _ := matchingDatabase(t)
			first, second := matchingPair()
			importMatching(t, db, first, second)
			article, _ := domain.NormalizeArticle(second, matchingAt)
			began := matchingAt.Add(-time.Hour)
			receipt := domain.StoryMatchDecision{ArticleID: article.ID, EvidenceKey: curation.MatchEvidenceKey(article), StationID: domain.DefaultChannel().ID, CandidateIDs: []string{storyForArticle(first)}, Status: "pending", At: matchingAt, FirstAttemptAt: began, Attempts: attempts}
			if claimed, err := db.ClaimStoryMatch(context.Background(), receipt); err != nil || !claimed {
				t.Fatal(err)
			}
			w := &scriptedMatcher{answer: matchAnswer(1, 0, .96)}
			installMatcher(db, w, nil)
			if _, err := db.Import(context.Background(), nil, matchingAt.Add(domain.StoryMatchPendingTimeout-time.Minute)); err != nil {
				t.Fatal(err)
			}
			if w.calls != 0 {
				t.Fatal("live claim was reclaimed")
			}
			if _, err := db.Import(context.Background(), nil, matchingAt.Add(domain.StoryMatchPendingTimeout+time.Minute)); err != nil {
				t.Fatal(err)
			}
			saved, _ := db.StoryMatchDecision(context.Background(), article.ID)
			if !saved.FirstAttemptAt.Equal(began) || saved.Attempts != attempts+1 {
				t.Fatal("interruption reset attempt history", saved)
			}
			if w.calls != 1 || saved.Status != "matched" {
				t.Fatal("interrupted claim did not remain retryable", w.calls, saved)
			}
		})
	}
}

func TestStoryMatchingStaleBacklogCannotStarveNewerRetry(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first)
	for i := 0; i < domain.StoryMatchRetryAttemptLimit; i++ {
		article := domain.Article{URL: fmt.Sprintf("https://stale.example/%d", i), Publisher: "Stale", Title: fmt.Sprintf("Old unrelated museum archive record %d", i), PublishedAt: matchingAt.Add(-time.Hour)}
		importMatching(t, db, article)
		article, _ = domain.NormalizeArticle(article, matchingAt)
		receipt := domain.StoryMatchDecision{ArticleID: article.ID, EvidenceKey: "obsolete-body", StationID: domain.DefaultChannel().ID, CandidateIDs: []string{storyForArticle(first)}, Status: "pending", At: matchingAt.Add(-time.Minute), Attempts: 1}
		if claimed, err := db.ClaimStoryMatch(context.Background(), receipt); err != nil || !claimed {
			t.Fatal(err)
		}
		receipt.Status = "deferred"
		if err := db.FinishStoryMatch(context.Background(), receipt); err != nil {
			t.Fatal(err)
		}
	}
	w := &scriptedMatcher{err: &providers.RequestError{Status: 503, Transient: true}}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	w.err, w.answer = nil, matchAnswer(1, 0, .96)
	if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	article, _ := domain.NormalizeArticle(second, matchingAt)
	detail, _ := db.Report(context.Background(), article.ID)
	if w.calls != 2 || detail.StoryID != storyForArticle(first) || detail.Matching.Status != "matched" {
		t.Fatal("stale receipts hid a newer eligible retry", w.calls, detail)
	}
}

func TestStoryMatchingHeadlineThresholdStillFree(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	first.Title, second.Title = "Atlas Nighthawk surgery simulator", "Atlas Nighthawk surgery simulator launch"
	if similarity := curation.Similarity(first.Title, second.Title); similarity != .8 {
		t.Fatal("fixture lost the above-threshold nonexact headline", similarity)
	}
	w := &scriptedMatcher{err: errors.New("headline rule must not buy matching")}
	installMatcher(db, w, nil)
	result := importMatching(t, db, first, second)
	if w.calls != 0 || result.NewStories != 1 || result.EvidenceOnly != 1 {
		t.Fatal("headline >=0.78 bypass was changed", w.calls, result)
	}
}

func TestStoryMatchingDeferredCanUseNewHeadlineFastPath(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	first.Title, second.Title = "Atlas Nighthawk robotic simulator", "Atlas Nighthawk robotic surgery"
	importMatching(t, db, first)
	w := &scriptedMatcher{err: &providers.RequestError{Status: 503, Transient: true}}
	installMatcher(db, w, nil)
	importMatching(t, db, second)
	first.Title = "Atlas Nighthawk robotic simulator surgery"
	if _, err := db.Import(context.Background(), []domain.Article{first}, matchingAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	article, _ := domain.NormalizeArticle(second, matchingAt)
	detail, _ := db.Report(context.Background(), article.ID)
	if w.calls != 1 || detail.StoryID != storyForArticle(first) || detail.Matching.Provider != "deterministic" || detail.Matching.Attempts != 1 || detail.Matching.Failure != "" || detail.Matching.NewFacts != nil || detail.Matching.Candidates != nil {
		t.Fatal("late headline match bought another classification or stayed separate", w.calls, detail)
	}
}

func TestStoryMatchingSavedSuccessAppliesWithoutRepurchase(t *testing.T) {
	db, _ := matchingDatabase(t)
	first, second := matchingPair()
	importMatching(t, db, first, second)
	article, _ := domain.NormalizeArticle(second, matchingAt)
	confidence := .96
	receipt := domain.StoryMatchDecision{ArticleID: article.ID, EvidenceKey: curation.MatchEvidenceKey(article), StationID: domain.DefaultChannel().ID, StoryID: storyForArticle(first), CandidateIDs: []string{storyForArticle(first)}, Confidence: &confidence, Status: "pending", At: matchingAt, Attempts: 2, PromptVersion: "story-matching-v1"}
	if claimed, err := db.ClaimStoryMatch(context.Background(), receipt); err != nil || !claimed {
		t.Fatal(err)
	}
	receipt.Status = "matched"
	if err := db.FinishStoryMatch(context.Background(), receipt); err != nil {
		t.Fatal(err)
	}
	w := &scriptedMatcher{err: errors.New("saved answer must not be bought again")}
	installMatcher(db, w, nil)
	if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	detail, _ := db.Report(context.Background(), article.ID)
	if w.calls != 0 || detail.StoryID != receipt.StoryID || detail.Matching.Attempts != 2 || detail.Matching.PromptVersion != "story-matching-v1" || detail.Matching.AttachThreshold != 0 {
		t.Fatal("saved accepted match did not recover attachment", w.calls, detail)
	}
}

func TestStoryMatchingRetryPassBoundsActualAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, _ := matchingDatabase(t)
		first, _ := matchingPair()
		importMatching(t, db, first)
		for i := 0; i < domain.StoryMatchRetryAttemptLimit+1; i++ {
			article := domain.Article{URL: fmt.Sprintf("https://bound.example/%d", i), Publisher: "Fictional", Title: fmt.Sprintf("Nighthawk Alpha%d Beta%d Gamma%d Delta%d", i, i, i, i), Excerpt: "Nighthawk robotics", PublishedAt: matchingAt}
			importMatching(t, db, article)
			article, _ = domain.NormalizeArticle(article, matchingAt)
			receipt := domain.StoryMatchDecision{ArticleID: article.ID, EvidenceKey: curation.MatchEvidenceKey(article), StationID: domain.DefaultChannel().ID, Status: "pending", At: matchingAt, Attempts: 1}
			if claimed, err := db.ClaimStoryMatch(context.Background(), receipt); err != nil || !claimed {
				t.Fatal(err)
			}
			receipt.Status = "deferred"
			if err := db.FinishStoryMatch(context.Background(), receipt); err != nil {
				t.Fatal(err)
			}
		}
		w := &scriptedMatcher{choose: func(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
			raw, err := json.Marshal(request.Input)
			var input struct {
				EarlierItems []json.RawMessage `json:"earlier_items"`
			}
			if err != nil || json.Unmarshal(raw, &input) != nil || len(input.EarlierItems) == 0 {
				t.Fatal("missing candidate input", string(raw), err)
			}
			return matchAnswer(len(input.EarlierItems), -1, .05), nil
		}}
		installMatcher(db, w, nil)
		if _, err := db.Import(context.Background(), nil, matchingAt.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if w.calls != domain.StoryMatchRetryAttemptLimit {
			t.Fatal("retry pass exceeded its attempted-call bound", w.calls)
		}
	})
}
