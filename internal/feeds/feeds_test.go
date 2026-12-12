package feeds_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/feeds"
)

func TestRSSAtomAndUnusableEvidence(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	feed := feeds.Feed{Name: "Test"}
	rss := `<rss version="2.0"><channel><item><title>Model &amp; tools</title><link>https://example.com/a?utm_source=rss</link><description><![CDATA[<p>Useful <b>context</b>.</p>]]></description><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item><item><title>Bad date</title><link>https://example.com/b</link><pubDate>unknown</pubDate></item><item><title>Future</title><link>https://example.com/c</link><pubDate>Thu, 01 Oct 2026 15:00:00 +0000</pubDate></item></channel></rss>`
	values, err := feeds.Parse([]byte(rss), feed, now, 20)
	if err != nil || len(values) != 1 || values[0].URL != "https://example.com/a" || strings.Contains(values[0].Excerpt, "<") {
		t.Fatalf("RSS evidence parsing: %+v %v", values, err)
	}
	atom := `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>Research update</title><link rel="self" href="https://example.com/wrong"/><link rel="alternate" href="https://example.com/research"/><published>2026-10-01T10:00:00Z</published><summary>Research context.</summary></entry></feed>`
	values, err = feeds.Parse([]byte(atom), feed, now, 20)
	if err != nil || len(values) != 1 || values[0].URL != "https://example.com/research" {
		t.Fatalf("Atom parsing: %+v %v", values, err)
	}
	if _, err = feeds.Parse([]byte(`<html><body>Blocked</body></html>`), feed, now, 20); err == nil {
		t.Fatal("an HTML error page was interpreted as a feed")
	}
}

func TestFetchHonorsStatusAndSizeLimits(t *testing.T) {
	for _, scenario := range []string{"http-error", "oversized"} {
		t.Run(scenario, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if scenario == "http-error" {
					w.WriteHeader(403)
				} else {
					w.Write([]byte(strings.Repeat("x", feeds.FeedBodyLimit+1)))
				}
			}))
			defer s.Close()
			_, err := (feeds.Client{HTTP: s.Client()}).Fetch(context.Background(), feeds.Feed{Name: "Test", URL: s.URL}, time.Now())
			if err == nil || scenario == "oversized" && !errors.Is(err, feeds.ErrTooLarge) {
				t.Fatalf("unusable feed accepted or incorrectly classified: %v", err)
			}
		})
	}
}

func TestItemLimitKeepsNewestReportsEvenWhenFeedIsAscending(t *testing.T) {
	rss := `<rss><channel><item><title>Older</title><link>https://example.com/old</link><pubDate>Wed, 30 Sep 2026 10:00:00 +0000</pubDate></item><item><title>Latest</title><link>https://example.com/new</link><pubDate>Thu, 01 Oct 2026 10:00:00 +0000</pubDate></item></channel></rss>`
	values, err := feeds.Parse([]byte(rss), feeds.Feed{Name: "Test"}, time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC), 1)
	if err != nil || len(values) != 1 || values[0].Title != "Latest" {
		t.Fatal("feed limit hid newest evidence")
	}
}

func TestFeedBodySuppliesDetailsInsteadOfDiscardingThemForSummary(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for _, format := range []string{"rss", "atom"} {
		t.Run(format, func(t *testing.T) {
			body := "The test reports a measured result and its limitations. " + strings.Repeat("Useful evidence. ", 300)
			var raw string
			if format == "rss" {
				raw = `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><title>Research</title><link>https://example.com/research</link><description>Short headline summary.</description><content:encoded><![CDATA[<p>` + body + `</p>]]></content:encoded><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`
			} else {
				raw = `<feed><entry><title>Research</title><link href="https://example.com/research"/><summary>Short headline summary.</summary><content>` + body + `</content><published>2026-10-01T11:00:00Z</published></entry></feed>`
			}
			values, err := feeds.Parse([]byte(raw), feeds.Feed{Name: "Fixture"}, now, 1)
			if err != nil || len(values) != 1 || !strings.Contains(values[0].Excerpt, "measured result") || len([]rune(values[0].Excerpt)) <= 1500 || len([]rune(values[0].Excerpt)) > 4000 {
				t.Fatalf("full feed evidence was discarded or unbounded: %+v %v", values, err)
			}
		})
	}
}
