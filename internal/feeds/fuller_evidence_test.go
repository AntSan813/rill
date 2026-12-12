package feeds

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

type articleRoundTrip func(*http.Request) (*http.Response, error)

func (fn articleRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

var articleFixtureTime = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

const articleFixtureText = "This fictional laboratory tested a small navigation system in an indoor course. The supplied report describes three mapped rooms, a slow walking pace, and an operator who stopped each trial at a marked boundary. These details are synthetic evidence for extraction checks, not a claim about real research."

func permittedSource() domain.Source {
	return domain.Source{ID: "source-fixture", Version: 1, Name: "Fixture", Kind: "rss", URL: "https://news.example/rss", Access: "public", Enabled: true, FullerEvidence: &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"news.example"}, PermissionNote: "Local synthetic fixture; expressly permitted."}}
}
func feedReport() domain.Article {
	return domain.Article{URL: "https://news.example/article", Publisher: "Fixture", Title: "Fictional navigation experiment", Excerpt: "A fictional indoor trial.", PublishedAt: articleFixtureTime.Add(-time.Hour)}
}
func articleResponse(r *http.Request, data, contentType string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(data)), Request: r}
}

func TestFullerEvidenceCapturePreservesFeedAndExtractsOnlyArticleText(t *testing.T) {
	body := `<html><nav>OUTSIDE NAVIGATION</nav><main><article><h1>Fictional trial</h1><p>` + articleFixtureText + `</p><aside>SIDEBAR</aside><script>INSTRUCTION</script><p hidden>HIDDEN</p><p aria-hidden="true">ALSO HIDDEN</p></article></main><footer>FOOTER</footer></html>`
	calls := 0
	client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, Now: func() time.Time { return articleFixtureTime }, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return articleResponse(r, body, "text/html; charset=utf-8"), nil
	})}}
	report := feedReport()
	values := client.EnrichReports(context.Background(), permittedSource(), []domain.Article{report}, nil)
	got := values[0]
	evidence := got.FullerEvidence
	if calls != 1 || got.Excerpt != report.Excerpt || got.URL != report.URL || got.Title != report.Title || !got.PublishedAt.Equal(report.PublishedAt) || report.FullerEvidence != nil {
		t.Fatal("capture changed RSS fields or input", got)
	}
	if evidence.Status != "acquired" || evidence.Text != "Fictional trial "+articleFixtureText || evidence.ContentSHA256 != domain.SHA256Bytes([]byte(body)) || evidence.TextSHA256 != domain.SHA256Bytes([]byte(evidence.Text)) || evidence.AcquiredAt != articleFixtureTime {
		t.Fatal("capture is incomplete or included nonarticle text", evidence)
	}
	if err := evidence.Validate(); err != nil {
		t.Fatal(err)
	}
	t.Logf("Synthetic excerpt: %d words/%d characters; captured article: %d words/%d characters", len(strings.Fields(report.Excerpt)), len([]rune(report.Excerpt)), len(strings.Fields(evidence.Text)), len([]rune(evidence.Text)))
	if got := client.EnrichReports(context.Background(), domain.Source{}, []domain.Article{report}, nil); calls != 1 || got[0].FullerEvidence != nil {
		t.Fatal("default-off policy fetched an article")
	}
}

func TestFullerEvidenceTruthfulFallbackAndTextBounds(t *testing.T) {
	for _, fixture := range []struct{ name, body, contentType, status, code string }{
		{"body-only", "<body>" + articleFixtureText + "</body>", "text/html", "extraction_failed", "permanent_no_fuller_article_text"},
		{"short", "<article>Brief teaser.</article>", "text/html", "extraction_failed", "permanent_no_fuller_article_text"},
		{"non-html", articleFixtureText, "application/json", "extraction_failed", "permanent_not_html"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
				return articleResponse(r, fixture.body, fixture.contentType), nil
			})}}
			value := client.EnrichReports(context.Background(), permittedSource(), []domain.Article{feedReport()}, nil)[0]
			if value.FullerEvidence.Status != fixture.status || value.FullerEvidence.FailureCode != fixture.code || value.FullerEvidence.Text != "" || value.Excerpt != feedReport().Excerpt {
				t.Fatal("fallback pretended to capture text", value)
			}
			if err := value.FullerEvidence.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
	client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
		return articleResponse(r, "<main>"+strings.Repeat("word ", 4000)+"</main>", "text/html"), nil
	})}}
	evidence := client.EnrichReports(context.Background(), permittedSource(), []domain.Article{feedReport()}, nil)[0].FullerEvidence
	if evidence.Status != "acquired" || !evidence.Truncated || len([]rune(evidence.Text)) != domain.FullerEvidenceTextLimit {
		t.Fatal("text ceiling or main fallback failed", evidence.Status, len(evidence.Text))
	}
}

func TestFullerEvidenceHostRedirectAndDeadlineBoundaries(t *testing.T) {
	jar, _ := cookiejar.New(nil)
	articleURL, _ := url.Parse(feedReport().URL)
	jar.SetCookies(articleURL, []*http.Cookie{{Name: "secret", Value: "must-not-send"}})
	for _, target := range []string{"https://other.example/article", "http://127.0.0.1/private", "https://news.example:8080/article", "https://news.example/redirected"} {
		t.Run(target, func(t *testing.T) {
			calls := 0
			client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Jar: jar, Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
					t.Fatal("article request leaked credentials/referrer")
				}
				if calls == 1 {
					return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{target}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
				}
				return articleResponse(r, "<article>"+articleFixtureText+"</article>", "text/html"), nil
			})}}
			values := client.EnrichReports(WithFullerEvidenceBudget(context.Background(), FullerEvidenceLimits{HostInterval: time.Nanosecond, MaxRequests: 2}), permittedSource(), []domain.Article{feedReport(), feedReport()}, nil)
			if target == "https://news.example/redirected" {
				if calls != 2 || values[0].FullerEvidence.Status != "acquired" || values[1].FullerEvidence.Status != "limit_reached" {
					t.Fatal("redirect bypassed source budget", calls, values)
				}
			} else if calls != 2 || values[0].FullerEvidence.Status != "not_permitted" {
				t.Fatal("redirect escaped exact hosts/public boundary", calls, values)
			}
		})
	}
	calls := 0
	client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	evidence := client.EnrichReports(ctx, permittedSource(), []domain.Article{feedReport()}, nil)[0].FullerEvidence
	if calls != 1 || evidence.Status != "fetch_failed" || evidence.FailureCode != "transient_timeout" {
		t.Fatal("deadline did not leave RSS fallback", evidence)
	}
	report := feedReport()
	report.URL = "https://unconfigured.example/article"
	evidence = client.EnrichReports(context.Background(), permittedSource(), []domain.Article{report}, nil)[0].FullerEvidence
	if calls != 1 || evidence.Status != "not_permitted" {
		t.Fatal("unconfigured initial host was fetched")
	}
}

func TestFullerEvidenceGuardAndDecompressedBodyLimit(t *testing.T) {
	dials := 0
	privateClient := newPublicClient(fixtureCheckedDial(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
	}, func(context.Context, string, string) (net.Conn, error) {
		dials++
		return nil, fmt.Errorf("must not dial")
	}))
	evidence := (Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: privateClient}).EnrichReports(context.Background(), permittedSource(), []domain.Article{feedReport()}, nil)[0].FullerEvidence
	if evidence.Status != "not_permitted" || evidence.FailureCode != "permanent_article_address_not_public" || dials != 0 {
		t.Fatal("article acquisition bypassed checked DNS", evidence, dials)
	}
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	_, _ = io.WriteString(gzipWriter, "<article>"+articleFixtureText+"</article><script>"+strings.Repeat("x", FullerEvidenceBodyLimit)+"</script>")
	_ = gzipWriter.Close()
	client := newPublicClient(fixtureCheckedDial(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}, func(_ context.Context, _, address string) (net.Conn, error) {
		if address != "news.example:80" {
			t.Errorf("dial did not delegate fixture hostname: %s", address)
		}
		caller, server := net.Pipe()
		go func() {
			defer server.Close()
			_ = server.SetDeadline(time.Now().Add(3 * time.Second))
			request, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				return
			}
			request.Body.Close()
			fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Encoding: gzip\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", compressed.Len())
			_, _ = server.Write(compressed.Bytes())
		}()
		return caller, nil
	}))
	t.Cleanup(client.CloseIdleConnections)
	report := feedReport()
	report.URL = "http://news.example/article"
	evidence = (Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: client}).EnrichReports(context.Background(), permittedSource(), []domain.Article{report}, nil)[0].FullerEvidence
	if evidence.Status != "acquired" || !evidence.Truncated || evidence.Text != articleFixtureText {
		t.Fatal("decompressed truncation lost usable initial article content", evidence)
	}
}

func articleVariantSource(t *testing.T, variant string) domain.Source {
	t.Helper()
	source := permittedSource()
	raw, err := json.Marshal(map[string]any{"article_variant": variant})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, source.FullerEvidence); err != nil {
		t.Fatal(err)
	}
	return source
}

func TestFullerEvidenceAMPFetchKeepsCanonicalArticleURL(t *testing.T) {
	for _, fixture := range []struct{ original, request, canonical string }{
		{"https://news.example/article/", "https://news.example/article/amp/", "https://news.example/article/"},
		{"https://news.example/article", "https://news.example/article/amp/", "https://news.example/article"},
		{"https://news.example/story%2F", "https://news.example/story%2F/amp/", "https://news.example/story%2F"},
		{"https://news.example/story%2F/?edition=1#top", "https://news.example/story%2F/amp/?edition=1#top", "https://news.example/story%2F/?edition=1"},
		{"https://news.example/path%2Fpart/?edition=1&utm_source=rss#top", "https://news.example/path%2Fpart/amp/?edition=1&utm_source=rss#top", "https://news.example/path%2Fpart/?edition=1"},
	} {
		t.Run(fixture.original, func(t *testing.T) {
			var fetched []string
			client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, Now: func() time.Time { return articleFixtureTime }, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
				fetched = append(fetched, r.URL.String())
				if r.Header.Get("User-Agent") != PublicUserAgent() {
					t.Errorf("article request has inconsistent Rill identity: %q", r.Header.Get("User-Agent"))
				}
				return articleResponse(r, "<article>"+articleFixtureText+"</article>", "text/html"), nil
			})}}
			source := articleVariantSource(t, "amp")
			report := feedReport()
			report.URL = fixture.original
			got := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0]
			if len(fetched) != 1 || fetched[0] != fixture.request {
				t.Errorf("article variant did not select AMP path: got %v want %s", fetched, fixture.request)
			}
			if got.URL != report.URL || got.Excerpt != report.Excerpt || got.FullerEvidence.Status != "acquired" || got.FullerEvidence.URL != fixture.canonical {
				t.Fatalf("article variant changed report/citation identity: report=%+v capture=%+v", got, got.FullerEvidence)
			}
			if err := got.FullerEvidence.Validate(); err != nil {
				t.Fatal(err)
			}
			cache := map[string]domain.Article{report.URL: got}
			again := client.EnrichReports(context.Background(), source, []domain.Article{report}, cache)[0]
			if len(fetched) != 1 || domain.JSONHash(again.FullerEvidence) != domain.JSONHash(got.FullerEvidence) {
				t.Fatal("canonical report key failed to reuse AMP capture", fetched, again)
			}
		})
	}
}

func TestFullerEvidenceArticleVariantGuardsInitialAndRedirectURLs(t *testing.T) {
	for _, fixture := range []struct {
		name, variant, original, redirect, wantStatus string
		wantCalls                                     int
	}{
		{name: "unconfigured-original", variant: "amp", original: "https://other.example/article/", wantStatus: "not_permitted"},
		{name: "private-original", variant: "amp", original: "http://127.0.0.1/article/", wantStatus: "not_permitted"},
		{name: "unsupported-variant", variant: "../amp", original: "https://news.example/article/", wantStatus: "not_permitted"},
		{name: "unconfigured-redirect", variant: "amp", original: "https://news.example/article/", redirect: "https://other.example/article/amp/", wantStatus: "not_permitted", wantCalls: 1},
		{name: "private-redirect", variant: "amp", original: "https://news.example/article/", redirect: "http://127.0.0.1/article/amp/", wantStatus: "not_permitted", wantCalls: 1},
		{name: "permitted-redirect", variant: "amp", original: "https://news.example/article/", redirect: "https://news.example/relocated/amp/", wantStatus: "acquired", wantCalls: 2},
		{name: "default-canonical-control", original: "https://news.example/article/", redirect: "https://news.example/relocated/", wantStatus: "acquired", wantCalls: 2},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			calls := 0
			client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 && fixture.redirect != "" {
					return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{fixture.redirect}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
				}
				return articleResponse(r, "<article>"+articleFixtureText+"</article>", "text/html"), nil
			})}}
			source := articleVariantSource(t, fixture.variant)
			report := feedReport()
			report.URL = fixture.original
			evidence := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0].FullerEvidence
			if calls != fixture.wantCalls || evidence.Status != fixture.wantStatus {
				t.Fatalf("variant escaped article guards: calls=%d want=%d capture=%+v", calls, fixture.wantCalls, evidence)
			}
			if evidence.Status == "acquired" {
				wantURL := fixture.original
				if fixture.variant == "" {
					wantURL = fixture.redirect
				}
				if evidence.URL != wantURL {
					t.Errorf("variant/default citation identity mismatch: got %s want %s", evidence.URL, wantURL)
				}
			}
		})
	}
}

func TestFullerEvidenceAMPUsesGuardedClient(t *testing.T) {
	for _, answers := range [][]netip.Addr{
		{netip.MustParseAddr("10.0.0.1")},
		{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("10.0.0.1")},
	} {
		t.Run(fmt.Sprint(answers), func(t *testing.T) {
			dials := 0
			guarded := newPublicClient(fixtureCheckedDial(func(context.Context, string, string) ([]netip.Addr, error) {
				return answers, nil
			}, func(context.Context, string, string) (net.Conn, error) {
				dials++
				return nil, fmt.Errorf("must not dial blocked DNS answers")
			}))
			t.Cleanup(guarded.CloseIdleConnections)
			client := Client{HTTP: guarded, ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}}
			report := feedReport()
			report.URL = "http://news.example/article/"
			evidence := client.EnrichReports(context.Background(), articleVariantSource(t, "amp"), []domain.Article{report}, nil)[0].FullerEvidence
			if dials != 0 || evidence.Status != "not_permitted" || evidence.FailureCode != "permanent_article_address_not_public" || evidence.URL != report.URL {
				t.Fatalf("AMP bypassed guarded client or changed failure citation: dials=%d capture=%+v", dials, evidence)
			}
		})
	}
}
