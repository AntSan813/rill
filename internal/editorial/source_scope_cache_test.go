package editorial

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

type forbiddenLegacyRewrite struct{ calls int }

func (*forbiddenLegacyRewrite) Info() providers.Info {
	return providers.Info{Name: "legacy-cache-fixture", Mode: "preview"}
}

func (p *forbiddenLegacyRewrite) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	p.calls++
	return nil, fmt.Errorf("compatible legacy conversation must be reused")
}

func TestImplicitScopeAdoptsCompatibleLegacyCacheWithoutRewritingPublication(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "legacy-cache.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	report := domain.Article{URL: "https://example.com/legacy-cache", Publisher: "News", Title: "Atlas research changes deployment", Excerpt: "A bounded fictional report.", PublishedAt: now.Add(-time.Hour), Labels: []string{"Research"}}
	if _, err := db.Import(ctx, []domain.Article{report}, now); err != nil {
		t.Fatal(err)
	}
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(ctx)
	text := &forbiddenLegacyRewrite{}
	p := &Producer{Store: db, Text: text, Memory: LocalMemory{Reader: db}, Channel: channel, Now: func() time.Time { return now }}
	key := domain.Hash("segment-v3", stories[0].ID, fmt.Sprint(stories[0].Development()), p.dialogueFingerprint(channel), domain.JSONHash([]domain.Memory{}))
	segment := domain.Segment{ID: domain.Hash("segment", key), ChannelID: channel.ID, CacheKey: key, StoryID: stories[0].ID, StoryVersion: stories[0].Version, Sources: stories[0].Sources, Memories: []domain.Memory{}, Hosts: channel.Hosts, Title: stories[0].Title, Mode: "new", CreatedAt: now, Review: "preview", Writer: text.Info().Name}
	show := domain.Show{ID: "legacy-snapshot", ChannelID: channel.ID, CreatedAt: now, Items: []domain.ShowItem{{StoryID: segment.StoryID, SegmentID: segment.ID}}}
	if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	pool, err := p.ListeningPool(ctx, "listener", false, now)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := p.PrepareListening(ctx, pool[0].CoverageID, "listener", false)
	current := prepared.Show
	if err != nil || current.Items[0].SegmentID != segment.ID || text.calls != 0 {
		t.Fatal("compatible legacy cache regenerated", current, text.calls, err)
	}
	old, _ := db.Segment(ctx, segment.ID)
	oldShow, _ := db.Show(ctx, show.ID)
	cached, cacheErr := db.CachedSegment(ctx, key)
	if cacheErr != nil || cached.ID != segment.ID || domain.JSONHash(old) != domain.JSONHash(segment) || domain.JSONHash(oldShow) != domain.JSONHash(show) {
		t.Fatal("cache adoption changed published identity/body")
	}
}
