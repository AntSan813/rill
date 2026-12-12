package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
)

func TestCatalogRefreshLimitSettingRoundTripsAndRejectsStaleEdits(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	initial := secureRequest(t, h, nil, "GET", developerSettingsPath, nil, 200, articleAdminHeaders)
	var value map[string]any
	if err := json.Unmarshal(initial.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	if value["catalog_refresh_seconds"] != float64(120) {
		t.Fatalf("refresh default = %v, want 120", value["catalog_refresh_seconds"])
	}
	for _, invalid := range []any{0, 29, 601, 90.5, "120"} {
		secureRequest(t, h, nil, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "catalog_refresh_seconds": invalid}, 400, articleAdminHeaders)
	}
	for revision, seconds := range []int{30, 600, 180} {
		saved := secureRequest(t, h, nil, "PATCH", developerSettingsPath, map[string]any{"revision": revision + 1, "catalog_refresh_seconds": seconds}, 200, articleAdminHeaders)
		if err := json.Unmarshal(saved.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		if value["catalog_refresh_seconds"] != float64(seconds) || value["revision"] != float64(revision+2) {
			t.Fatal(value)
		}
	}
	secureRequest(t, h, nil, "PATCH", developerSettingsPath, map[string]any{"revision": 1, "catalog_refresh_seconds": 120}, 409, articleAdminHeaders)
	history, err := s.Store.DeveloperSettingsRevisions(context.Background())
	if err != nil || len(history) != 3 {
		t.Fatal("lost settings audit", history, err)
	}
}

type refreshDeadlineConnector struct {
	t        *testing.T
	mu       sync.Mutex
	calls    int
	admitted chan string
	release  <-chan struct{}
}

func (c *refreshDeadlineConnector) Fetch(ctx context.Context, source domain.Source, _ time.Time) (feeds.FetchResult, error) {
	deadline, ok := ctx.Deadline()
	if remaining := time.Until(deadline); !ok || remaining > 20*time.Second || remaining < 15*time.Second {
		c.t.Errorf("source deadline = %v (present %v), want independent 20s cap", remaining, ok)
	}
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	if c.admitted != nil {
		c.admitted <- source.Name
	}
	if c.release != nil {
		select {
		case <-c.release:
		case <-ctx.Done():
			return feeds.FetchResult{}, ctx.Err()
		}
	}
	return feeds.FetchResult{Reports: []domain.Article{{URL: "https://fixture.example/" + source.ID, Publisher: source.Name, Title: source.Name + " fictional AI report", PublishedAt: now.Add(-time.Hour)}}}, nil
}

func (c *refreshDeadlineConnector) Preview(context.Context, domain.Source, time.Time) ([]feeds.PreviewItem, error) {
	return nil, nil
}

func TestCatalogRefreshHasIndependentSourceDeadlinesAndOldestDueOrder(t *testing.T) {
	s, _ := setup(t, providers.DisabledSpeech{})
	s.DynamicSources = true
	ctx := context.Background()
	topic, err := s.Store.SaveTopic(ctx, domain.Topic{Name: "Deadline fixtures", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	// Reverse the alphabetic source order by due time. Result order must match
	// admission order even when the catalog has more than four network jobs.
	for i := 0; i < 7; i++ {
		source, err := s.Store.SaveSource(ctx, domain.Source{Name: fmt.Sprintf("Fixture %d", i), Kind: "rss", URL: fmt.Sprintf("https://fixture-%d.example/rss", i), Access: "public", Enabled: true}, 0, now)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := s.Store.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, now)
		if err != nil {
			t.Fatal(err)
		}
		at := now.Add(-time.Duration(i+1) * time.Hour)
		run, err := s.Store.BeginFetch(ctx, source, []domain.Connection{conn}, at)
		if err != nil {
			t.Fatal(err)
		}
		run.Status = "success"
		if err = s.Store.FinishFetch(ctx, run, []domain.Connection{conn}, at); err != nil {
			t.Fatal(err)
		}
	}
	admitted, release := make(chan string, 7), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	connector := &refreshDeadlineConnector{t: t, admitted: admitted, release: release}
	s.Connectors = acquisition.Registry{"rss": connector}
	var result api.RefreshResult
	done := make(chan struct{})
	go func() { defer close(done); result, err = s.RefreshSources(ctx) }()
	first := map[string]bool{}
	for range 4 {
		select {
		case name := <-admitted:
			first[name] = true
		case <-time.After(5 * time.Second):
			unblock()
			<-done
			t.Fatal("first four source slots did not start")
		}
	}
	for _, name := range []string{"Fixture 6", "Fixture 5", "Fixture 4", "Fixture 3"} {
		if !first[name] {
			t.Errorf("oldest due source %s missed first four admissions: %v", name, first)
		}
	}
	unblock()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	for i, feed := range result.Feeds {
		if want := fmt.Sprintf("Fixture %d", 6-i); feed.Name != want {
			t.Errorf("fetch slot %d = %s, want oldest due %s", i, feed.Name, want)
		}
	}
	if connector.calls != 7 || result.Import.Added != 7 {
		t.Fatal("missed independent source", connector.calls, result.Import)
	}
}

func TestCatalogPollingDrainsCaptureBacklogAcrossEqualDueCycles(t *testing.T) {
	s, _ := setup(t, providers.DisabledSpeech{})
	s.DynamicSources = true
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	clock := now
	s.Now = func() time.Time { return clock }
	topic, err := s.Store.SaveTopic(ctx, domain.Topic{Name: "Capture fairness fixtures", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	var sources []domain.Source
	for i := range 9 {
		host := fmt.Sprintf("fair-capture-%d.example", i)
		source := saveArticleSource(t, s.Store, host, host, "", "public", &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{host}})
		sources = append(sources, source)
		if _, err := s.Store.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, now); err != nil {
			t.Fatal(err)
		}
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].ID < sources[j].ID })
	healthy, _ := url.Parse(sources[8].URL)
	var pageCalls atomic.Int32
	s.FeedClient = feeds.Client{
		Now: s.Now,
		// Scale the two slow feed batches below the production 10s/20s
		// schedule, leaving a full half-second for capture in an earlier slot.
		ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond, RefreshTimeout: 1500 * time.Millisecond},
		HTTP: &http.Client{Transport: articlePublisherTransport(func(r *http.Request) (*http.Response, error) {
			body, contentType := "", "application/rss+xml"
			if r.URL.Path == "/rss" {
				if r.URL.Host != healthy.Host {
					timer := time.NewTimer(time.Second)
					defer timer.Stop()
					select {
					case <-timer.C:
					case <-r.Context().Done():
						return nil, r.Context().Err()
					}
				}
				body = fmt.Sprintf(`<rss><channel><item><title>Fictional AI report from %s</title><link>https://%s/article</link><description>A short feed summary.</description><pubDate>%s</pubDate></item></channel></rss>`, r.URL.Host, r.URL.Host, now.Add(-time.Hour).Format(time.RFC1123Z))
			} else {
				if r.URL.Host == healthy.Host {
					pageCalls.Add(1)
				}
				body, contentType = "<article>"+strings.Repeat("Additional fictional reporting for extraction. ", 20)+"</article>", "text/html"
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})},
	}
	for cycle := range 2 {
		// Exercise ordinary due polling, with equal intervals and no forced
		// refresh or on-demand article preparation to rescue the backlog.
		s.SyncNews(ctx)
		if status := s.NewsStatus(); status.Error != "" || len(status.FeedErrors) != 0 {
			t.Fatalf("cycle %d did not import its feeds: %+v", cycle+1, status)
		}
		runs, err := s.Store.Fetches(ctx)
		if err != nil || len(runs) != 9*(cycle+1) {
			t.Fatalf("cycle %d fetches = %d, error %v", cycle+1, len(runs), err)
		}
		for _, run := range runs {
			if run.Status != "success" || run.Reports != 1 {
				t.Fatalf("RSS import failed: %+v", run)
			}
		}
		detail, err := s.Store.Report(ctx, domain.Hash("https://"+healthy.Host+"/article"))
		if err != nil || detail.Report.FullerEvidence == nil {
			t.Fatalf("cycle %d lost the healthy source's report: %+v, %v", cycle+1, detail, err)
		}
		capture := detail.Report.FullerEvidence
		if cycle == 0 && (capture.Status != "limit_reached" || pageCalls.Load() != 0) {
			t.Fatalf("fixture did not reproduce the first-cycle capture miss: %+v, requests %d", capture, pageCalls.Load())
		}
		if cycle == 1 && (capture.Status != "acquired" || pageCalls.Load() != 1) {
			t.Fatalf("equal-due polling repeatedly starved pending capture: %+v, requests %d", capture, pageCalls.Load())
		}
		clock = clock.Add(15 * time.Minute)
	}
}

func TestCatalogRefreshObservesLaterSourcesAtCurrentTime(t *testing.T) {
	s, _ := setup(t, providers.DisabledSpeech{})
	s.DynamicSources = true
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	seconds := 600
	if _, err := s.Store.SaveDeveloperSettings(ctx, domain.DeveloperSettingsPatch{Revision: 1, CatalogRefreshSeconds: &seconds}, "", true, now); err != nil {
		t.Fatal(err)
	}
	var elapsed atomic.Int64
	s.Now = func() time.Time { return now.Add(time.Duration(elapsed.Load())) }
	topic, err := s.Store.SaveTopic(ctx, domain.Topic{Name: "Observation clock fixtures", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	var sources []domain.Source
	for i := range 5 {
		host := fmt.Sprintf("observation-%d.example", i)
		source := saveArticleSource(t, s.Store, host, host, "", "public", nil)
		sources = append(sources, source)
		if _, err := s.Store.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, now); err != nil {
			t.Fatal(err)
		}
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].ID < sources[j].ID })
	later, _ := url.Parse(sources[4].URL)
	admitted, release := make(chan struct{}, 4), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	s.FeedClient = feeds.Client{HTTP: &http.Client{Transport: articlePublisherTransport(func(r *http.Request) (*http.Response, error) {
		published := now.Add(-time.Hour)
		if r.URL.Host != later.Host {
			admitted <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		} else {
			published = now.Add(6 * time.Minute)
		}
		body := fmt.Sprintf(`<rss><channel><item><title>Fictional AI report from %s</title><link>https://%s/article</link><pubDate>%s</pubDate></item>`, r.URL.Host, r.URL.Host, published.Format(time.RFC1123Z))
		if r.URL.Host == later.Host {
			body += `<item><title>Still in the future</title><link>https://` + later.Host + `/future</link><pubDate>` + now.Add(12*time.Minute).Format(time.RFC1123Z) + `</pubDate></item>`
		}
		body += `</channel></rss>`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/rss+xml"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}
	done := make(chan struct{})
	var result api.RefreshResult
	go func() { defer close(done); result, err = s.RefreshSources(ctx) }()
	for range 4 {
		select {
		case <-admitted:
		case <-ctx.Done():
			unblock()
			<-done
			t.Fatal("initial source slots did not start")
		}
	}
	elapsed.Store(int64(6 * time.Minute))
	unblock()
	<-done
	if err != nil || result.Import.Added != 5 || result.Feeds[4].Error != "" || result.Feeds[4].Articles != 1 {
		t.Fatalf("later source was validated against refresh-start time: %+v, %v", result, err)
	}
	detail, err := s.Store.Report(ctx, domain.Hash("https://"+later.Host+"/article"))
	if err != nil || !detail.Report.PublishedAt.Equal(now.Add(6*time.Minute)) || !detail.Report.RetrievedAt.Equal(s.Now()) {
		t.Fatalf("current reporting was not imported with its observation time: %+v, %v", detail, err)
	}
	if !result.RefreshedAt.Equal(now) {
		t.Fatalf("refresh start changed: %s", result.RefreshedAt)
	}
}

func TestCatalogFetchPersistsDroppedDateCountsEvenWithoutUsableReports(t *testing.T) {
	for _, usable := range []bool{true, false} {
		t.Run(fmt.Sprint(usable), func(t *testing.T) {
			s, h := setup(t, providers.DisabledSpeech{})
			s.DynamicSources = true
			publisher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := `<rss><channel><item><title>Missing date</title><link>https://fixture.example/missing</link></item><item><title>Bad date</title><link>https://fixture.example/bad</link><pubDate>not a date</pubDate></item>`
				if usable {
					body += `<item><title>Fictional AI report</title><link>https://fixture.example/dated</link><pubDate>` + now.Add(-time.Hour).Format(time.RFC1123Z) + `</pubDate></item>`
				}
				fmt.Fprint(w, body+`</channel></rss>`)
			}))
			defer publisher.Close()
			if err := s.Store.EnsureCatalog(context.Background(), []feeds.Feed{{Name: "Date diagnostics", URL: "https://date-diagnostics.example/rss"}}, 2, now); err != nil {
				t.Fatal(err)
			}
			s.FeedClient = catalogFixtureClient(publisher)
			_, err := s.RefreshSources(context.Background())
			if (err == nil) != usable {
				t.Fatalf("usable %v error %v", usable, err)
			}
			runs, err := s.Store.Fetches(context.Background())
			if err != nil || len(runs) != 1 {
				t.Fatal(runs, err)
			}
			response := request(t, h, "GET", fmt.Sprintf("/v1/admin/fetches/%d", runs[0].ID), nil, 200)
			var detail struct {
				Run struct {
					DroppedDates int    `json:"dropped_dates"`
					Status       string `json:"status"`
					Error        string `json:"error"`
				} `json:"run"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil {
				t.Fatal(err)
			}
			if detail.Run.DroppedDates != 2 {
				t.Fatalf("dropped dates = %d, want 2: %s", detail.Run.DroppedDates, response.Body.String())
			}
			if !usable && !strings.Contains(detail.Run.Error, "no_usable_items") {
				t.Fatal("lost failure classification", detail.Run)
			}
		})
	}
}

func checkCatalogDeadline(t *testing.T, ctx context.Context, seconds int) {
	t.Helper()
	deadline, ok := ctx.Deadline()
	remaining := time.Until(deadline)
	minimum := time.Duration(seconds) * time.Second * 9 / 10
	if seconds <= 20 {
		minimum = 0
	}
	if !ok || remaining > time.Duration(seconds)*time.Second || remaining <= minimum {
		t.Errorf("catalog deadline = %s (present %v), want %ds policy", remaining, ok, seconds)
	}
}
func TestCatalogRefreshUsesSavedTimeLimitAndParentDeadline(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		configured, parent, want int
	}{{"default", 0, 0, 120}, {"saved", 180, 0, 180}, {"parent", 180, 5, 5}} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := setup(t, providers.DisabledSpeech{})
			s.DynamicSources = true
			ctx := context.Background()
			if tc.configured != 0 {
				var patch domain.DeveloperSettingsPatch
				if err := json.Unmarshal([]byte(fmt.Sprintf(`{"revision":1,"catalog_refresh_seconds":%d}`, tc.configured)), &patch); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Store.SaveDeveloperSettings(ctx, patch, "", true, now); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Store.EnsureCatalog(ctx, []feeds.Feed{{Name: "Budget source", URL: "https://budget-fixture.example/rss"}}, 2, now); err != nil {
				t.Fatal(err)
			}
			sources, err := s.Store.Sources(ctx)
			if err != nil || len(sources) != 1 {
				t.Fatal(sources, err)
			}
			source := sources[0]
			source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"budget-fixture.example"}}
			if _, err := s.Store.SaveSource(ctx, source, source.Version, now); err != nil {
				t.Fatal(err)
			}
			var captures, redirects atomic.Int32
			s.FeedClient = feeds.Client{ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond, RefreshTimeout: 10 * time.Minute}, HTTP: &http.Client{CheckRedirect: func(r *http.Request, _ []*http.Request) error {
				// Redirect validation sees the refresh context before the
				// transport adds its shorter per-request deadline.
				redirects.Add(1)
				checkCatalogDeadline(t, r.Context(), tc.want)
				return nil
			}, Transport: articlePublisherTransport(func(r *http.Request) (*http.Response, error) {
				body, contentType := `<rss><channel><item><title>Fictional AI deadline report</title><link>https://budget-fixture.example/article</link><pubDate>`+now.Add(-time.Hour).Format(time.RFC1123Z)+`</pubDate></item></channel></rss>`, "application/rss+xml"
				if r.URL.Path == "/article" {
					return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": []string{"/article-final"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
				}
				if r.URL.Path == "/article-final" {
					captures.Add(1)
					body, contentType = `<html><article>`+strings.Repeat("Documented fictional evidence for a controlled deadline fixture. ", 30)+`</article></html>`, "text/html"
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})}}
			if tc.parent > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, time.Duration(tc.parent)*time.Second)
				defer cancel()
			}
			if _, err := s.RefreshSources(ctx); err != nil {
				t.Fatal(err)
			}
			if captures.Load() != 1 || redirects.Load() != 1 {
				t.Fatal("article enrichment did not exercise the refresh deadline", captures.Load(), redirects.Load())
			}
			report, err := s.Store.Report(ctx, domain.Hash("https://budget-fixture.example/article"))
			if err != nil || report.Report.FullerEvidence == nil || report.Report.FullerEvidence.Status != "acquired" || report.Report.FullerEvidence.Text == "" {
				t.Fatal("deadline check did not preserve article enrichment", report, err)
			}
		})
	}
}

// Keep persisted source validation real; only the injected transport maps the
// public fixture identity to its local HTTP server.
func catalogFixtureClient(publisher *httptest.Server) feeds.Client {
	target, _ := url.Parse(publisher.URL)
	return feeds.Client{HTTP: &http.Client{Transport: articlePublisherTransport(func(request *http.Request) (*http.Response, error) {
		mapped := request.Clone(request.Context())
		mapped.URL.Scheme, mapped.URL.Host = target.Scheme, target.Host
		return publisher.Client().Transport.RoundTrip(mapped)
	})}}
}
