package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

const blueskyImportDID = "did:plc:abcdefghijklmnopqrstuvwx"

func blueskyImportStore(t *testing.T, owner string) (*Store, time.Time, domain.Topic, domain.Source, domain.Connection) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	db, err := Open(filepath.Join(t.TempDir(), "bluesky.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	channel := domain.DefaultChannel()
	if owner != "" {
		channel.ID, channel.OwnerID = "owner-station", owner
	}
	if _, err := db.EnsureChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Everything", Enabled: true}, 0, at)
	if err != nil {
		t.Fatal(err)
	}
	source, err := db.SaveSource(ctx, domain.Source{OwnerID: owner, Name: "Synthetic News", Kind: "bluesky", URL: domain.BlueskyProfileURL(blueskyImportDID), Access: "public", Enabled: true, Bluesky: &domain.BlueskyConfig{Handle: "news.example"}}, 0, at)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := db.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, IntervalMinutes: 15, Enabled: true}, 0, at)
	if err != nil {
		t.Fatal(err)
	}
	return db, at, topic, source, connection
}

func syntheticBlueskyPoll(t *testing.T, source domain.Source, at time.Time, count int) []domain.Article {
	t.Helper()
	texts := []string{
		"A fictional observatory detects a moon near a distant planet.",
		"Synthetic battery researchers publish a compact storage design.",
		"Community gardeners open a seed library in the town square.",
	}
	feed := make([]any, 0, count)
	for i, text := range texts[:count] {
		date := at.Add(time.Duration(i-3) * time.Minute).Format(time.RFC3339Nano)
		feed = append(feed, map[string]any{"post": map[string]any{
			"uri":       fmt.Sprintf("at://%s/app.bsky.feed.post/post%d", blueskyImportDID, i),
			"author":    map[string]any{"did": blueskyImportDID, "handle": "news.example", "labels": []any{}},
			"record":    map[string]any{"$type": "app.bsky.feed.post", "text": text, "createdAt": date},
			"indexedAt": date,
			"labels":    []any{},
		}})
	}
	raw, err := json.Marshal(map[string]any{"feed": feed})
	if err != nil {
		t.Fatal(err)
	}
	result, err := feeds.BlueskyReports(raw, source, at, feeds.DefaultMaxItems)
	if err != nil || len(result.Reports) != count || result.DroppedDates != 0 {
		t.Fatal("synthetic poll did not yield the expected posts", result, err)
	}
	return result.Reports
}

func TestBlueskyPollImportIsUnchangedUntilOnePostArrives(t *testing.T) {
	db, at, _, source, connection := blueskyImportStore(t, "owner")
	ctx := context.Background()
	first := syntheticBlueskyPoll(t, source, at, 2)
	result, err := db.ImportSource(ctx, source, []domain.Connection{connection}, first, 0, at)
	if err != nil || result.Added != 2 || result.Updated != 0 || result.Unchanged != 0 {
		t.Fatal("initial posts were not imported once", result, err)
	}
	versions := func() int {
		t.Helper()
		var count int
		if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM report_versions").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if count := versions(); count != 2 {
		t.Fatal("initial poll made extra report versions", count)
	}
	// Reparse the identical immutable records at a later observation time.
	second := syntheticBlueskyPoll(t, source, at, 2)
	result, err = db.ImportSource(ctx, source, []domain.Connection{connection}, second, 0, at.Add(time.Minute))
	if err != nil || result.Unchanged != 2 || result.Added != 0 || result.Updated != 0 || result.Developments != 0 || result.EvidenceOnly != 0 || versions() != 2 {
		t.Fatal("unchanged posts invented report or development revisions", result, err)
	}
	third := syntheticBlueskyPoll(t, source, at, 3)
	result, err = db.ImportSource(ctx, source, []domain.Connection{connection}, third, 0, at.Add(2*time.Minute))
	if err != nil || result.Added != 1 || result.Unchanged != 2 || result.Updated != 0 || versions() != 3 {
		t.Fatal("one new post did not import exactly once", result, err)
	}
}

func TestBlueskyLinkedArticleImportJoinsWithoutMatcherBothOrders(t *testing.T) {
	for _, owner := range []string{"", "owner"} {
		for _, postFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("owner=%s/post-first=%t", owner, postFirst), func(t *testing.T) {
				db, at, topic, bluesky, blueskyConnection := blueskyImportStore(t, owner)
				ctx := context.Background()
				rss, err := db.SaveSource(ctx, domain.Source{OwnerID: owner, Name: "Synthetic RSS", Kind: "rss", URL: "https://news.example/feed", Access: "public", Enabled: true}, 0, at)
				if err != nil {
					t.Fatal(err)
				}
				rssConnection, err := db.SaveConnection(ctx, domain.Connection{SourceID: rss.ID, TopicID: topic.ID, IntervalMinutes: 15, Enabled: true}, 0, at)
				if err != nil {
					t.Fatal(err)
				}
				article := domain.Article{URL: "https://news.example/announcement", Publisher: rss.Name, Title: "Synthetic laboratory announces its battery design", Excerpt: "A detailed original announcement about a fictional battery design.", PublishedAt: at.Add(-time.Hour)}
				post := domain.Article{Type: "post", URL: domain.BlueskyPostURL(blueskyImportDID, "3linked"), LinkedURL: article.URL, Publisher: bluesky.Name, Title: "Storage breakthrough enters production", Excerpt: "Freshly worded promotion uses wholly different vocabulary and claims.", PublishedAt: at.Add(-time.Minute)}
				firstSource, secondSource := rss, bluesky
				firstConnection, secondConnection := rssConnection, blueskyConnection
				first, second := article, post
				if postFirst {
					firstSource, secondSource = secondSource, firstSource
					firstConnection, secondConnection = secondConnection, firstConnection
					first, second = second, first
				}
				if _, err := db.ImportSource(ctx, firstSource, []domain.Connection{firstConnection}, []domain.Article{first}, 0, at); err != nil {
					t.Fatal(err)
				}
				before, err := db.Stories(ctx)
				if err != nil || len(before) != 1 {
					t.Fatal("first report did not create one story", before, err)
				}
				calls := 0
				db.SetStoryMatcher(retryMatcherFunc(func(context.Context, domain.Article, []domain.Story, string, time.Time) *domain.StoryMatchDecision {
					calls++
					t.Error("same capture URL must never dispatch an AI matcher")
					return nil
				}), domain.DefaultChannel().ID)
				if station := db.matchingStation(ctx, owner, secondSource.ID); station == "" {
					t.Fatal("fixture lacks a station that would admit matching")
				}
				result, err := db.ImportSource(ctx, secondSource, []domain.Connection{secondConnection}, []domain.Article{second}, 0, at.Add(time.Minute))
				after, storiesErr := db.Stories(ctx)
				if err != nil || storiesErr != nil || calls != 0 || result.Added != 1 || result.NewStories != 0 || result.EvidenceOnly != 1 || result.Developments != 0 || len(after) != 1 {
					t.Fatal("linked article did not corroborate the existing story", result, after, err, storiesErr, calls)
				}
				if after[0].ID != before[0].ID || after[0].Development() != before[0].Development() || !after[0].LatestPublishedAt.Equal(before[0].LatestPublishedAt) || len(after[0].Sources) != 2 || after[0].ChangeReason != "Shares the same linked article as an existing report" {
					t.Fatal("linked corroboration changed coverage or lost distinct reports", before[0], after[0])
				}
			})
		}
	}
}

func TestBlueskySharesOwnedSourceLimitAndScheduleFloor(t *testing.T) {
	db, at, topic, bluesky, _ := blueskyImportStore(t, "owner")
	ctx := context.Background()
	for i := 0; i < domain.OwnedSourceLimit-1; i++ {
		kind := "rss"
		if i == 0 {
			kind = "website"
		}
		_, err := db.SaveSource(ctx, domain.Source{OwnerID: "owner", Name: fmt.Sprintf("Synthetic %d", i), Kind: kind, URL: fmt.Sprintf("https://source%d.example/feed", i), Access: "public", Enabled: true}, 0, at)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.SaveSource(ctx, domain.Source{OwnerID: "owner", Name: "Over limit", Kind: "bluesky", URL: domain.BlueskyProfileURL("did:web:another.example"), Access: "public", Enabled: true}, 0, at); !errors.Is(err, ErrSourceLimit) {
		t.Fatal("Bluesky escaped the shared creator source limit", err)
	}
	connection, err := db.SaveConnection(ctx, domain.Connection{SourceID: bluesky.ID, TopicID: topic.ID, IntervalMinutes: 14, Enabled: true}, 1, at)
	if err == nil {
		t.Fatal("Bluesky escaped the owned 15-minute schedule floor", connection)
	}
	catalog, err := db.SaveSource(ctx, domain.Source{Name: "Catalog Bluesky", Kind: "bluesky", URL: domain.BlueskyProfileURL("did:web:catalog.example"), Access: "public", Enabled: true}, 0, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveConnection(ctx, domain.Connection{SourceID: catalog.ID, TopicID: topic.ID, IntervalMinutes: 1, Enabled: true}, 0, at); err != nil {
		t.Fatal("catalog Bluesky sources acquired an unrequested interval floor", err)
	}
}
