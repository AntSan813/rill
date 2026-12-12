package feeds

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestInFeedArticleCapturesRSSAndAtomWithoutArticleRequests(t *testing.T) {
	body := strings.Repeat("Synthetic grounded article evidence with measured limitations. ", 400)
	for _, format := range []string{"rss-content", "rss-description", "atom-content", "atom-xhtml"} {
		for _, enabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/enabled=%t", format, enabled), func(t *testing.T) {
				summary := "A short publisher summary."
				raw := `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><title>Fictional research</title><link>https://news.example/article</link><description>` + summary + `</description><content:encoded><![CDATA[<p>` + body + `</p><script>DO NOT USE THIS</script>]]></content:encoded><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`
				if format == "rss-description" {
					raw = `<rss><channel><item><title>Fictional research</title><link>https://news.example/article</link><description><![CDATA[<p>` + body + `</p>]]></description><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`
					summary = clean(body, 4000)
				} else if strings.HasPrefix(format, "atom") {
					content := `type="html">&lt;p&gt;` + body + `&lt;/p&gt;`
					if format == "atom-xhtml" {
						content = `type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml"><p>` + body + `</p><script>DO NOT USE THIS</script></div>`
					}
					raw = `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>Fictional research</title><link href="https://news.example/article"/><summary>` + summary + `</summary><content ` + content + `</content><published>2026-10-01T11:00:00Z</published></entry></feed>`
				}
				calls := 0
				client := Client{Now: func() time.Time { return articleFixtureTime }, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.URL.Path != "/rss" {
						t.Fatal("in-feed content made an article request", r.URL)
					}
					return articleResponse(r, raw, "application/xml"), nil
				})}}
				source := permittedSource()
				source.FullerEvidence.Enabled = enabled
				reports, err := client.FetchSource(context.Background(), source, articleFixtureTime)
				if err != nil || len(reports) != 1 {
					t.Fatal("feed parsing failed", reports, err)
				}
				reports = client.EnrichReports(context.Background(), source, reports, nil)
				report := reports[0]
				capture := report.FullerEvidence
				if calls != 1 || report.Excerpt != summary || capture == nil || capture.Status != "in_feed" || !capture.Truncated || len([]rune(capture.Text)) != domain.FullerEvidenceTextLimit || strings.Contains(capture.Text, "DO NOT USE") {
					t.Fatal("feed summary or bounded full article was lost", calls, report)
				}
				if capture.SourceID != source.ID || capture.SourceVersion != source.Version || capture.PolicySHA256 != source.InFeedEvidenceHash() || capture.TextSHA256 != domain.SHA256Bytes([]byte(capture.Text)) {
					t.Fatal("capture lost exact source/hash provenance", capture)
				}
				if _, err := domain.NormalizeArticle(report, articleFixtureTime); err != nil {
					t.Fatal("parser emitted invalid report provenance", err)
				}
			})
		}
	}
}

func TestInFeedArticleThresholdRetainsThinContentExcerpt(t *testing.T) {
	for _, count := range []int{149, 150} {
		body := strings.TrimSpace(strings.Repeat("evidence ", count))
		raw := `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><title>Fictional research</title><link>https://news.example/article</link><description>Publisher summary.</description><content:encoded><![CDATA[<p>` + body + `</p>]]></content:encoded><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`
		client := Client{HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) { return articleResponse(r, raw, "application/xml"), nil })}}
		reports, err := client.FetchSource(context.Background(), permittedSource(), articleFixtureTime)
		if err != nil {
			t.Fatal(err)
		}
		if count == 149 && (reports[0].FullerEvidence != nil || reports[0].Excerpt != body) {
			t.Fatal("thin body changed the existing longer-excerpt behavior", reports)
		}
		if count == 150 && (reports[0].FullerEvidence == nil || reports[0].Excerpt != "Publisher summary." || reports[0].FullerEvidence.Text != body) {
			t.Fatal("substantial feed body did not become captured evidence", reports)
		}
	}
}

func TestFeedPreviewUsesLatestItemsAndUntruncatedWordCounts(t *testing.T) {
	var raw strings.Builder
	raw.WriteString(`<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel>`)
	for i := range PreviewItemLimit + 2 {
		fmt.Fprintf(&raw, `<item><title>Report %d</title><link>https://news.example/article-%d</link><description>Publisher summary %d.</description><content:encoded><![CDATA[<p>%s</p>]]></content:encoded><pubDate>%s</pubDate></item>`, i, i, i, strings.Repeat("evidence ", 3000), articleFixtureTime.Add(time.Duration(i-(PreviewItemLimit+2))*time.Minute).Format(time.RFC1123Z))
	}
	raw.WriteString(`</channel></rss>`)
	calls := 0
	client := Client{MaxItems: 1, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/rss" {
			t.Fatal("preview fetched an article", r.URL)
		}
		return articleResponse(r, raw.String(), "application/xml"), nil
	})}}
	items, err := client.Preview(context.Background(), Feed{Name: "Fixture", URL: "https://news.example/rss"}, articleFixtureTime)
	if err != nil || calls != 1 || len(items) != PreviewItemLimit || items[0].Title != fmt.Sprintf("Report %d", PreviewItemLimit+1) || items[PreviewItemLimit-1].Title != "Report 2" {
		t.Fatal("preview did not select the latest items within its cap", items, calls, err)
	}
	for _, item := range items {
		if item.SummaryWords != 3 || len(strings.Fields(item.Summary)) != 3 || !item.FullArticleInFeed || item.FullArticleWords != 3000 || strings.Contains(item.Summary, "evidence") {
			t.Fatal("preview summary or full word count was replaced/truncated", item)
		}
	}
}

func TestInFeedCaptureChoosesQualifiedBodyBeforeCharacterLength(t *testing.T) {
	summary := strings.TrimSpace(strings.Repeat("extraordinarilylongsummaryword ", 149))
	body := strings.TrimSpace(strings.Repeat("brief ", 150))
	raw := `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><title>Fictional report</title><link>https://news.example/article</link><description>` + summary + `</description><content:encoded><![CDATA[<p>` + body + `</p>]]></content:encoded><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`
	client := Client{HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) { return articleResponse(r, raw, "application/xml"), nil })}}
	reports, err := client.FetchSource(context.Background(), permittedSource(), articleFixtureTime)
	if err != nil || len(reports) != 1 || reports[0].FullerEvidence == nil || reports[0].FullerEvidence.Text != body || reports[0].Excerpt != clean(summary, 4000) {
		t.Fatal("long nonqualifying summary hid substantial content", reports, err)
	}
	preview, err := client.Preview(context.Background(), Feed{Name: "Fixture", URL: "https://news.example/rss"}, articleFixtureTime)
	if err != nil || len(preview) != 1 || !preview[0].FullArticleInFeed || preview[0].FullArticleWords != 150 || preview[0].SummaryWords != 149 {
		t.Fatal("preview disagreed with captured qualifying body", preview, err)
	}
}

func TestInFeedCapturePreservesBodyDerivedLabels(t *testing.T) {
	body := "A fictional benchmark considers training limitations. " + strings.Repeat("Synthetic evidence. ", 100)
	raw := `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><title>Fictional result</title><link>https://news.example/article</link><description>Publisher summary.</description><content:encoded><![CDATA[<p>` + body + `</p>]]></content:encoded><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`
	client := Client{HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) { return articleResponse(r, raw, "application/xml"), nil })}}
	reports, err := client.FetchSource(context.Background(), permittedSource(), articleFixtureTime)
	if err != nil || len(reports) != 1 || !strings.Contains(strings.Join(reports[0].Labels, ","), "Research") || reports[0].Excerpt != "Publisher summary." {
		t.Fatal("splitting body into capture removed established labels", reports, err)
	}
}

func TestGenericFeedExcerptPreservesLegacyMarkupAndXMLDecoding(t *testing.T) {
	body := strings.TrimSpace(strings.Repeat("Synthetic article detail. ", 180))
	longSummary := strings.Repeat("summary ", 700)
	for _, scenario := range []string{"filtered-html", "nested-xhtml", "equal-bounded-length"} {
		t.Run(scenario, func(t *testing.T) {
			summary := "Publisher summary."
			content := `<script>script noise</script><style>style noise</style><p hidden="">hidden noise</p><p>` + body + `</p>`
			want := strings.TrimSpace(string([]rune("script noise style noise hidden noise " + body)[:4000]))
			if scenario == "equal-bounded-length" {
				summary, content = longSummary, strings.Repeat("content ", 900)
				want = strings.TrimSpace(string([]rune(longSummary)[:4000]))
			}
			raw := `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><title>Fictional report</title><link>https://news.example/article</link><description>` + summary + `</description><content:encoded><![CDATA[` + content + `]]></content:encoded><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`
			if scenario == "nested-xhtml" {
				want = summary
				raw = `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>Fictional report</title><link href="https://news.example/article"/><summary>` + summary + `</summary><content type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml">` + content + `</div></content><published>2026-10-01T11:00:00Z</published></entry></feed>`
			}
			reports, err := Parse([]byte(raw), Feed{Name: "Fixture"}, articleFixtureTime, 5)
			if err != nil || len(reports) != 1 || reports[0].Excerpt != want {
				t.Fatal("generic parsing changed the legacy excerpt representation", reports, err)
			}
			client := Client{HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) { return articleResponse(r, raw, "application/xml"), nil })}}
			sourced, err := client.FetchSource(context.Background(), permittedSource(), articleFixtureTime)
			if err != nil || len(sourced) != 1 || sourced[0].FullerEvidence == nil || sourced[0].FullerEvidence.FeedExcerptSHA256 != domain.SHA256Bytes([]byte(want)) {
				t.Fatal("capture did not hash the exact former excerpt", sourced, err)
			}
		})
	}
}
