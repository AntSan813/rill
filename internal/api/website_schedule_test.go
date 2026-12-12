package api

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestWebsiteWorkerDelayUsesSourceFloorAcrossOffsetTopics(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "schedule.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	started := time.Date(2026, time.October, 22, 10, 0, 0, 0, time.UTC)
	clock := started
	s := Server{Store: db, DynamicSources: true, Now: func() time.Time { return clock }}
	source, err := db.SaveSource(ctx, domain.Source{Name: "Website schedule", Kind: "website", URL: "https://site.example/news", Access: "public", Enabled: true}, 0, started)
	if err != nil {
		t.Fatal(err)
	}
	addConnection := func(source domain.Source, name string) domain.Connection {
		t.Helper()
		topic, err := db.SaveTopic(ctx, domain.Topic{Name: name, Enabled: true}, 0, clock)
		if err != nil {
			t.Fatal(err)
		}
		connection, err := db.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, IntervalMinutes: domain.WebsiteMinIntervalMinutes, Enabled: true}, 0, clock)
		if err != nil {
			t.Fatal(err)
		}
		return connection
	}
	first := addConnection(source, "First schedule")
	if _, err := db.BeginFetch(ctx, source, []domain.Connection{first}, started); err != nil {
		t.Fatal(err)
	}
	clock = started.Add(time.Minute)
	addConnection(source, "Offset schedule")
	interval := time.Duration(domain.WebsiteMinIntervalMinutes) * time.Minute
	maximum := interval * 2
	if delay := s.nextSourceDelay(ctx, maximum); delay != interval-time.Minute {
		t.Fatal("worker is waking before the Website can be fetched", delay)
	}
	clock = started.Add(interval)
	if delay := s.nextSourceDelay(ctx, maximum); delay != time.Second {
		t.Fatal("Website floor prevented a due check", delay)
	}
	// Another kind remains independently due and retains the existing wake rule.
	clock = started.Add(time.Minute)
	rss, err := db.SaveSource(ctx, domain.Source{Name: "RSS schedule", Kind: "rss", URL: "https://feed.example/rss", Access: "public", Enabled: true}, 0, started)
	if err != nil {
		t.Fatal(err)
	}
	addConnection(rss, "RSS schedule")
	if delay := s.nextSourceDelay(ctx, maximum); delay != time.Second {
		t.Fatal("Website pacing delayed another connector", delay)
	}
}
