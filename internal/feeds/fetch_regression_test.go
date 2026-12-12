package feeds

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
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestFeedPublicationDateFormatsAndOffsets(t *testing.T) {
	for _, test := range []struct{ raw, want string }{
		{"19 Oct 2026 15:47 +0000", "2026-10-19T15:47:00Z"},
		{"Mon, 19 Oct 2026 10:00:00 EDT", "2026-10-19T14:00:00Z"},
		{"Mon, 19 Oct 2026 10:00:00 EST", "2026-10-19T15:00:00Z"},
		{"Mon, 19 Oct 2026 10:00:00 CDT", "2026-10-19T15:00:00Z"},
		{"Mon, 19 Oct 2026 10:00:00 CST", "2026-10-19T16:00:00Z"},
		{"Mon, 19 Oct 2026 10:00:00 MDT", "2026-10-19T16:00:00Z"},
		{"Mon, 19 Oct 2026 10:00:00 MST", "2026-10-19T17:00:00Z"},
		{"Mon, 19 Oct 2026 10:00:00 PDT", "2026-10-19T17:00:00Z"},
		{"Mon, 19 Oct 2026 10:00:00 PST", "2026-10-19T18:00:00Z"},
		{"19 Oct 26 10:00 EDT", "2026-10-19T14:00:00Z"},
		{"Mon, 19 Oct 2026 10:00:00 -0400", "2026-10-19T14:00:00Z"},
		{"2026-10-19T10:00:00-04:00", "2026-10-19T14:00:00Z"},
		{"Mon, 19 Oct 2026 10:00:00 GMT", "2026-10-19T10:00:00Z"},
	} {
		t.Run(test.raw, func(t *testing.T) {
			got, err := parseTime(test.raw)
			if err != nil || got.Format(time.RFC3339) != test.want {
				t.Fatalf("publication time=%s err=%v, want %s", got.Format(time.RFC3339), err, test.want)
			}
		})
	}
}

func TestFeedAlternativePublicationDates(t *testing.T) {
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct{ name, document, want string }{
		{"dc-date", `<rss xmlns:dc="http://purl.org/dc/elements/1.1/"><channel><item><title>Report</title><link>https://example.com/report</link><dc:date>2026-10-19T15:47:00Z</dc:date></item></channel></rss>`, "2026-10-19T15:47:00Z"},
		{"pubdate-precedence", `<rss xmlns:dc="http://purl.org/dc/elements/1.1/"><channel><item><title>Report</title><link>https://example.com/report</link><pubDate>Mon, 19 Oct 2026 10:00:00 +0000</pubDate><dc:date>2026-10-20T10:00:00Z</dc:date></item></channel></rss>`, "2026-10-19T10:00:00Z"},
		{"atom-updated", `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>Report</title><link href="https://example.com/report"/><updated>2026-10-19T15:47:00Z</updated></entry></feed>`, "2026-10-19T15:47:00Z"},
		{"atom-blank-published", `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>Report</title><link href="https://example.com/report"/><published> </published><updated>2026-10-19T15:47:00Z</updated></entry></feed>`, "2026-10-19T15:47:00Z"},
		{"atom-published-precedence", `<feed><entry><title>Report</title><link href="https://example.com/report"/><published>2026-10-19T10:00:00Z</published><updated>2026-10-20T10:00:00Z</updated></entry></feed>`, "2026-10-19T10:00:00Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reports, err := Parse([]byte(test.document), Feed{Name: "Fixture"}, now, 20)
			if err != nil || len(reports) != 1 || reports[0].PublishedAt.Format(time.RFC3339) != test.want {
				t.Fatalf("alternate publication date: %+v err=%v", reports, err)
			}
		})
	}
}

func TestFetchCountsMissingAndUnparseableDatesBeforeItemLimit(t *testing.T) {
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	for _, allInvalid := range []bool{false, true} {
		t.Run(fmt.Sprintf("all-invalid-%v", allInvalid), func(t *testing.T) {
			raw := `<rss><channel><item><title>Missing</title><link>https://example.com/missing</link></item><item><title>Bad</title><link>https://example.com/bad</link><pubDate>unknown</pubDate></item>`
			if !allInvalid {
				raw += `<item><title>Good</title><link>https://example.com/good</link><pubDate>Mon, 19 Oct 2026 10:00:00 +0000</pubDate></item><item><title>Future</title><link>https://example.com/future</link><pubDate>Wed, 21 Oct 2026 10:00:00 +0000</pubDate></item><item><title>Older</title><link>https://example.com/older</link><pubDate>Sun, 18 Oct 2026 10:00:00 +0000</pubDate></item>`
			}
			raw += `</channel></rss>`
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, raw) }))
			defer server.Close()
			result, err := (Client{HTTP: server.Client(), MaxItems: 1}).FetchSourceResult(context.Background(), domain.Source{Name: "Fixture", URL: server.URL}, now)
			if result.DroppedDates != 2 || allInvalid && !errors.Is(err, ErrNoUsableItems) || !allInvalid && (err != nil || len(result.Reports) != 1 || result.Reports[0].Title != "Good") {
				t.Fatalf("date diagnostics=%+v err=%v", result, err)
			}
		})
	}
}

func TestFeedContentCompressionAndLargerBound(t *testing.T) {
	const bodyLimit = 8 << 20
	valid := `<rss><channel></channel></rss>`
	for _, test := range []struct {
		name, body         string
		compressed, header bool
		want               error
	}{
		{"plain", valid, false, false, nil},
		{"plain-with-inaccurate-gzip-header", valid, false, true, nil},
		{"missing-gzip-header", valid, true, false, nil},
		{"normal-gzip-header", valid, true, true, nil},
		{"large-valid-feed", valid + strings.Repeat(" ", 4<<20), false, false, nil},
		{"plain-over-limit", valid + strings.Repeat(" ", bodyLimit), false, false, ErrTooLarge},
		{"gzip-decoded-over-limit", valid + strings.Repeat(" ", bodyLimit), true, false, ErrTooLarge},
		{"declared-gzip-decoded-over-limit", valid + strings.Repeat(" ", bodyLimit), true, true, ErrTooLarge},
		{"corrupt-gzip", "\x1f\x8bcorrupt", false, false, ErrNotFeed},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := []byte(test.body)
			if test.compressed {
				var buffer bytes.Buffer
				writer := gzip.NewWriter(&buffer)
				_, _ = writer.Write(payload)
				_ = writer.Close()
				payload = buffer.Bytes()
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test.header {
					w.Header().Set("Content-Encoding", "gzip")
				}
				_, _ = w.Write(payload)
			}))
			defer server.Close()
			_, err := (Client{HTTP: server.Client()}).Fetch(context.Background(), Feed{Name: "Fixture", URL: server.URL}, time.Now())
			if !errors.Is(err, test.want) {
				t.Fatalf("content response err=%v, want %v", err, test.want)
			}
		})
	}
}

func TestReadDocumentRetainsWireSize(t *testing.T) {
	body := strings.Repeat("fictional fixture ", 100)
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(writer, body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		name, wire, encoding string
	}{
		{"plain", body, ""},
		{"gzip-declared", compressed.String(), "gzip"},
		{"gzip-sniffed", compressed.String(), ""},
		{"plain-inaccurate-header", body, "gzip"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			client := Client{HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
				response := articleResponse(request, fixture.wire, "text/plain")
				response.Header.Set("Content-Encoding", fixture.encoding)
				response.ContentLength = 1 // The count must come from reading, not this header.
				return response, nil
			})}}
			document, err := client.ReadDocument(context.Background(), "https://wire-size.example/feed")
			if err != nil || string(document.Body) != body || document.WireBytes != len(fixture.wire) {
				t.Fatalf("wire=%d want=%d decoded=%d err=%v", document.WireBytes, len(fixture.wire), len(document.Body), err)
			}
		})
	}
}

func TestFeedWireLimitAppliesWhenGzipDecodedBodyIsSmall(t *testing.T) {
	var content, empty bytes.Buffer
	writer := gzip.NewWriter(&content)
	_, _ = io.WriteString(writer, `<rss><channel></channel></rss>`)
	_ = writer.Close()
	writer = gzip.NewWriter(&empty)
	_ = writer.Close()
	// Concatenated gzip streams are valid. Empty streams can make the wire
	// body arbitrarily large without exceeding the decoded-body bound.
	payload := append(content.Bytes(), bytes.Repeat(empty.Bytes(), FeedBodyLimit/empty.Len()+1)...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	_, err := (Client{HTTP: server.Client()}).Fetch(context.Background(), Feed{Name: "Fixture", URL: server.URL}, time.Now())
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("compressed wire escaped its independent bound: %v", err)
	}
}

func TestFeedEntityToleranceKeepsXMLStructureAndNoExternalEntities(t *testing.T) {
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name, body string
		usable     bool
	}{
		{"media-url-ampersands", `<rss xmlns:media="http://search.yahoo.com/mrss/"><channel><item><title>Report</title><link>https://example.com/report</link><pubDate>Mon, 19 Oct 2026 10:00:00 +0000</pubDate><media:content url="https://example.com/image?width=380&dpr=2&crop=16:9"/></item></channel></rss>`, true},
		{"entity-then-unclosed-item", `<rss><channel><item><title>Report & update</title><link>https://example.com/report</link><pubDate>Mon, 19 Oct 2026 10:00:00 +0000</pubDate></channel></rss>`, false},
		{"entity-then-truncated", `<rss><channel><item><title>Report & update</title>`, false},
		{"trailing-root", `<rss><channel></channel></rss><rss/>`, false},
		{"trailing-text", `<rss><channel></channel></rss>not XML`, false},
		{"html-page", `<html><body>Blocked & unavailable</body></html>`, false},
		{"external-entity", `<!DOCTYPE rss [<!ENTITY secret SYSTEM "file:///etc/passwd">]><rss><channel><item><title>&secret;</title><link>https://example.com/report</link><pubDate>Mon, 19 Oct 2026 10:00:00 +0000</pubDate></item></channel></rss>`, true},
		{"general-entity", `<!DOCTYPE rss [<!ENTITY secret "expanded">]><rss><channel><item><title>&secret;</title><link>https://example.com/report</link><pubDate>Mon, 19 Oct 2026 10:00:00 +0000</pubDate></item></channel></rss>`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			reports, err := Parse([]byte(test.body), Feed{Name: "Fixture"}, now, 20)
			if test.usable && (err != nil || len(reports) != 1) || !test.usable && !errors.Is(err, ErrNotFeed) {
				t.Fatalf("XML tolerance reports=%+v err=%v", reports, err)
			}
			if (test.name == "external-entity" || test.name == "general-entity") && len(reports) == 1 && reports[0].Title != "&secret;" {
				t.Fatalf("XML entity was expanded: %q", reports[0].Title)
			}
		})
	}
}

func TestFeedUsesRillPublicUserAgent(t *testing.T) {
	var userAgent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userAgent = r.Header.Get("User-Agent")
		_, _ = io.WriteString(w, `<rss><channel></channel></rss>`)
	}))
	defer server.Close()
	_, err := (Client{HTTP: server.Client()}).Fetch(context.Background(), Feed{Name: "Fixture", URL: server.URL}, time.Now())
	if err != nil || userAgent != UserAgent {
		t.Fatalf("feed identification=%q want=%q err=%v", userAgent, UserAgent, err)
	}
	t.Setenv("FINALFM_PUBLIC_ORIGIN", "https://news.example.invalid/")
	_, err = (Client{HTTP: server.Client()}).Fetch(context.Background(), Feed{Name: "Fixture", URL: server.URL}, time.Now())
	if err != nil || userAgent != "Rill/1.0 (+https://news.example.invalid)" {
		t.Fatalf("configured feed identification=%q err=%v", userAgent, err)
	}
}

func TestDialTimeoutClassificationSurvivesHTTPMapping(t *testing.T) {
	client := newPublicClient(func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.DNSError{IsTimeout: true, Err: "fixture timeout"}
	})
	t.Cleanup(client.CloseIdleConnections)
	_, err := (Client{HTTP: client}).Fetch(context.Background(), Feed{Name: "Fixture", URL: "http://feeds.example/rss?token=private"}, time.Now())
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("dial timeout was reclassified: %v", err)
	}
}

func TestDialUsesOnlyActualDNSWithCompleteValidation(t *testing.T) {
	lookups := 0
	dial := func(ctx context.Context, _, address string) (net.Conn, error) {
		if address != "feeds.example:443" {
			t.Fatalf("dialer lost hostname: %s", address)
		}
		lookups++
		httptrace.ContextClientTrace(ctx).DNSDone(httptrace.DNSDoneInfo{Addrs: []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}})
		return nil, publicSocketControl(ctx, "tcp", "8.8.8.8:443", nil)
	}
	_, err := publicDial(dial)(context.Background(), "tcp", "feeds.example:443")
	if err != nil || lookups != 1 {
		t.Fatalf("actual checked DNS was not delegated once: lookups=%d err=%v", lookups, err)
	}
}
