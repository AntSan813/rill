package acquisition_test

import (
	"context"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/feeds"
)

func TestSourcePublisherRSSAndWebsiteDefaultsAndOverride(t *testing.T) {
	for _, kind := range []string{"rss", "website"} {
		for _, test := range []struct{ name, publisher, want string }{
			{"absent", "", "Fixture News"},
			{"blank", "   ", "Fixture News"},
			{"shared outlet", "The Verge", "The Verge"},
		} {
			t.Run(kind+"/"+test.name, func(t *testing.T) {
				fixture := newWebsiteFixture(t, feeds.WebsiteMinimumLinks)
				source := websiteSource()
				source.Publisher = test.publisher
				date := fixture.now.Add(-time.Hour).Format(time.RFC3339)
				fixture.pages["/news/post-00"] = discoveryResponse{body: websitePage(0, date), contentType: "text/html"}
				var connector acquisition.Connector = acquisition.Website{Client: fixture.client, Links: &websiteMemoryLinks{}}
				if kind == "rss" {
					source.Kind, source.URL, source.Website = kind, "https://website.example/rss", nil
					fixture.pages["/rss"] = discoveryResponse{
						body:        `<rss><channel><item><title>Fictional report</title><link>https://website.example/news/post-00</link><description>A synthetic report summary.</description><pubDate>` + date + `</pubDate></item></channel></rss>`,
						contentType: "application/rss+xml",
					}
					connector = acquisition.RSS{Client: fixture.client}
				}
				result, err := connector.Fetch(context.Background(), source, fixture.now)
				if err != nil || len(result.Reports) != 1 {
					t.Fatal("publisher fixture failed", result, err)
				}
				if got := result.Reports[0].Publisher; got != test.want {
					t.Fatalf("publisher = %q, want %q", got, test.want)
				}
				if err := source.Validate(); err != nil {
					t.Fatal("publisher changed otherwise valid source settings", err)
				}
				if result.Reports[0].Type != "" || result.Reports[0].LinkedURL != "" {
					t.Fatal("publisher changed legacy article metadata", result.Reports[0])
				}
			})
		}
	}
}
