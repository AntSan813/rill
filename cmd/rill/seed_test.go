package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func TestDemoSeedSnapshotStaysFreshInFutureYears(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "source-snapshot.json"))
	if err != nil {
		t.Fatalf("read bundled demo snapshot: %v", err)
	}
	futureNow := time.Date(2027, 6, 1, 12, 0, 0, 0, time.UTC)
	articles, err := parseSeedArticles(raw, futureNow)
	if err != nil {
		t.Fatalf("parseSeedArticles: %v", err)
	}
	if len(articles) != 6 {
		t.Fatalf("expected 6 demo articles, got %d", len(articles))
	}
	// Relative spacing between article 0 (04:00) and article 1 (03:30) stays 30m.
	if gap := articles[0].PublishedAt.Sub(articles[1].PublishedAt); gap != 30*time.Minute {
		t.Fatalf("expected 30m relative gap preserved, got %v", gap)
	}
	for _, article := range articles {
		if article.PublishedAt.After(futureNow) {
			t.Fatalf("article %s future-dated: %v > %v", article.ID, article.PublishedAt, futureNow)
		}
		if futureNow.Sub(article.PublishedAt) > 24*time.Hour {
			t.Fatalf("article %s not shifted near futureNow: %v", article.ID, article.PublishedAt)
		}
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "demo.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	channel, err := db.EnsureChannel(context.Background(), domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(context.Background(), articles, futureNow); err != nil {
		t.Fatalf("import shifted demo articles: %v", err)
	}
	producer := &editorial.Producer{
		Store:   db,
		Text:    providers.Preview{},
		Memory:  editorial.LocalMemory{Reader: db},
		Channel: channel,
		Now:     func() time.Time { return futureNow },
	}
	preview, err := producer.Preview(context.Background())
	if err != nil {
		t.Fatalf("producer preview: %v", err)
	}
	if preview.EligibleStories != 6 || preview.Excluded.TooOld != 0 || preview.Excluded.FutureDated != 0 {
		t.Fatalf("expected all 6 demo stories eligible in 2027, got eligible=%d excluded=%+v", preview.EligibleStories, preview.Excluded)
	}
}

func TestHistoricalSeedSnapshotPreservesExactTimestamps(t *testing.T) {
	raw := []byte(`{
		"articles": [{
			"id": "hist-1",
			"url": "https://archive.example.org/2025/report",
			"publisher": "Archive Daily",
			"title": "Historical fixture report",
			"excerpt": "Exact timestamps must be preserved when relative_to_now is absent.",
			"published_at": "2025-01-15T10:00:00Z",
			"retrieved_at": "2025-01-15T11:00:00Z",
			"labels": ["Technology"]
		}]
	}`)
	futureNow := time.Date(2027, 6, 1, 12, 0, 0, 0, time.UTC)
	articles, err := parseSeedArticles(raw, futureNow)
	if err != nil {
		t.Fatalf("parseSeedArticles: %v", err)
	}
	wantPub := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)
	wantRet := time.Date(2025, 1, 15, 11, 0, 0, 0, time.UTC)
	if !articles[0].PublishedAt.Equal(wantPub) || !articles[0].RetrievedAt.Equal(wantRet) {
		t.Fatalf("historical timestamps shifted unexpectedly: pub=%v ret=%v", articles[0].PublishedAt, articles[0].RetrievedAt)
	}
}
