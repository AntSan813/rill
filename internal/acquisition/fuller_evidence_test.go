package acquisition_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

type richerTransport func(*http.Request) (*http.Response, error)

func (fn richerTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestFullerEvidenceDoesNotTruncateOrdinaryRSSReports(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	var body strings.Builder
	body.WriteString("<rss><channel>")
	for i := range 25 {
		fmt.Fprintf(&body, "<item><title>Fictional report %d</title><link>https://news.example/report-%d</link><description>Original RSS excerpt %d.</description><pubDate>%s</pubDate></item>", i, i, i, now.Add(-time.Hour).Format(time.RFC1123Z))
	}
	body.WriteString("</channel></rss>")
	pageCalls := 0
	client := feeds.Client{ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, MaxItems: 25, HTTP: &http.Client{Transport: richerTransport(func(r *http.Request) (*http.Response, error) {
		data, typ := body.String(), "application/rss+xml"
		if r.URL.Path != "/rss" {
			pageCalls++
			typ = "text/html"
			data = "<article>" + strings.Repeat("Clearly fictional extraction evidence. ", 10) + "</article>"
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{typ}}, Body: io.NopCloser(strings.NewReader(data)), Request: r}, nil
	})}}
	source := domain.Source{ID: "fixture", Version: 1, Name: "Fixture", Kind: "rss", URL: "https://news.example/rss", Access: "public", Enabled: true}
	rss := acquisition.RSS{Client: client}
	raw, err := rss.Fetch(context.Background(), source, now)
	if err != nil || len(raw.Reports) != 25 {
		t.Fatal("fixture did not retain 25 ordinary reports", len(raw.Reports), err)
	}
	source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"news.example"}, PermissionNote: "Synthetic fixture permission"}
	result, err := rss.Fetch(context.Background(), source, now)
	if err != nil || pageCalls != 0 {
		t.Fatal("connector fetch unexpectedly captured article pages", pageCalls, err)
	}
	richer, err := (acquisition.Enricher{Client: client}).EnrichReports(context.Background(), source, result.Reports)
	if err != nil || len(richer) != len(raw.Reports) || pageCalls != 25 {
		t.Fatal("opt-in changed report count or page budget", len(richer), pageCalls, err)
	}
	for i, report := range richer {
		copy := report
		copy.FullerEvidence = nil
		if domain.JSONHash(copy) != domain.JSONHash(raw.Reports[i]) {
			t.Fatal("opt-in changed RSS fields/identity", i, report, raw.Reports[i])
		}
		if report.FullerEvidence.Status != "acquired" {
			t.Fatal("pending reports beyond twenty were permanently excluded", i, report.FullerEvidence)
		}
	}
}
