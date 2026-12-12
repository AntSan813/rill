package feeds

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
)

func TestFeedLinksFiltersAndBoundsAlternates(t *testing.T) {
	base, _ := url.Parse("https://publisher.example/news/")
	doc := `<html><head>
	<link rel="alternate" type="application/rss+xml" href="http://127.0.0.1/feed">
	<link rel="alternate" type="application/rss+xml" href="http://10.0.0.1/feed">
	<link rel="alternate" type="application/rss+xml" href="https://user:pw@publisher.example/feed">
	<link rel="alternate" type="application/rss+xml" href="https://publisher.example:8080/feed">
	<link rel="alternate" type="application/rss+xml" href="javascript:alert(1)">
	<link rel="alternate" type="application/rss+xml" href="http://[malformed">
	<link rel="alternate" type="application/feed+json" href="/feed.json">
	<link rel="stylesheet" type="application/rss+xml" href="/not-alternate">
	<link rel="alternate" type="application/rss+xml">
	<link REL="alternate other" TYPE="Application/RSS+XML; charset=utf-8" href="rss.xml#latest">
	<link rel="alternate" type="application/rss+xml" href="rss.xml">
	<link rel="alternate" type="application/atom+xml" href="/atom.xml?a=1&amp;b=2">
	<link rel="ALTERNATE" type="application/rss+xml" href="//feeds.example/news">
	</head></html>`
	want := []string{"https://publisher.example/news/rss.xml", "https://publisher.example/atom.xml?a=1&b=2", "https://feeds.example/news"}
	for i := range DiscoveryFeedLimit + 1 {
		address := fmt.Sprintf("https://publisher.example/extra-%d", i)
		doc += `<link rel="alternate" type="application/rss+xml" href="` + address + `">`
		want = append(want, address)
	}
	want = want[:DiscoveryFeedLimit]
	if got := FeedLinks(Document{Body: []byte(doc), URL: base}); !reflect.DeepEqual(got, want) {
		t.Fatalf("feed links=%v, want %v", got, want)
	}
}

func TestFeedLinksStopsAtPageByteLimit(t *testing.T) {
	base, _ := url.Parse("https://publisher.example/")
	doc := `<link rel="alternate" type="application/rss+xml" href="/first">` + strings.Repeat(" ", DiscoveryPageLimit) + `<link rel="alternate" type="application/rss+xml" href="/too-late">`
	if got := FeedLinks(Document{Body: []byte(doc), URL: base}); !reflect.DeepEqual(got, []string{"https://publisher.example/first"}) {
		t.Fatalf("feed discovery exceeded page byte bound: %v", got)
	}
	if got := FeedLinks(Document{Body: []byte(doc)}); len(got) != 0 {
		t.Fatalf("feed discovery accepted missing base: %v", got)
	}
}

func TestParsePreviewCleansSuggestedNameAndPreservesDates(t *testing.T) {
	doc := `<rss><channel><title><![CDATA[ <b>Fictional publisher</b> &amp; Research ]]></title><item><title>Report</title><link>https://publisher.example/report</link><description>Original report summary.</description><pubDate>Wed, 21 Oct 2026 10:00:00 +0000</pubDate></item></channel></rss>`
	name, items, err := ParsePreview([]byte(doc), Feed{}, articleFixtureTime.AddDate(0, 0, 25))
	if err != nil || name != "Fictional publisher & Research" || len(items) != 1 || items[0].PublishedAt.Format("2006-01-02T15:04:05Z") != "2026-10-21T10:00:00Z" {
		t.Fatalf("preview name=%q items=%+v err=%v", name, items, err)
	}
	name, _, err = ParsePreview([]byte(`<rss><channel><title>`+strings.Repeat("é", domain.SourceNameLimit)+`</title></channel></rss>`), Feed{}, articleFixtureTime)
	if err != nil || name != strings.Repeat("é", domain.SourceNameLimit/utf8.RuneLen('é')) {
		t.Fatalf("suggested source name exceeded byte limit: %q err=%v", name, err)
	}
}
