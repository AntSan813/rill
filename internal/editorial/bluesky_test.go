package editorial_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/feeds"
)

func TestBlueskyRSSPublisherIdentitySurvivesSourceSaveAndJoin(t *testing.T) {
	for _, postFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("post-first=%t", postFirst), func(t *testing.T) {
			ctx := context.Background()
			db, _ := matchingDatabase(t)
			topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Everything", Enabled: true}, 0, matchingAt)
			if err != nil {
				t.Fatal(err)
			}
			rss, err := db.SaveSource(ctx, domain.Source{OwnerID: "owner", Name: "The Verge", Kind: "rss", URL: "https://theverge.com/feed", Access: "public", Enabled: true}, 0, matchingAt)
			if err != nil {
				t.Fatal(err)
			}
			// Decode the additive wire field so the regression also runs against
			// the old Source struct, which silently ignores publisher.
			var bluesky domain.Source
			if err := json.Unmarshal([]byte(`{"owner_id":"owner","name":"The Verge (Bluesky)","publisher":"The Verge","kind":"bluesky","url":"https://bsky.app/profile/did:web:theverge.com","access":"public","enabled":true}`), &bluesky); err != nil {
				t.Fatal(err)
			}
			bluesky, err = db.SaveSource(ctx, bluesky, 0, matchingAt)
			if err != nil {
				t.Fatal("distinct configuration names should save for one outlet", err)
			}
			bluesky, err = db.Source(ctx, bluesky.ID)
			if err != nil {
				t.Fatal(err)
			}
			articles, err := feeds.Parse([]byte(`<rss><channel><item><title>A fictional battery reaches production</title><link>https://theverge.com/battery</link><description>A synthetic report on a new battery design.</description><pubDate>`+matchingAt.Add(-time.Hour).Format(time.RFC1123Z)+`</pubDate></item></channel></rss>`), feeds.Feed{Name: rss.Name, URL: rss.URL}, matchingAt, 20)
			if err != nil || len(articles) != 1 {
				t.Fatal("RSS fixture failed", articles, err)
			}
			body := []byte(`{"feed":[{"post":{"uri":"at://did:web:theverge.com/app.bsky.feed.post/3linked","author":{"did":"did:web:theverge.com","handle":"theverge.com"},"record":{"text":"Our detailed look at the new battery.","createdAt":"` + matchingAt.Add(-time.Minute).Format(time.RFC3339) + `","facets":[{"features":[{"$type":"app.bsky.richtext.facet#link","uri":"https://theverge.com/battery"}]}]},"indexedAt":"` + matchingAt.Format(time.RFC3339) + `"}}]}`)
			posts, err := feeds.BlueskyReports(body, bluesky, matchingAt, 20)
			if err != nil || len(posts.Reports) != 1 {
				t.Fatal("Bluesky fixture failed", posts, err)
			}
			sources, reports := []domain.Source{rss, bluesky}, []domain.Article{articles[0], posts.Reports[0]}
			if postFirst {
				sources[0], sources[1], reports[0], reports[1] = sources[1], sources[0], reports[1], reports[0]
			}
			for i, source := range sources {
				connection, err := db.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, matchingAt)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{reports[i]}, 0, matchingAt); err != nil {
					t.Fatal(err)
				}
			}
			stories, err := db.Stories(ctx)
			if err != nil || len(stories) != 1 || len(stories[0].Sources) != 2 {
				t.Fatal("RSS and Bluesky did not join as separate reports", stories, err)
			}
			raw, err := json.Marshal(editorial.StoryJudgeRequest(domain.DefaultChannel(), stories[0]).Input)
			if err != nil {
				t.Fatal(err)
			}
			var input struct {
				DistinctOutlets int                          `json:"distinct_outlets"`
				Outlets         []struct{ Name string }      `json:"outlets"`
				Reports         []struct{ Publisher string } `json:"reports"`
			}
			if err := json.Unmarshal(raw, &input); err != nil {
				t.Fatal(err)
			}
			if input.DistinctOutlets != 1 || len(input.Outlets) != 1 || input.Outlets[0].Name != "the verge" || len(input.Reports) != 2 {
				t.Fatalf("one publisher became multiple outlets: %s", raw)
			}
			for _, report := range input.Reports {
				if report.Publisher != "The Verge" {
					t.Fatalf("configuration name leaked into publisher identity: %s", raw)
				}
			}
		})
	}
}
