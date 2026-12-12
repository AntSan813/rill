package feeds

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestArticleCaptureLargePageTruncationAndReuse(t *testing.T) {
	text := articleFixtureText + " " + articleFixtureText
	for _, large := range []bool{false, true} {
		name := "small-page-control"
		if large {
			name = "two-megabyte-page"
		}
		t.Run(name, func(t *testing.T) {
			body := "<article><p>" + text + "</p></article><script>"
			if large {
				body += strings.Repeat("x", (2<<20)-len(body)-len("</script>"))
			}
			body += "</script>"
			var calls atomic.Int32
			client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = io.WriteString(w, body)
			})
			source, report := permittedSource(), feedReport()
			captured := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0]
			evidence := captured.FullerEvidence
			if evidence.Status != "acquired" || evidence.Text != text || evidence.Truncated != large {
				t.Errorf("page capture lost initial content or truncation provenance: status=%q truncated=%v text=%q", evidence.Status, evidence.Truncated, evidence.Text)
			}
			if evidence.Status == "acquired" {
				if err := evidence.Validate(); err != nil {
					t.Error(err)
				}
			}
			reused := client.EnrichReports(context.Background(), source, []domain.Article{report}, map[string]domain.Article{report.URL: captured})[0].FullerEvidence
			if calls.Load() != 1 || reused.Status != "acquired" || reused.Text != text || reused.Truncated != large {
				t.Errorf("unchanged page was fetched again or lost its capture: calls=%d status=%q truncated=%v", calls.Load(), reused.Status, reused.Truncated)
			}
		})
	}
}

func TestArticleCaptureLegacyCharsetDecoding(t *testing.T) {
	text := "Café François described a naïve façade in the report. " + articleFixtureText + " " + articleFixtureText
	for _, fixture := range []struct {
		name, contentType, head string
		latin1                  bool
	}{
		{name: "utf8-control", contentType: "text/html; charset=utf-8"},
		{name: "content-type-iso-8859-1", contentType: "text/html; charset=iso-8859-1", latin1: true},
		{name: "meta-iso-8859-1", contentType: "text/html", head: `<meta charset="iso-8859-1">`, latin1: true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			body := []byte("<html><head>" + fixture.head + "</head><body><article>" + text + "</article></body></html>")
			if fixture.latin1 {
				body = make([]byte, 0, len(body))
				for _, character := range "<html><head>" + fixture.head + "</head><body><article>" + text + "</article></body></html>" {
					body = append(body, byte(character))
				}
			}
			client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", fixture.contentType)
				_, _ = w.Write(body)
			})
			evidence := client.EnrichReports(context.Background(), permittedSource(), []domain.Article{feedReport()}, nil)[0].FullerEvidence
			if evidence.Status != "acquired" || evidence.Text != text || strings.ContainsRune(evidence.Text, '\uFFFD') {
				t.Fatalf("article charset was not decoded: status=%q failure=%q text=%q", evidence.Status, evidence.FailureCode, evidence.Text)
			}
			if err := evidence.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestArticleCaptureJSONLDFallback(t *testing.T) {
	bodyText := "Structured article evidence. " + articleFixtureText + " " + articleFixtureText
	longMain := "Main article evidence. " + articleFixtureText + " " + articleFixtureText
	articleJSON := func(articleType, text string) string {
		value, err := json.Marshal(map[string]any{"@context": "https://schema.org", "@type": articleType, "articleBody": text})
		if err != nil {
			t.Fatal(err)
		}
		return string(value)
	}
	for _, fixture := range []struct {
		name, main, structured, wantText, wantExtractor string
		wantAcquired                                    bool
		wantFailure                                     string
	}{
		{name: "empty-main-news-article", structured: articleJSON("NewsArticle", bodyText), wantText: bodyText, wantExtractor: "html-jsonld-v1", wantAcquired: true},
		{name: "short-main-article", main: "<main>Short publisher teaser.</main>", structured: articleJSON("Article", bodyText), wantText: bodyText, wantExtractor: "html-jsonld-v1", wantAcquired: true},
		{name: "webpage-main-entity", structured: `{"@type":"WebPage","mainEntity":` + articleJSON("NewsArticle", bodyText) + `}`, wantText: bodyText, wantExtractor: "html-jsonld-v1", wantAcquired: true},
		{name: "graph-article", structured: `{"@graph":[` + articleJSON("NewsArticle", bodyText) + `]}`, wantText: bodyText, wantExtractor: "html-jsonld-v1", wantAcquired: true},
		{name: "nested-product-control", structured: `{"@type":"WebPage","mainEntity":` + articleJSON("Product", bodyText) + `}`},
		{name: "long-main-control", main: "<article>" + longMain + "</article>", structured: articleJSON("NewsArticle", bodyText), wantText: longMain, wantExtractor: "html-main-v1", wantAcquired: true},
		{name: "explicit-paywall-control", wantFailure: "permanent_paywall", structured: strings.TrimSuffix(articleJSON("NewsArticle", bodyText), "}") + `,"isAccessibleForFree":false}`},
		{name: "unrelated-schema-control", structured: articleJSON("Product", bodyText)},
		{name: "malformed-json-control", structured: `{"@type":"NewsArticle","articleBody":`},
		{name: "empty-body-control", structured: articleJSON("NewsArticle", "")},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = io.WriteString(w, `<html><head><script type="application/ld+json">`+fixture.structured+`</script></head><body>`+fixture.main+`</body></html>`)
			})
			evidence := client.EnrichReports(context.Background(), permittedSource(), []domain.Article{feedReport()}, nil)[0].FullerEvidence
			if fixture.wantAcquired {
				if evidence.Status != "acquired" || evidence.Text != fixture.wantText || evidence.Extractor != fixture.wantExtractor {
					t.Fatalf("wrong main/structured-data extraction: status=%q failure=%q extractor=%q text=%q", evidence.Status, evidence.FailureCode, evidence.Extractor, evidence.Text)
				}
				if err := evidence.Validate(); err != nil {
					t.Fatal(err)
				}
			} else if evidence.Status != "extraction_failed" || evidence.Text != "" || fixture.wantFailure != "" && evidence.FailureCode != fixture.wantFailure {
				t.Fatalf("unusable structured data became article evidence or lost its refusal: status=%q text=%q failure=%q", evidence.Status, evidence.Text, evidence.FailureCode)
			}
		})
	}
}

func TestArticleCaptureAllowedSiteSubdomains(t *testing.T) {
	for _, host := range []string{"thehill.com", "www.thehill.com", "api.thehill.com", "thehill.com.evil.test"} {
		t.Run(host, func(t *testing.T) {
			var calls atomic.Int32
			client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
			})
			source, report := permittedSource(), feedReport()
			source.FullerEvidence.AllowedHosts = []string{"thehill.com"}
			report.URL = "https://" + host + "/article"
			evidence := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0].FullerEvidence
			if host == "thehill.com.evil.test" {
				if calls.Load() != 0 || evidence.Status != "not_permitted" || evidence.FailureCode != "permanent_article_url_not_allowed" {
					t.Fatalf("lookalike site was permitted: calls=%d status=%q failure=%q", calls.Load(), evidence.Status, evidence.FailureCode)
				}
			} else if calls.Load() != 1 || evidence.Status != "acquired" || evidence.Text != articleFixtureText {
				t.Fatalf("allowed site subdomain was blocked: calls=%d status=%q failure=%q", calls.Load(), evidence.Status, evidence.FailureCode)
			}
		})
	}
}
