package acquisition_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

var discoveryNow = time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)

type discoveryResponse struct {
	body, contentType, location string
	status                      int
}

func discoveryClient(t *testing.T, responses map[string]discoveryResponse) (feeds.Client, *[]string) {
	t.Helper()
	requests := []string{}
	return feeds.Client{HTTP: &http.Client{Transport: richerTransport(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.URL.String())
		response, ok := responses[r.URL.String()]
		if !ok && r.URL.Path == "/robots.txt" {
			response, ok = discoveryResponse{status: http.StatusNotFound, contentType: "text/plain"}, true
		}
		if !ok {
			t.Fatalf("unexpected discovery request: %s", r.URL)
		}
		if r.Header.Get("User-Agent") != feeds.UserAgent || r.Header.Get("Accept-Encoding") != "gzip" {
			t.Fatalf("discovery bypassed normal feed request headers: %v", r.Header)
		}
		status := response.status
		if status == 0 {
			status = http.StatusOK
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{response.contentType}, "Location": []string{response.location}}, Body: io.NopCloser(strings.NewReader(response.body)), Request: r}, nil
	})}}, &requests
}

func discoveryRSS(count int) string {
	var body strings.Builder
	body.WriteString(`<rss><channel><title>Fixture &amp; Research</title>`)
	for i := range count {
		fmt.Fprintf(&body, `<item><title>Report %d</title><link>https://news.example/report-%d</link><description>A fictional report summary.</description><pubDate>%s</pubDate></item>`, i, i, discoveryNow.Add(-time.Duration(i+1)*time.Hour).Format(time.RFC1123Z))
	}
	body.WriteString(`</channel></rss>`)
	return body.String()
}

func TestDiscoverDirectFeeds(t *testing.T) {
	for _, test := range []struct {
		name, body, contentType, sourceName string
		count                               int
	}{
		{"rss", discoveryRSS(feeds.PreviewItemLimit + 2), "application/rss+xml", "Fixture & Research", feeds.PreviewItemLimit},
		{"atom", `<feed xmlns="http://www.w3.org/2005/Atom"><title>Fixture Atom</title><entry><title>Atom report</title><link href="https://news.example/atom-report"/><summary>Fictional Atom report.</summary><published>2026-10-22T10:00:00Z</published></entry></feed>`, "application/atom+xml", "Fixture Atom", 1},
		{"rss-with-html-media-type", discoveryRSS(1), "text/html", "Fixture & Research", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			const address = "https://news.example/feed"
			client, requests := discoveryClient(t, map[string]discoveryResponse{address: {body: test.body, contentType: test.contentType}})
			result, err := acquisition.Discover(context.Background(), client, address, discoveryNow)
			if err != nil || result.Source.Kind != "rss" || result.Source.URL != address || result.Source.Name != test.sourceName || result.Source.ID != "" || len(result.Items) != test.count || len(*requests) != 1 {
				t.Fatalf("direct feed result=%+v requests=%v err=%v", result, *requests, err)
			}
			if len(result.Alternatives) != 0 || result.Items[0].PublishedAt.IsZero() || result.Items[0].SummaryWords == 0 {
				t.Fatalf("direct feed preview lost metadata: %+v", result)
			}
		})
	}
}

func TestDiscoverAlternateFeedsAndFinalPageURL(t *testing.T) {
	const pasted = "https://news.example/start"
	const page = "https://news.example/news/"
	const first = "https://news.example/news/rss.xml"
	const second = "https://news.example/other.atom"
	client, requests := discoveryClient(t, map[string]discoveryResponse{
		pasted: {status: http.StatusMovedPermanently, location: page},
		page: {contentType: "text/html; charset=utf-8", body: `<html><head>
		<link rel="alternate" type="application/rss+xml" href="http://[malformed">
		<link rel="alternate" type="application/rss+xml" href="http://10.0.0.1/private">
		<link rel="alternate" type="application/rss+xml" href="https://user:password@news.example/private">
		<link rel="alternate" type="application/feed+json" href="/json">
		<link rel="alternate" type="application/rss+xml" href="rss.xml">
		<link rel="alternate" type="application/atom+xml" href="/other.atom">
		</head><body>Fictional publisher page</body></html>`},
		first: {contentType: "application/rss+xml", body: discoveryRSS(2)},
	})
	result, err := acquisition.Discover(context.Background(), client, pasted, discoveryNow)
	if err != nil || result.Source.Kind != "rss" || result.Source.URL != first || result.Source.Name != "Fixture & Research" || len(result.Items) != 2 {
		t.Fatalf("alternate feed result=%+v err=%v", result, err)
	}
	wantRequests := []string{pasted, page, first}
	wantAlternatives := []acquisition.Alternative{{Kind: "rss", URL: second}, {Kind: "website", URL: pasted, Title: "Follow the page instead"}}
	if !reflect.DeepEqual(*requests, wantRequests) || !reflect.DeepEqual(result.Alternatives, wantAlternatives) {
		t.Fatalf("requests=%v alternatives=%+v", *requests, result.Alternatives)
	}
}

func TestDiscoverRetainsFinalFeedURL(t *testing.T) {
	const pasted = "https://news.example/subscribe"
	const final = "https://feeds.example/latest.xml?token=fixture"
	client, requests := discoveryClient(t, map[string]discoveryResponse{
		pasted: {status: http.StatusFound, location: final},
		final:  {contentType: "application/rss+xml", body: discoveryRSS(1)},
	})
	result, err := acquisition.Discover(context.Background(), client, pasted, discoveryNow)
	if err != nil || result.Source.URL != final || !reflect.DeepEqual(*requests, []string{pasted, final}) {
		t.Fatalf("redirected feed=%+v requests=%v err=%v", result, *requests, err)
	}
}

func TestDiscoverRespectsHTTPCharset(t *testing.T) {
	publisher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, strings.Repeat(" ", 1024)+`<link rel="alternate" type="application/rss+xml" href="/café/rss">`)
		case "/café/rss":
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = io.WriteString(w, discoveryRSS(1))
		default:
			http.NotFound(w, r)
		}
	}))
	defer publisher.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, publisher.Listener.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	client := feeds.Client{HTTP: &http.Client{Transport: transport}}
	result, err := acquisition.Discover(context.Background(), client, "http://news.example/", discoveryNow)
	if err != nil || result.Source.URL != "http://news.example/caf%C3%A9/rss" || len(result.Items) != 1 {
		t.Fatalf("HTTP charset corrupted discovered feed URL: result=%+v err=%v", result, err)
	}
}

func TestDiscoverWebsiteListingBodyLimit(t *testing.T) {
	listing := websiteListing(feeds.WebsiteMinimumLinks)
	withFeed := `<link rel="alternate" type="application/rss+xml" href="/rss">` + listing
	for _, test := range []struct {
		name, body, contentType, wantKind string
		wantErr                           error
		checkPoll                         bool
	}{
		{
			name: "oversized-listing", body: listing + strings.Repeat(" ", feeds.WebsiteListingBodyLimit+1-len(listing)),
			contentType: "text/html", wantErr: feeds.ErrTooLarge, checkPoll: true,
		},
		{
			name: "listing-at-limit", body: listing + strings.Repeat(" ", feeds.WebsiteListingBodyLimit-len(listing)),
			contentType: "text/html", wantKind: "website", checkPoll: true,
		},
		{
			name: "oversized-page-with-feed", body: withFeed + strings.Repeat(" ", feeds.WebsiteListingBodyLimit+1-len(withFeed)),
			contentType: "text/html", wantKind: "rss",
		},
		{
			name: "rss-retains-larger-limit", body: discoveryRSS(1) + strings.Repeat(" ", feeds.WebsiteListingBodyLimit),
			contentType: "application/rss+xml", wantKind: "rss",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			publisher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/start":
					w.Header().Set("Content-Type", test.contentType)
					_, _ = io.WriteString(w, test.body)
				case "/rss":
					w.Header().Set("Content-Type", "application/rss+xml")
					_, _ = io.WriteString(w, discoveryRSS(1))
				case "/news/post-00", "/news/post-01", "/news/post-02":
					w.Header().Set("Content-Type", "text/html")
					_, _ = io.WriteString(w, websitePage(0, discoveryNow.Add(-time.Hour).Format(time.RFC3339)))
				default:
					http.NotFound(w, r)
				}
			}))
			defer publisher.Close()
			transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var dialer net.Dialer
				return dialer.DialContext(ctx, network, publisher.Listener.Addr().String())
			}}
			defer transport.CloseIdleConnections()
			client := feeds.Client{HTTP: &http.Client{Transport: transport}, Robots: &feeds.Robots{}, ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}}
			const address = "http://discovery-limit.example/start"
			if test.checkPoll {
				connector := acquisition.Website{Client: client, Links: &websiteMemoryLinks{}}
				_, err := connector.Fetch(context.Background(), domain.Source{ID: "listing-limit", Kind: "website", URL: address}, discoveryNow)
				if !errors.Is(err, test.wantErr) {
					t.Fatalf("scheduled Website poll err=%v want=%v", err, test.wantErr)
				}
			}
			result, err := acquisition.Discover(context.Background(), client, address, discoveryNow)
			if !errors.Is(err, test.wantErr) || test.wantErr == nil && result.Source.Kind != test.wantKind {
				t.Fatalf("discovery kind=%q items=%d err=%v wantKind=%q wantErr=%v", result.Source.Kind, len(result.Items), err, test.wantKind, test.wantErr)
			}
		})
	}
}

func TestDiscoverWebsiteGzipWireLimit(t *testing.T) {
	listing := websiteListing(feeds.WebsiteMinimumLinks)
	body := listing + strings.Repeat(" ", feeds.WebsiteListingBodyLimit-len(listing))
	var compressed bytes.Buffer
	appendStream := func(body string, extraBytes int) int {
		t.Helper()
		before := compressed.Len()
		writer := gzip.NewWriter(&compressed)
		writer.Header.Extra = make([]byte, extraBytes)
		if _, err := io.WriteString(writer, body); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return compressed.Len() - before
	}
	appendStream(body, 0)
	// Empty gzip members preserve decoded content. Their extra fields reproduce
	// the review's exact wire overflow without relying on compressor ratios.
	const wireBytes = 2_097_337
	framingBytes := appendStream("", 1) - 1
	for compressed.Len() < wireBytes {
		extraBytes := min(wireBytes-compressed.Len()-framingBytes, 65535)
		if extraBytes < 1 {
			t.Fatal("fixture has insufficient room for an empty gzip member")
		}
		appendStream("", extraBytes)
	}
	if compressed.Len() != wireBytes || len(body) != 2_097_152 {
		t.Fatalf("fixture sizes: wire=%d decoded=%d", compressed.Len(), len(body))
	}
	const address = "https://gzip-limit.example/start"
	responses := map[string]discoveryResponse{address: {contentType: "text/html", body: compressed.String()}}
	for index := range feeds.WebsiteMinimumLinks {
		responses[fmt.Sprintf("https://gzip-limit.example/news/post-%02d", index)] = discoveryResponse{
			contentType: "text/html", body: websitePage(index, discoveryNow.Add(-time.Hour).Format(time.RFC3339)),
		}
	}
	client, _ := discoveryClient(t, responses)
	client.Robots = &feeds.Robots{}
	client.ArticleLimits.HostInterval = time.Nanosecond
	document, err := client.ReadDocument(context.Background(), address)
	if err != nil || len(document.Body) != len(body) || document.WireBytes != wireBytes {
		t.Fatalf("valid gzip fixture: wire=%d decoded=%d err=%v", document.WireBytes, len(document.Body), err)
	}
	connector := acquisition.Website{Client: client, Links: &websiteMemoryLinks{}}
	if _, err := connector.Fetch(context.Background(), domain.Source{ID: "gzip-limit", Kind: "website", URL: address}, discoveryNow); !errors.Is(err, feeds.ErrTooLarge) {
		t.Fatalf("scheduled poll accepted oversized wire body: %v", err)
	}
	result, err := acquisition.Discover(context.Background(), client, address, discoveryNow)
	if !errors.Is(err, feeds.ErrTooLarge) {
		t.Fatalf("Find accepted oversized wire body: kind=%q items=%d err=%v", result.Source.Kind, len(result.Items), err)
	}
}

func TestDiscoverTriesNextFeedWhenFirstIsNotAFeed(t *testing.T) {
	const page = "https://news.example/"
	client, requests := discoveryClient(t, map[string]discoveryResponse{
		page:                           {contentType: "text/html", body: `<link rel="alternate" type="application/rss+xml" href="/broken"><link rel="alternate" type="application/atom+xml" href="/working">`},
		"https://news.example/broken":  {contentType: "text/html", body: `<html>Not a feed</html>`},
		"https://news.example/working": {contentType: "application/rss+xml", body: discoveryRSS(1)},
	})
	result, err := acquisition.Discover(context.Background(), client, page, discoveryNow)
	if err != nil || result.Source.URL != "https://news.example/working" || len(*requests) != 3 || result.Alternatives[0].URL != "https://news.example/broken" {
		t.Fatalf("feed fallback=%+v requests=%v err=%v", result, *requests, err)
	}
}

func TestDiscoverWithoutUsableListing(t *testing.T) {
	for _, contentType := range []string{"text/html", "application/xhtml+xml", "application/json"} {
		t.Run(contentType, func(t *testing.T) {
			const address = "https://news.example/news"
			client, _ := discoveryClient(t, map[string]discoveryResponse{address: {body: `<html><head><title>No feed</title></head></html>`, contentType: contentType}})
			_, err := acquisition.Discover(context.Background(), client, address, discoveryNow)
			want := feeds.ErrNoItemsFound
			if contentType == "application/json" {
				want = feeds.ErrNotHTML
			}
			if !errors.Is(err, want) {
				t.Fatalf("missing listing err=%v want=%v", err, want)
			}
		})
	}
}

func TestDiscoverSniffsGzipWithoutContentEncoding(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, _ = io.WriteString(writer, discoveryRSS(1))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	const address = "https://news.example/gzip"
	client, _ := discoveryClient(t, map[string]discoveryResponse{address: {body: compressed.String(), contentType: "application/octet-stream"}})
	result, err := acquisition.Discover(context.Background(), client, address, discoveryNow)
	if err != nil || len(result.Items) != 1 || result.Source.Kind != "rss" {
		t.Fatalf("gzip discovery=%+v err=%v", result, err)
	}
}

func TestDiscoverRejectsUnsafeAddressesBeforeRequest(t *testing.T) {
	client, requests := discoveryClient(t, nil)
	for _, test := range []struct {
		address string
		want    error
	}{
		{"http://127.0.0.1/", acquisitionurl.ErrNotPublic},
		{"http://10.0.0.1/", acquisitionurl.ErrNotPublic},
		{"http://user:pw@news.example/", acquisitionurl.ErrInvalidURL},
		{"https://news.example:8080/", acquisitionurl.ErrInvalidURL},
	} {
		_, err := acquisition.Discover(context.Background(), client, test.address, discoveryNow)
		if !errors.Is(err, test.want) || len(*requests) != 0 {
			t.Fatalf("unsafe address=%q requests=%v err=%v", test.address, *requests, err)
		}
	}
}

func TestDiscoverPreservesCancellationDuringOnlyAlternate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := 0
	client := feeds.Client{HTTP: &http.Client{Transport: richerTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.Path == "/feed" {
			cancel()
			return nil, r.Context().Err()
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader(`<link rel="alternate" type="application/rss+xml" href="/feed">`)), Request: r}, nil
	})}}
	_, err := acquisition.Discover(ctx, client, "https://news.example/", discoveryNow)
	if !errors.Is(err, context.Canceled) || requests != 2 {
		t.Fatalf("alternate cancellation became no_feed_found: requests=%d err=%v", requests, err)
	}
}

func TestDiscoverKeepsFeedParseErrorsAndEmptyFeeds(t *testing.T) {
	for _, test := range []struct {
		name, body string
		want       error
	}{
		{"empty", `<rss><channel><title>Empty fixture</title></channel></rss>`, nil},
		{"no-usable-dates", `<rss><channel><title>Invalid dates</title><item><title>Missing date</title><link>https://news.example/missing</link></item></channel></rss>`, feeds.ErrNoUsableItems},
	} {
		t.Run(test.name, func(t *testing.T) {
			const address = "https://news.example/rss"
			client, _ := discoveryClient(t, map[string]discoveryResponse{address: {contentType: "application/rss+xml", body: test.body}})
			result, err := acquisition.Discover(context.Background(), client, address, discoveryNow)
			if !errors.Is(err, test.want) || test.want == nil && (result.Source.Kind != "rss" || len(result.Items) != 0) {
				t.Fatalf("feed result=%+v err=%v", result, err)
			}
		})
	}
}

func TestRSSFetchDiagnosticsAndPreviewLimit(t *testing.T) {
	const address = "https://news.example/rss"
	body := strings.Replace(discoveryRSS(feeds.PreviewItemLimit+2), "</channel>", `<item><title>Missing date</title><link>https://news.example/missing</link></item></channel>`, 1)
	client, _ := discoveryClient(t, map[string]discoveryResponse{address: {contentType: "application/rss+xml", body: body}})
	client.MaxItems = 1
	rss := acquisition.RSS{Client: client}
	source := domain.Source{Kind: "rss", Name: "Fixture", URL: address}
	result, err := rss.Fetch(context.Background(), source, discoveryNow)
	if err != nil || len(result.Reports) != 1 || result.DroppedDates != 1 {
		t.Fatalf("RSS result=%+v err=%v", result, err)
	}
	items, err := rss.Preview(context.Background(), source, discoveryNow)
	if err != nil || len(items) != feeds.PreviewItemLimit {
		t.Fatalf("RSS preview count=%d err=%v", len(items), err)
	}
}
