package store_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

func TestInFeedFilteredMarkupMigrationPreservesExactFormerExcerpt(t *testing.T) {
	articleText := strings.TrimSpace(strings.Repeat("Synthetic article explains fictional training limits. ", 180))
	noise := "script fixture noise style fixture noise hidden fixture noise "
	legacyExcerpt := strings.TrimSpace(string([]rune(noise + articleText)[:4000]))
	longSummary := strings.TrimSpace(strings.Repeat("extraordinarilylongsummaryword ", 149))
	for _, scenario := range []string{"same-filtered-html", "changed-body", "changed-ignored-short-summary", "changed-dominant-summary", "nested-xhtml", "nested-xhtml-no-summary"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			db := database(t)
			source, conn := fullerConnector(t, db, "alice", "markup-migration")
			before := article("https://example.com/markup-migration", "Atlas releases an open language model for developers")
			before.Excerpt = legacyExcerpt
			summary, body := "Publisher summary.", articleText
			wantDevelopment := false
			switch scenario {
			case "changed-body":
				body = "Corrected evaluation limit. " + body
				wantDevelopment = true
			case "changed-ignored-short-summary":
				summary = "A changed short publisher summary."
			case "changed-dominant-summary":
				before.Excerpt = strings.TrimSpace(string([]rune(longSummary)[:4000]))
				summary, body = "A correction. "+longSummary, strings.TrimSpace(strings.Repeat("brief ", 150))
				wantDevelopment = true
			case "nested-xhtml":
				before.Excerpt = summary
			case "nested-xhtml-no-summary":
				summary, before.Excerpt = "", ""
			}
			if _, err := db.ImportSource(ctx, source, []domain.Connection{conn}, []domain.Article{before}, 0, now); err != nil {
				t.Fatal(err)
			}
			stories, err := db.Stories(ctx)
			if err != nil || len(stories) != 1 {
				t.Fatal("fixture requires one classified story", stories, err)
			}
			original := stories[0]
			clock := now.Add(time.Minute)
			calls := 0
			client := feeds.Client{Now: func() time.Time { return clock }, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.String() != source.URL {
					t.Fatal("in-feed migration made an article request", r.URL)
				}
				markup := `<script>script fixture noise</script><style>style fixture noise</style><p hidden="">hidden fixture noise</p><p>` + body + `</p>`
				raw := `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><title>` + before.Title + `</title><link>` + before.URL + `</link><description>` + summary + `</description><content:encoded><![CDATA[` + markup + `]]></content:encoded><pubDate>` + before.PublishedAt.Format(time.RFC1123Z) + `</pubDate></item></channel></rss>`
				if strings.HasPrefix(scenario, "nested-xhtml") {
					raw = `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>` + before.Title + `</title><link href="` + before.URL + `"/><summary>` + summary + `</summary><content type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml">` + markup + `</div></content><published>` + before.PublishedAt.Format(time.RFC3339) + `</published></entry></feed>`
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/xml"}}, Body: io.NopCloser(strings.NewReader(raw)), Request: r}, nil
			})}}
			enricher := acquisition.Enricher{Client: client, EvidenceCache: db}
			reports, err := fetchEnrichedRSS(ctx, enricher, source, clock)
			if err != nil || len(reports) != 1 || reports[0].FullerEvidence == nil || strings.Contains(reports[0].FullerEvidence.Text, "fixture noise") {
				t.Fatal("filtered feed capture is missing or contains nonarticle text", reports, err)
			}
			imported, err := db.ImportSource(ctx, source, []domain.Connection{conn}, reports, 0, clock)
			current, _ := db.Story(ctx, original.ID)
			if err != nil || (imported.Developments == 1) != wantDevelopment || current.Development() != original.Development()+imported.Developments || current.LatestPublishedAt != original.LatestPublishedAt {
				t.Fatal("HTML representation change altered development, or real reporting was suppressed", imported, current, err)
			}
			if !wantDevelopment && imported.EvidenceOnly != 1 {
				t.Fatal("unchanged feed must migrate as evidence only", imported)
			}
			capture := *reports[0].FullerEvidence
			clock = now.Add(2 * time.Minute)
			reports, err = fetchEnrichedRSS(ctx, enricher, source, clock)
			if err != nil || domain.JSONHash(capture) != domain.JSONHash(reports[0].FullerEvidence) {
				t.Fatal("unchanged markup poll replaced exact capture metadata", reports, err)
			}
			imported, err = db.ImportSource(ctx, source, []domain.Connection{conn}, reports, 0, clock)
			if err != nil || imported.Unchanged != 1 || calls != 2 {
				t.Fatal("unchanged poll created a revision or article request", imported, calls, err)
			}
			if scenario == "same-filtered-html" {
				summary = "A newly corrected publisher summary."
				clock = now.Add(3 * time.Minute)
				reports, err = fetchEnrichedRSS(ctx, enricher, source, clock)
				if err != nil {
					t.Fatal(err)
				}
				imported, err = db.ImportSource(ctx, source, []domain.Connection{conn}, reports, 0, clock)
				if err != nil || imported.Developments != 1 {
					t.Fatal("established in-feed summary correction was hidden", imported, err)
				}
			}
		})
	}
}

func TestInFeedFormerExcerptHashParticipatesInCaptureReuse(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	source, conn := fullerConnector(t, db, "alice", "legacy-hash-reuse")
	clock := now
	noise := strings.Repeat("initial discarded script text ", 400)
	text := strings.Repeat("Synthetic article detail. ", 180)
	client := feeds.Client{Now: func() time.Time { return clock }, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
		raw := `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><title>Atlas releases an open language model for developers</title><link>https://example.com/legacy-hash-reuse</link><description><![CDATA[<script>` + noise + `</script>Publisher summary.]]></description><content:encoded><![CDATA[<p>` + text + `</p>]]></content:encoded><pubDate>` + now.Add(-time.Hour).Format(time.RFC1123Z) + `</pubDate></item></channel></rss>`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/xml"}}, Body: io.NopCloser(strings.NewReader(raw)), Request: r}, nil
	})}}
	enricher := acquisition.Enricher{Client: client, EvidenceCache: db}
	reports, err := fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || len(reports) != 1 || reports[0].FullerEvidence == nil {
		t.Fatal(reports, err)
	}
	first := *reports[0].FullerEvidence
	if _, err = db.ImportSource(ctx, source, []domain.Connection{conn}, reports, 0, clock); err != nil {
		t.Fatal(err)
	}
	noise = "changed discarded script text " + noise
	clock = now.Add(time.Minute)
	reports, err = fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || reports[0].FullerEvidence.FeedExcerptSHA256 == first.FeedExcerptSHA256 || reports[0].FullerEvidence.ContentSHA256 != first.ContentSHA256 || reports[0].FullerEvidence.TextSHA256 != first.TextSHA256 || reports[0].FullerEvidence.AcquiredAt != clock {
		t.Fatal("unchanged captured body reused obsolete former-excerpt metadata", reports, err)
	}
	imported, err := db.ImportSource(ctx, source, []domain.Connection{conn}, reports, 0, clock)
	if err != nil || imported.EvidenceOnly != 1 || imported.Developments != 0 {
		t.Fatal("discarded markup invented a development", imported, err)
	}
	second := *reports[0].FullerEvidence
	clock = now.Add(2 * time.Minute)
	reports, err = fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || domain.JSONHash(second) != domain.JSONHash(reports[0].FullerEvidence) {
		t.Fatal("unchanged second capture was not reused exactly", reports, err)
	}
}
