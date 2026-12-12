package store

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
)

type retryMatcherFunc func(context.Context, domain.Article, []domain.Story, string, time.Time) *domain.StoryMatchDecision

func (f retryMatcherFunc) Match(ctx context.Context, report domain.Article, stories []domain.Story, station string, at time.Time) *domain.StoryMatchDecision {
	return f(ctx, report, stories, station, at)
}

func retryBacklog(t *testing.T, count int, at time.Time) *Store {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "backlog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.EnsureChannel(context.Background(), domain.DefaultChannel()); err != nil {
		t.Fatal(err)
	}
	tx, err := db.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := 0; i < count; i++ {
		report, _ := domain.NormalizeArticle(domain.Article{URL: fmt.Sprintf("https://backlog.example/%d", i), Publisher: "Fictional", Title: fmt.Sprintf("Nighthawk Alpha%d Beta%d Gamma%d Delta%d", i, i, i, i), Excerpt: "Nighthawk robotics", PublishedAt: at}, at)
		raw, _ := json.Marshal(report)
		if _, err = tx.Exec("INSERT INTO articles(id,url,data) VALUES(?,?,?)", report.ID, report.URL, raw); err != nil {
			t.Fatal(err)
		}
		story := domain.Story{ID: domain.Hash("story", report.ID), Version: 1, Importance: .5, Title: report.Title, Summary: report.Excerpt, LatestPublishedAt: at, Sources: []domain.Article{report}}
		if err = saveStory(context.Background(), tx, story); err != nil {
			t.Fatal(err)
		}
		decision := domain.StoryMatchDecision{ArticleID: report.ID, EvidenceKey: curation.MatchEvidenceKey(report), StationID: domain.DefaultChannel().ID, Status: "deferred", Attempts: 1, At: at.Add(-time.Minute), FirstAttemptAt: at.Add(-time.Minute)}
		raw, _ = json.Marshal(decision)
		if _, err = tx.Exec("INSERT INTO story_match_decisions(article_id,acquisition_scope,data) VALUES(?,'',?)", report.ID, raw); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestDeferredRetryBacklogImportsFreshReportBeforeBoundedPage(t *testing.T) {
	at := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	db := retryBacklog(t, 700, at)
	fresh, _ := domain.NormalizeArticle(domain.Article{URL: "https://fresh.example/discovery", Publisher: "Fictional", Title: "A newly discovered ocean moon", PublishedAt: at}, at)
	seen := map[string]bool{}
	calls := 0
	db.SetStoryMatcher(retryMatcherFunc(func(ctx context.Context, report domain.Article, _ []domain.Story, _ string, _ time.Time) *domain.StoryMatchDecision {
		if report.ID == fresh.ID {
			return nil
		}
		var imported bool
		if err := db.db.QueryRowContext(context.WithoutCancel(ctx), "SELECT EXISTS(SELECT 1 FROM articles WHERE id=?)", fresh.ID).Scan(&imported); err != nil || !imported {
			t.Fatal("retry work ran before the fresh report was committed", err)
		}
		calls++
		seen[report.ID] = true
		return nil
	}), domain.DefaultChannel().ID)
	for page := 1; page <= 2; page++ {
		beforeCalls, beforeSeen := calls, len(seen)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		result, err := db.Import(ctx, []domain.Article{fresh}, at)
		cancel()
		if err != nil || page == 1 && result.Added != 1 || calls-beforeCalls > domain.StoryMatchRetryPageLimit || calls == beforeCalls || len(seen) <= beforeSeen {
			t.Fatal("large no-dispatch backlog blocked import, exceeded its page or failed to progress", result, err, calls-beforeCalls, len(seen))
		}
	}
}

func TestDeferredRetryWallBudgetDoesNotHoldOtherImports(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		at := time.Now()
		db := retryBacklog(t, 1, at)
		entered := make(chan struct{})
		db.SetStoryMatcher(retryMatcherFunc(func(ctx context.Context, report domain.Article, _ []domain.Story, _ string, _ time.Time) *domain.StoryMatchDecision {
			if report.Publisher != "Fictional" {
				return nil
			}
			if !db.importMu.TryLock() {
				t.Error("retry work retained import serialization")
				close(entered)
				return nil
			}
			db.importMu.Unlock()
			close(entered)
			<-ctx.Done()
			return nil
		}), domain.DefaultChannel().ID)
		started := time.Now()
		done := make(chan error, 1)
		go func() { _, err := db.Import(context.Background(), nil, at); done <- err }()
		<-entered
		ctx := WithStoryMatchingBudget(context.Background())
		fresh := domain.Article{URL: "https://fresh.example/parallel", Publisher: "New outlet", Title: "Fresh unrelated discovery", PublishedAt: at}
		result, err := db.Import(ctx, []domain.Article{fresh}, at)
		if err != nil || result.Added != 1 || time.Since(started) != 0 {
			t.Fatal("optional retries held import admission", result, err, time.Since(started))
		}
		if err := <-done; err != nil || time.Since(started) != domain.StoryMatchRetryPassTimeout {
			t.Fatal("optional retry bookkeeping escaped its wall budget", err, time.Since(started))
		}
	})
}

func TestDeferredRetriesWaitForAllRefreshImports(t *testing.T) {
	at := time.Now().UTC()
	db := retryBacklog(t, 1, at)
	ctx := WithStoryMatchingBudget(context.Background())
	source, err := db.SaveSource(ctx, domain.Source{Name: "Fixture wire", Kind: "rss", URL: "https://fixture.example/feed", Access: "public", Enabled: true}, 0, at)
	if err != nil {
		t.Fatal(err)
	}
	fresh, _ := domain.NormalizeArticle(domain.Article{URL: "https://fresh.example/catalog", Publisher: "Catalog", Title: "Fresh ocean moon discovery", PublishedAt: at}, at)
	feed, _ := domain.NormalizeArticle(domain.Article{URL: "https://fresh.example/feed", Publisher: "Feed", Title: "Fresh unrelated spacecraft discovery", PublishedAt: at}, at)
	calls := 0
	db.SetStoryMatcher(retryMatcherFunc(func(ctx context.Context, report domain.Article, _ []domain.Story, _ string, _ time.Time) *domain.StoryMatchDecision {
		if report.ID == fresh.ID || report.ID == feed.ID {
			return nil
		}
		calls++
		for _, id := range []string{fresh.ID, feed.ID} {
			var imported bool
			if err := db.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM articles WHERE id=?)", id).Scan(&imported); err != nil || !imported {
				t.Fatal("retry preceded one of the refresh's imports", id, err)
			}
		}
		return nil
	}), domain.DefaultChannel().ID)
	if _, err := db.Import(ctx, []domain.Article{fresh}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ImportSource(ctx, source, nil, []domain.Article{feed}, 0, at); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("retry held a source acquisition worker before the batch completed", calls)
	}
	db.RetryStoryMatches(ctx, at)
	db.RetryStoryMatches(ctx, at)
	if calls != 1 {
		t.Fatal("refresh did not run exactly one bounded retry pass", calls)
	}
}

func TestDeferredRetryPassHasFreshIndependentBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		at := time.Now().UTC()
		db := retryBacklog(t, 3, at)
		preflight := WithStoryMatchingBudget(context.Background())
		preflightBudget := preflight.Value(matchingBudgetKey{}).(*matchingBudget)
		preflightBudget.used = domain.StoryMatchPreflightBudget
		calls := 0
		db.SetStoryMatcher(retryMatcherFunc(func(ctx context.Context, _ domain.Article, _ []domain.Story, _ string, _ time.Time) *domain.StoryMatchDecision {
			calls++
			budget, ok := ctx.Value(matchingBudgetKey{}).(*matchingBudget)
			if !ok || budget == preflightBudget || budget.limit != domain.StoryMatchRetryBudget {
				t.Error("retry pass reused preflight budget instead of its fresh budget", budget)
			}
			return nil
		}), domain.DefaultChannel().ID)
		db.RetryStoryMatches(preflight, at)
		if calls != 3 {
			t.Fatal("preflight budget starved the independent retry budget", calls)
		}
		db.RetryStoryMatches(preflight, at)
		if calls != 3 {
			t.Fatal("the shared retry flag allowed a second retry pass", calls)
		}
		if preflightBudget.used != domain.StoryMatchPreflightBudget {
			t.Fatal("retry work consumed the preflight budget", preflightBudget.used)
		}
	})
}

func TestDeferredRetriesTerminalizeMissingAndChangedEvidence(t *testing.T) {
	at := time.Now().UTC()
	db := retryBacklog(t, 2, at)
	decisions, err := many[domain.StoryMatchDecision](context.Background(), db.db, "SELECT data FROM story_match_decisions ORDER BY article_id")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec("DELETE FROM articles WHERE id=?", decisions[0].ArticleID); err != nil {
		t.Fatal(err)
	}
	decisions[1].EvidenceKey = "outdated evidence"
	decisions[1].EvidenceChanges = domain.StoryMatchEvidenceRefreshLimit
	if err := db.replaceStoryMatch(context.Background(), decisions[1]); err != nil {
		t.Fatal(err)
	}
	db.SetStoryMatcher(retryMatcherFunc(func(context.Context, domain.Article, []domain.Story, string, time.Time) *domain.StoryMatchDecision {
		t.Fatal("permanently stale evidence purchased classification")
		return nil
	}), domain.DefaultChannel().ID)
	if _, err := db.Import(context.Background(), nil, at); err != nil {
		t.Fatal(err)
	}
	for _, old := range decisions {
		saved, err := db.StoryMatchDecision(context.Background(), old.ArticleID)
		if err != nil || saved.Status != "retained" || saved.Retryable(at.Add(time.Hour)) {
			t.Fatal("permanently stale receipt remains in future retry pages", saved, err)
		}
	}
}

func TestLegacyFailedReceiptsCannotOccupyRetryPagesForever(t *testing.T) {
	at := time.Now().UTC()
	db := retryBacklog(t, domain.StoryMatchRetryPageLimit+1, at)
	if _, err := db.db.Exec(`UPDATE story_match_decisions SET data=json_remove(json_set(data,'$.status','failed'),'$.attempts') WHERE article_id IN (SELECT article_id FROM story_match_decisions ORDER BY article_id LIMIT ?)`, domain.StoryMatchRetryPageLimit); err != nil {
		t.Fatal(err)
	}
	calls := 0
	db.SetStoryMatcher(retryMatcherFunc(func(context.Context, domain.Article, []domain.Story, string, time.Time) *domain.StoryMatchDecision {
		calls++
		return nil
	}), domain.DefaultChannel().ID)
	for i := 0; i < 2; i++ {
		if _, err := db.Import(context.Background(), nil, at); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("final legacy failures hid later deferred receipts", calls)
	}
	var eligible int
	if err := db.db.QueryRow("SELECT count(*) FROM story_match_decisions WHERE json_extract(data,'$.status')='failed' AND json_extract(data,'$.attempts') IS NULL").Scan(&eligible); err != nil || eligible != 0 {
		t.Fatal("legacy failures remain in future pages", eligible, err)
	}
}

func TestUnappliedMatchedReceiptsYieldToLaterRetryPages(t *testing.T) {
	at := time.Now().UTC()
	db := retryBacklog(t, domain.StoryMatchRetryPageLimit+1, at)
	if _, err := db.db.Exec(`UPDATE story_match_decisions SET data=json_set(data,'$.status','matched','$.story_id','unavailable-target') WHERE article_id IN (SELECT article_id FROM story_match_decisions ORDER BY article_id LIMIT ?)`, domain.StoryMatchRetryPageLimit); err != nil {
		t.Fatal(err)
	}
	db.SetStoryMatcher(retryMatcherFunc(func(context.Context, domain.Article, []domain.Story, string, time.Time) *domain.StoryMatchDecision {
		t.Fatal("unavailable station dispatched matching")
		return nil
	}), "")
	for i := 0; i < 2; i++ {
		if _, err := db.Import(context.Background(), nil, at); err != nil {
			t.Fatal(err)
		}
	}
	var deferred int
	if err := db.db.QueryRow("SELECT count(*) FROM story_match_decisions WHERE julianday(json_extract(data,'$.retry_at'))>julianday(?)", at.Format(time.RFC3339Nano)).Scan(&deferred); err != nil || deferred != domain.StoryMatchRetryPageLimit+1 {
		t.Fatal("temporarily unavailable matches monopolized the oldest page", deferred, err)
	}
	before, err := many[domain.StoryMatchDecision](context.Background(), db.db, "SELECT data FROM story_match_decisions ORDER BY article_id")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(context.Background(), nil, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	after, err := many[domain.StoryMatchDecision](context.Background(), db.db, "SELECT data FROM story_match_decisions ORDER BY article_id")
	if err != nil || domain.JSONHash(before) != domain.JSONHash(after) {
		t.Fatal("not-due matches were scanned and postponed again", after, err)
	}
}

func TestUnavailableMatchTargetsLeaveRetryPages(t *testing.T) {
	at := time.Now().UTC()
	db := retryBacklog(t, domain.StoryMatchRetryPageLimit+1, at)
	if _, err := db.db.Exec(`UPDATE story_match_decisions SET data=json_set(data,'$.status','matched','$.story_id','unavailable-target') WHERE article_id IN (SELECT article_id FROM story_match_decisions ORDER BY article_id LIMIT ?)`, domain.StoryMatchRetryPageLimit); err != nil {
		t.Fatal(err)
	}
	calls := 0
	db.SetStoryMatcher(retryMatcherFunc(func(context.Context, domain.Article, []domain.Story, string, time.Time) *domain.StoryMatchDecision {
		calls++
		return nil
	}), domain.DefaultChannel().ID)
	for i := 0; i < 2; i++ {
		if _, err := db.Import(context.Background(), nil, at); err != nil {
			t.Fatal(err)
		}
	}
	var retained int
	if err := db.db.QueryRow("SELECT count(*) FROM story_match_decisions WHERE json_extract(data,'$.status')='retained'").Scan(&retained); err != nil || retained != domain.StoryMatchRetryPageLimit || calls != 1 {
		t.Fatal("permanently ineligible targets monopolized the retry page", retained, calls, err)
	}
}
