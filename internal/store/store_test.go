package store_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

var now = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

func database(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}
func article(url, title string) domain.Article {
	return domain.Article{URL: url, Publisher: "Example News", Title: title, Excerpt: "A fictional test report.", PublishedAt: now.Add(-time.Hour), Labels: []string{"Technology", "Models"}}
}

func TestEvidenceRefreshCorrectionAndConservativeGrouping(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	a := article("https://example.com/atlas?utm_source=feed#top", "Atlas releases an open language model for developers")
	first, err := db.Import(ctx, []domain.Article{a}, now)
	if err != nil || first.Added != 1 {
		t.Fatalf("import: %+v %v", first, err)
	}
	stories, _ := db.Stories(ctx)
	original := stories[0]
	a.URL = "https://example.com/atlas"
	refresh, err := db.Import(ctx, []domain.Article{a}, now.Add(time.Hour))
	if err != nil || refresh.Unchanged != 1 {
		t.Fatalf("refresh: %+v %v", refresh, err)
	}
	current, _ := db.Story(ctx, original.ID)
	if current.Version != 1 {
		t.Fatal("a retrieval timestamp invented a revision")
	}
	a.Excerpt = "Correction: the fictional model remains available only to invited developers."
	if _, err = db.Import(ctx, []domain.Article{a}, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	versions, _ := db.Versions(ctx, original.ID)
	if len(versions) != 2 || versions[0].Summary != a.Excerpt || versions[1].Summary != original.Summary {
		t.Fatalf("evidence snapshots changed: %+v", versions)
	}
	b := article("https://other.example/atlas", a.Title)
	b.Publisher = "Other News"
	c := article("https://example.com/chips", "New inference chips reduce data center energy use")
	if _, err = db.Import(ctx, []domain.Article{b, c}, now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	stories, _ = db.Stories(ctx)
	if len(stories) != 2 {
		t.Fatalf("same topic is not the same event: got %d stories", len(stories))
	}
	merged, _ := db.Story(ctx, original.ID)
	if len(merged.Sources) != 2 || merged.Version != 3 {
		t.Fatalf("same event did not combine evidence: %+v", merged)
	}
}

func TestInvalidImportAndPublicationAreAtomic(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	good := article("https://example.com/valid", "An independently valid source")
	bad := article("file:///etc/passwd", "An invalid source")
	if _, err := db.Import(ctx, []domain.Article{good, bad}, now); err == nil {
		t.Fatal("invalid batch accepted")
	}
	stories, _ := db.Stories(ctx)
	if len(stories) != 0 {
		t.Fatal("invalid import left partial evidence")
	}
	if _, err := db.Import(ctx, []domain.Article{good}, now); err != nil {
		t.Fatal(err)
	}
	stories, _ = db.Stories(ctx)
	segment := domain.Segment{ID: "valid-segment", StoryID: stories[0].ID, StoryVersion: 1, CacheKey: "test-cache"}
	show := domain.Show{ID: "invalid-show", ChannelID: "ai-tech", CreatedAt: now, Items: []domain.ShowItem{{SegmentID: "missing", Position: 0}}}
	if err := db.Publish(ctx, show, []domain.Segment{segment}); err == nil {
		t.Fatal("publication referencing a missing segment accepted")
	}
	if _, err := db.Segment(ctx, segment.ID); err != store.ErrNotFound {
		t.Fatal("failed publication leaked a segment")
	}
	if _, err := db.Show(ctx, show.ID); err != store.ErrNotFound {
		t.Fatal("failed publication leaked a show")
	}
}

func TestConcurrentRefreshIsIdempotent(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	a := article("https://example.com/same", "Concurrent refresh of the same report")
	var wg sync.WaitGroup
	results := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := db.Import(ctx, []domain.Article{a}, now); results <- err }()
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	stories, _ := db.Stories(ctx)
	if len(stories) != 1 || stories[0].Version != 1 {
		t.Fatalf("concurrent duplicate evidence: %+v", stories)
	}
}

func TestPersistenceAndListenerIsolation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "persist.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Import(ctx, []domain.Article{article("https://example.com/persist", "Persisted report")}, now); err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(ctx)
	seg := domain.Segment{ID: "seg", StoryID: stories[0].ID, StoryVersion: 1, CacheKey: "key"}
	show := domain.Show{ID: "show", ChannelID: "ai-tech", CreatedAt: now, Items: []domain.ShowItem{{SegmentID: "seg"}}}
	if err = db.Publish(ctx, show, []domain.Segment{seg}); err != nil {
		t.Fatal(err)
	}
	if err = db.MarkHeard(ctx, "alice", "seg", now); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	heard, _ := db.History(ctx, "alice")
	other, _ := db.History(ctx, "bob")
	if len(heard) != 1 || len(other) != 0 {
		t.Fatal("listener history was lost or leaked")
	}
	if _, err = db.Show(ctx, "show"); err != nil {
		t.Fatal(err)
	}
}

func TestPublishedCoverageOrdersFractionalSecondsNumerically(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if _, err := db.Import(ctx, []domain.Article{article("https://example.com/time", "Ordered coverage")}, now); err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(ctx)
	for i, stamp := range []time.Time{now.Add(100 * time.Millisecond), now.Add(110 * time.Millisecond)} {
		id := []string{"earlier", "later"}[i]
		segment := domain.Segment{ID: id, StoryID: stories[0].ID, StoryVersion: i + 1, CacheKey: id}
		show := domain.Show{ID: id, ChannelID: "ai-tech", CreatedAt: stamp, Items: []domain.ShowItem{{SegmentID: id}}}
		if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
			t.Fatal(err)
		}
	}
	last, err := db.LastPublishedSegment(ctx, stories[0].ID, "ai-tech")
	if err != nil || last.ID != "later" {
		t.Fatal("coverage order compared 0.1 and 0.11 lexically")
	}
}
