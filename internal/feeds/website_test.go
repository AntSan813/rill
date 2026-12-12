package feeds

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func syntheticCards(count int, prefix, wrapper string) (string, []string) {
	var doc strings.Builder
	var links []string
	for index := range count {
		path := fmt.Sprintf("/%s/story-%02d", prefix, index)
		doc.WriteString(fmt.Sprintf(wrapper, `<a href="`+path+`"><span>Fictional story number `+fmt.Sprint(index)+`</span></a>`))
		links = append(links, "https://website.example"+path)
	}
	return doc.String(), links
}

func TestListingLinksSyntheticStructures(t *testing.T) {
	listing, _ := url.Parse("https://website.example/listing")
	news, newsLinks := syntheticCards(20, "news", `<div class="module__card"><div class="module__title">%s</div></div>`)
	research, researchLinks := syntheticCards(24, "research", `<div class="module__engineering"><div class="module__heading">%s</div></div>`)
	plain, plainLinks := syntheticCards(10, "blog", `<div class="card"><div class="title">%s</div></div>`)
	repositories, repoLinks := syntheticCards(12, "owner", `<article class="Box-row"><h2 class="h3">%s</h2><a href="/sponsors/someone">Sponsor this maintainer</a><a href="/owner/stars">123</a><a href="/contributor/avatar"><img alt="Avatar"></a></article>`)
	for index := range repoLinks {
		oldPath := fmt.Sprintf("/owner/story-%02d", index)
		newPath := fmt.Sprintf("/owner-%02d/repository-%02d", index, index)
		repositories = strings.ReplaceAll(repositories, oldPath, newPath)
		repoLinks[index] = "https://website.example" + newPath
	}
	mega, _ := syntheticCards(WebsiteLinkLimit+1, "menu", `<div><a>unused</a>%s</div>`)
	for _, fixture := range []struct {
		name, body, pattern, derived string
		want                         []string
	}{
		{"css-news", news, "", "/news/*", newsLinks},
		{"css-engineering", research, "", "/research/*", researchLinks},
		{"plain-blog", plain, "", "/blog/*", plainLinks},
		{"repository", `<header>` + mega + `</header>` + repositories, "", "/*/*", repoLinks},
		{"repository-pattern", repositories, "/*/*", "/*/*", repoLinks},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			links, derived, err := ListingLinks([]byte(fixture.body), listing, fixture.pattern)
			var actual []string
			for _, link := range links {
				actual = append(actual, link.URL)
				if !strings.HasPrefix(link.Title, "Fictional story number") {
					t.Fatal("lost anchor title", link)
				}
			}
			if err != nil || derived != fixture.derived || !reflect.DeepEqual(actual, fixture.want) {
				t.Fatalf("links=%v pattern=%q err=%v", actual, derived, err)
			}
		})
	}
	if _, _, err := ListingLinks([]byte(`<div id="root"></div><script>render()</script>`), listing, ""); !errors.Is(err, ErrNoItemsFound) {
		t.Fatal("JS-only shell offered items", err)
	}
}

func TestListingLinksDropsUnsafeNoiseAndDeduplicates(t *testing.T) {
	listing, _ := url.Parse("https://website.example/news/")
	cards, want := syntheticCards(WebsiteMinimumLinks, "news", `<div class="card"><h2>%s</h2></div>`)
	noise := []string{
		"https://elsewhere.example/news/foreign", "http://10.0.0.1/news/private", "http://user:pw@website.example/news/private", "javascript:alert(1)", "/only-one-segment", "/news/", "/news/query?x=1", "/news/query?",
	}
	for _, href := range noise {
		cards += `<div class="card"><h2><a href="` + href + `">Unsafe or irrelevant link</a></h2></div>`
	}
	cards += `<div class="card"><h2><a href="/news/story-00#duplicate">Duplicate story</a></h2></div>`
	for _, tag := range []string{"header", "nav", "aside", "footer", "form"} {
		cards += `<` + tag + `>` + strings.Repeat(`<div class="card"><h2><a href="/news/hidden">Hidden navigation story</a></h2></div>`, WebsiteMinimumLinks) + `</` + tag + `>`
	}
	links, pattern, err := ListingLinks([]byte(cards), listing, "")
	var actual []string
	for _, link := range links {
		actual = append(actual, link.URL)
	}
	if err != nil || !reflect.DeepEqual(actual, want) || pattern != "/news/*" {
		t.Fatal(actual, pattern, err)
	}
}

func TestListingLinksBoundsAndFirstGroupTie(t *testing.T) {
	listing, _ := url.Parse("https://website.example/listing")
	cards, _ := syntheticCards(WebsiteLinkLimit+1, "news", `<div><h2>%s</h2></div>`)
	links, _, err := ListingLinks([]byte(cards), listing, "")
	if err != nil || len(links) != WebsiteLinkLimit {
		t.Fatal("link cap", len(links), err)
	}
	first, _ := syntheticCards(WebsiteMinimumLinks, "first", `<div class="first"><h2>%s</h2></div>`)
	second, _ := syntheticCards(WebsiteMinimumLinks, "second", `<div class="second"><h2>%s</h2></div>`)
	links, pattern, err := ListingLinks([]byte(first+second), listing, "")
	if err != nil || pattern != "/first/*" || len(links) != WebsiteMinimumLinks {
		t.Fatal("DOM tie order", pattern, links, err)
	}
	noise := strings.Repeat(`<a href="/irrelevant">Noise anchor</a>`, 2*WebsiteAnchorLimit)
	if _, _, err := ListingLinks([]byte(noise+first), listing, ""); !errors.Is(err, ErrNoItemsFound) {
		t.Fatal("anchor cap read beyond the limit", err)
	}
	if _, _, err := ListingLinks([]byte(`<header>`+noise+`</header>`+first), listing, ""); !errors.Is(err, ErrNoItemsFound) {
		t.Fatal("anchor cap ignored excluded anchors", err)
	}
	if _, _, err := ListingLinks([]byte(strings.Repeat(" ", WebsiteListingBodyLimit)+first), listing, ""); !errors.Is(err, ErrNoItemsFound) {
		t.Fatal("body cap read beyond the limit", err)
	}
	if _, _, err := ListingLinks([]byte(first), listing, "/bad/**"); err == nil {
		t.Fatal("invalid pattern accepted")
	}
}

func TestPageMetadataPrecedenceAndDates(t *testing.T) {
	all := `<title>HTML title</title><meta property="og:title" content="Open graph title"><meta property="og:description" content="Open graph description"><meta name="description" content="HTML description"><meta property="og:site_name" content="Fictional publisher"><meta property="article:published_time" content="2026-10-20T14:00:00Z"><script type="application/ld+json">{"@type":"NewsArticle","headline":"Structured headline","description":"Structured description","datePublished":"2026-10-21"}</script>`
	value := PageMetadata([]byte(all), "Anchor title")
	if value.Title != "Structured headline" || value.Description != "Structured description" || value.SiteName != "Fictional publisher" || !value.PublishedAt.Equal(time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(value)
	}
	for _, fixture := range []struct{ body, hint, title, description string }{
		{`<title>HTML title</title><meta property="og:title" content="OG title"><meta name="description" content="HTML description">`, "Anchor title", "OG title", "HTML description"},
		{`<title>HTML title</title>`, "Anchor title", "Anchor title", ""},
		{`<title>HTML title</title>`, "", "HTML title", ""},
		{`<meta property="og:title" content="&lt;b&gt;Clean&lt;/b&gt; title">`, "", "Clean title", ""},
	} {
		value := PageMetadata([]byte(fixture.body), fixture.hint)
		if value.Title != fixture.title || value.Description != fixture.description {
			t.Fatal(value, fixture)
		}
	}
	for _, fixture := range []struct {
		raw  string
		want time.Time
	}{
		{"2026-10-21T13:14:15Z", time.Date(2026, 10, 21, 13, 14, 15, 0, time.UTC)},
		{"2026-10-21T13:14:15", time.Date(2026, 10, 21, 13, 14, 15, 0, time.UTC)},
		{"2026-10-21", time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)},
		{"", time.Time{}},
		{"2999-01-01", time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		value := PageMetadata([]byte(`<meta property="article:published_time" content="` + fixture.raw + `">`))
		if !value.PublishedAt.Equal(fixture.want) {
			t.Fatal(fixture.raw, value.PublishedAt, fixture.want)
		}
	}
	value = PageMetadata([]byte(`<title>` + strings.Repeat("a", WebsiteTitleLimit+1) + `</title><meta name="description" content="` + strings.Repeat("b", WebsiteDescriptionLimit+1) + `">`))
	if len([]rune(value.Title)) != WebsiteTitleLimit || len([]rune(value.Description)) != WebsiteDescriptionLimit {
		t.Fatal("metadata text limits", value)
	}
}

func TestWebsitePageNetworkRulesAndPreviewBudget(t *testing.T) {
	calls := map[string]int{}
	client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		calls[request.URL.Host+request.URL.Path]++
		if request.URL.Path == "/robots.txt" {
			return articleResponse(request, "", "text/plain"), nil
		}
		if request.Header.Get("Accept") != "text/html, application/xhtml+xml" {
			t.Error("HTML Accept missing")
		}
		response := articleResponse(request, `<meta property="og:title" content="Fictional story">`, "text/html")
		switch request.URL.Path {
		case "/redirect":
			response.StatusCode = http.StatusFound
			response.Header.Set("Location", "https://elsewhere.example/stories/foreign")
		case "/wrong-type":
			response.Header.Set("Content-Type", "application/json")
		case "/too-large":
			response.Body = io.NopCloser(strings.NewReader(strings.Repeat("a", WebsitePageBodyLimit+1)))
		case "/retry":
			response.StatusCode = http.StatusTooManyRequests
			response.Header.Set("Retry-After", "600")
		}
		return response, nil
	})}}
	client.Robots = &Robots{HTTP: client.HTTP}
	for _, fixture := range []struct {
		path string
		want error
	}{
		{"/redirect", ErrRedirectNotAllowed}, {"/wrong-type", ErrNotHTML}, {"/too-large", ErrTooLarge},
	} {
		_, err := client.ReadWebsitePage(context.Background(), "https://website.example"+fixture.path, "https://website.example/listing")
		if !errors.Is(err, fixture.want) {
			t.Fatal(fixture.path, err)
		}
	}
	if calls["elsewhere.example/stories/foreign"] != 0 {
		t.Fatal("followed off-site redirect")
	}
	value, err := client.ReadWebsitePage(context.Background(), "https://website.example/retry", "https://website.example/listing")
	if err == nil || err.Error() != "http_429" || value.RetryAfter.IsZero() {
		t.Fatal(value, err)
	}
	ctx := client.WithWebsitePreviewBudget(context.Background())
	for range WebsitePagesPerPoll {
		if _, err := client.ReadWebsitePage(ctx, "https://budget.example/stories/one", "https://budget.example/listing"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := client.ReadWebsitePage(ctx, "https://budget.example/stories/one", "https://budget.example/listing"); !errors.Is(err, errArticleRefreshLimit) {
		t.Fatal("preview exceeded shared request budget", err)
	}
}

func TestWebsiteFullArticleUsesExistingCaptureAndIgnoresRobots(t *testing.T) {
	calls := 0
	client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/robots.txt" {
			t.Fatal("article capture consulted robots")
		}
		calls++
		return articleResponse(request, `<article>`+articleFixtureText+`</article>`, "text/html"), nil
	})}}
	source, report := permittedSource(), feedReport()
	source.Kind = "website"
	request := ArticleCaptureRequest{Source: source, Report: report}
	if !request.NeedsCapture(articleFixtureTime) {
		t.Fatal("Website capture rejected")
	}
	got := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0]
	if calls != 1 || got.FullerEvidence.Status != "acquired" {
		t.Fatal("Website capture failed", got.FullerEvidence)
	}
	source.Access = "paid"
	if (ArticleCaptureRequest{Source: source, Report: report}).NeedsCapture(articleFixtureTime) {
		t.Fatal("paid Website capture accepted")
	}
}

func TestWebsitePageDecodesHTTPCharsetOnce(t *testing.T) {
	client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/robots.txt" {
			return articleResponse(request, "", "text/plain"), nil
		}
		return articleResponse(request, "<meta charset=windows-1252><meta property=og:title content=\"Caf\xe9 newsroom\">", "text/html; charset=windows-1252"), nil
	})}}
	client.Robots = &Robots{HTTP: client.HTTP}
	page, err := client.ReadWebsitePage(context.Background(), "https://charset.example/news/story", "https://charset.example/news")
	if err != nil || page.Metadata.Title != "Café newsroom" {
		t.Fatal("metadata reinterpreted decoded UTF-8", page.Metadata, err)
	}
	value := PageMetadata([]byte("<meta charset=windows-1252><title>Caf\xe9 newsroom</title>"))
	if value.Title != "Café newsroom" {
		t.Fatal("pure metadata parser did not decode charset", value)
	}
}

func TestWebsitePollChargesRedirectsAndSharedRefreshBudget(t *testing.T) {
	items := 0
	client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/robots.txt" {
			return articleResponse(request, "", "text/plain"), nil
		}
		items++
		response := articleResponse(request, "<title>Fictional item</title>", "text/html")
		if request.URL.Path == "/stories/redirect" {
			response.StatusCode = http.StatusFound
			response.Header.Set("Location", "/stories/target")
		}
		return response, nil
	})}}
	client.Robots = &Robots{HTTP: client.HTTP}
	refresh := WithFullerEvidenceBudget(context.Background(), FullerEvidenceLimits{HostInterval: time.Nanosecond, MaxRequests: WebsitePagesPerPoll + 2}) // One robots fetch plus four metadata requests.
	poll := client.WithWebsitePollBudget(refresh)
	if _, err := client.ReadWebsitePage(poll, "https://poll.example/stories/redirect", "https://poll.example/listing"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ReadWebsitePage(poll, "https://poll.example/stories/third", "https://poll.example/listing"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ReadWebsitePage(poll, "https://poll.example/stories/fourth", "https://poll.example/listing"); !errors.Is(err, errArticleRefreshLimit) {
		t.Fatal("redirects escaped the per-poll cap", err)
	}
	if items != WebsitePagesPerPoll {
		t.Fatal("poll exceeded actual HTTP request cap", items)
	}
	nextPoll := client.WithWebsitePollBudget(refresh)
	if _, err := client.ReadWebsitePage(nextPoll, "https://poll.example/stories/fourth", "https://poll.example/listing"); err != nil {
		t.Fatal("unused global capacity was lost", err)
	}
	if _, err := client.ReadWebsitePage(nextPoll, "https://poll.example/stories/fifth", "https://poll.example/listing"); !errors.Is(err, errArticleRefreshLimit) {
		t.Fatal("Website requests did not consume the shared refresh budget", err)
	}
	if items != WebsitePagesPerPoll+1 {
		t.Fatal("refresh exceeded actual HTTP request cap", items)
	}
}

func TestWebsitePageRedirectChainCannotStarveLaterPolls(t *testing.T) {
	items := 0
	client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/robots.txt" {
			return articleResponse(request, "", "text/plain"), nil
		}
		items++
		response := articleResponse(request, "", "text/html")
		response.StatusCode = http.StatusFound
		response.Header.Set("Location", request.URL.Path+"/next")
		return response, nil
	})}}
	client.Robots = &Robots{HTTP: client.HTTP}
	ctx := client.WithWebsitePollBudget(context.Background())
	_, err := client.ReadWebsitePage(ctx, "https://chain.example/stories/first", "https://chain.example/listing")
	if !errors.Is(err, ErrTooManyRedirects) || items != WebsitePagesPerPoll {
		t.Fatal("long redirect chain stayed pending or exceeded cap", items, err)
	}
}
