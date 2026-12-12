package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/providers"
)

func TestSourcePreviewRequiresCreatorCapability(t *testing.T) {
	f := invitedFixture(t)
	transport := &articlePreviewTransport{body: previewFeedXML()}
	f.server.FeedClient = feeds.Client{HTTP: &http.Client{Transport: transport}}
	_, free := planAccount(t, f, "preview-free", plans.Free)
	_, creator := planAccount(t, f, "preview-creator", plans.Creator)
	body := map[string]string{"url": "https://feed.example/rss", "kind": ""}
	secureRequest(t, f.handler, nil, "POST", "/v1/sources/preview", body, 401, nil)
	w := secureRequest(t, f.handler, free, "POST", "/v1/sources/preview", body, 403, articleAdminHeaders)
	requirePlanResponse(t, w.Body.Bytes(), plans.CreateSources)
	if transport.calls.Load() != 0 {
		t.Fatal("preview dispatched before capability check")
	}
	w = secureRequest(t, f.handler, creator, "POST", "/v1/sources/preview", body, 200, nil)
	var result struct {
		Kind  string              `json:"kind"`
		URL   string              `json:"url"`
		Items []feeds.PreviewItem `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Kind != "rss" || result.URL != body["url"] || len(result.Items) != feeds.PreviewItemLimit {
		t.Fatal("creator did not receive feed discovery", w.Body.String(), err)
	}
	if result.Items[0].PublishedAt.IsZero() || strings.Contains(w.Body.String(), `"allowed_hosts"`) {
		t.Fatal("creator preview lost dates or exposed admin host policy", w.Body.String())
	}
}

func TestSourcePreviewLimitsEachAccountAndExpires(t *testing.T) {
	f := invitedFixture(t)
	transport := &articlePreviewTransport{body: previewFeedXML()}
	f.server.FeedClient = feeds.Client{HTTP: &http.Client{Transport: transport}}
	_, creator := planAccount(t, f, "preview-limit", plans.Creator)
	_, other := planAccount(t, f, "preview-other", plans.Creator)
	var elapsed atomic.Int64
	f.server.Now = func() time.Time { return now.Add(time.Duration(elapsed.Load())) }
	body := map[string]string{"url": "https://feed.example/rss", "kind": "rss"}
	for range api.SourcePreviewStartLimit {
		secureRequest(t, f.handler, creator, "POST", "/v1/sources/preview", body, 200, nil)
	}
	w := secureRequest(t, f.handler, creator, "POST", "/v1/sources/preview", body, 429, articleAdminHeaders)
	if !strings.Contains(w.Body.String(), `"error":"preview_limit"`) || transport.calls.Load() != int32(api.SourcePreviewStartLimit) {
		t.Fatal("account limit dispatched an extra request", w.Body.String(), transport.calls.Load())
	}
	secureRequest(t, f.handler, other, "POST", "/v1/sources/preview", body, 200, nil)
	elapsed.Store(int64(api.SourcePreviewWindow - time.Nanosecond))
	secureRequest(t, f.handler, creator, "POST", "/v1/sources/preview", body, 429, nil)
	elapsed.Store(int64(api.SourcePreviewWindow))
	secureRequest(t, f.handler, creator, "POST", "/v1/sources/preview", body, 200, nil)
}

func TestSourcePreviewBoundsConcurrentPreviews(t *testing.T) {
	f := invitedFixture(t)
	_, creator := planAccount(t, f, "preview-concurrent", plans.Creator)
	entered, release := make(chan struct{}, api.SourcePreviewActiveLimit), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var calls atomic.Int32
	f.server.FeedClient = feeds.Client{HTTP: &http.Client{Transport: articlePublisherTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/rss+xml"}}, Body: io.NopCloser(strings.NewReader(previewFeedXML())), Request: r}, nil
	})}}
	var running sync.WaitGroup
	responses := make([]*httptest.ResponseRecorder, api.SourcePreviewActiveLimit)
	for i := range responses {
		r := httptest.NewRequest("POST", secureOrigin+"/v1/sources/preview", strings.NewReader(`{"url":"https://feed.example/rss","kind":"rss"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", secureOrigin)
		r.AddCookie(creator)
		responses[i] = httptest.NewRecorder()
		running.Add(1)
		go func() { defer running.Done(); f.handler.ServeHTTP(responses[i], r) }()
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("admitted preview did not dispatch")
		}
	}
	w := secureRequest(t, f.handler, creator, "POST", "/v1/sources/preview", map[string]string{"url": "https://feed.example/rss", "kind": "rss"}, 429, nil)
	if !strings.Contains(w.Body.String(), `"error":"preview_limit"`) || calls.Load() != int32(api.SourcePreviewActiveLimit) {
		t.Fatal("concurrent preview reached transport", w.Body.String(), calls.Load())
	}
	unblock()
	running.Wait()
	for _, response := range responses {
		if response.Code != 200 {
			t.Fatal("admitted preview failed", response.Body.String())
		}
	}
	secureRequest(t, f.handler, creator, "POST", "/v1/sources/preview", map[string]string{"url": "https://feed.example/rss", "kind": "rss"}, 200, nil)
}

func TestSourcePreviewAdminFindAndLegacyContract(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	transport := &articlePreviewTransport{body: previewFeedXML()}
	s.FeedClient = feeds.Client{HTTP: &http.Client{Transport: transport}}
	for _, kind := range []any{nil, "", "rss"} {
		body := map[string]any{"url": "https://feed.example/rss", "allowed_hosts": []string{"article.example"}}
		if kind != nil {
			body["kind"] = kind
		}
		w := secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", body, 200, articleAdminHeaders)
		var response struct {
			Kind         string           `json:"kind"`
			AllowedHosts []string         `json:"allowed_hosts"`
			Items        []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Items) != feeds.PreviewItemLimit || response.Kind != "rss" || len(response.AllowedHosts) != 1 {
			t.Fatal("admin response changed its contract", w.Body.String(), err)
		}
		for _, field := range []string{"url", "title", "summary", "summary_words", "full_article_in_feed", "full_article_words", "article_host_allowed"} {
			if _, ok := response.Items[0][field]; !ok {
				t.Fatal("missing legacy item field", field, response.Items[0])
			}
		}
	}
	// Administrator authority is exempt on both routes.
	for _, path := range []string{"/v1/sources/preview", "/v1/admin/feed-preview"} {
		for range api.SourcePreviewStartLimit + 1 {
			secureRequest(t, h, nil, "POST", path, map[string]string{"url": "https://feed.example/rss", "kind": "rss"}, 200, articleAdminHeaders)
		}
	}
}

func TestSourcePreviewFindsFeedWithoutPersistingOrLeakingErrors(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	var calls atomic.Int32
	s.FeedClient = feeds.Client{HTTP: &http.Client{Transport: articlePublisherTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		body, contentType := `<html><head><link rel="alternate" type="application/rss+xml" href="/rss"></head></html>`, "text/html"
		if r.URL.Path == "/rss" {
			body, contentType = strings.Replace(previewFeedXML(), "<channel>", "<channel><title>Found feed</title>", 1), "application/rss+xml"
		} else if r.URL.Path == "/empty" {
			body = `<html><title>No feed</title></html>`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}
	headers := map[string]string{"X-FinalFM-Listener": "source-owner"}
	w := secureRequest(t, h, nil, "POST", "/v1/sources/preview", map[string]string{"url": "https://site.example/news"}, 200, headers)
	if !strings.Contains(w.Body.String(), `"name":"Found feed"`) || !strings.Contains(w.Body.String(), `"url":"https://site.example/rss"`) || calls.Load() != 2 {
		t.Fatal("find did not resolve and preview the feed", w.Body.String(), calls.Load())
	}
	for raw, code := range map[string]string{"https://site.example/empty": "no_items_found", "http://127.0.0.1/private-secret": "not_public_address"} {
		w = secureRequest(t, h, nil, "POST", "/v1/sources/preview", map[string]string{"url": raw}, 400, headers)
		if !strings.Contains(w.Body.String(), `"error":"`+code+`"`) || strings.Contains(w.Body.String(), raw) {
			t.Fatal("preview lost safe error classification", w.Body.String())
		}
	}
	sources, _ := s.Store.Sources(context.Background())
	fetches, _ := s.Store.Fetches(context.Background())
	stories, _ := s.Store.Stories(context.Background())
	if len(sources)+len(fetches)+len(stories) != 0 {
		t.Fatal("preview persisted acquisition data")
	}
}

func TestSourcePreviewExplicitKindRetainsResolvedFeedMetadata(t *testing.T) {
	publisher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/alternate":
			http.Redirect(w, r, "/canonical.xml", http.StatusMovedPermanently)
		case "/canonical.xml":
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = io.WriteString(w, strings.Replace(previewFeedXML(), "<channel>", "<channel><title>Alternate &amp; Research</title>", 1))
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
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	s.FeedClient = feeds.Client{HTTP: &http.Client{Transport: transport}}
	for _, path := range []string{"/v1/sources/preview", "/v1/admin/feed-preview"} {
		t.Run(path, func(t *testing.T) {
			w := secureRequest(t, h, nil, "POST", path, map[string]string{"url": "http://publisher.example/alternate", "kind": "rss"}, 200, articleAdminHeaders)
			var response struct {
				Kind  string              `json:"kind"`
				URL   string              `json:"url"`
				Name  string              `json:"name"`
				Items []feeds.PreviewItem `json:"items"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.Kind != "rss" || response.URL != "http://publisher.example/canonical.xml" || response.Name != "Alternate & Research" || len(response.Items) != feeds.PreviewItemLimit {
				t.Fatalf("explicit-kind preview lost resolved feed metadata: %s", w.Body.String())
			}
		})
	}
}

func TestSourceKindCannotChangeOnPatch(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	source := saveArticleSource(t, s.Store, "Immutable kind", "feed.example", "", "public", nil)
	body := map[string]any{"version": source.Version, "name": source.Name, "url": source.URL, "kind": "website", "access": source.Access, "enabled": true}
	w := request(t, h, "PATCH", "/v1/admin/sources/"+source.ID, body, 400)
	if !strings.Contains(w.Body.String(), `"error":"invalid_configuration"`) || !strings.Contains(w.Body.String(), "kind cannot be changed") {
		t.Fatal("kind mutation was not rejected explicitly", w.Body.String())
	}
	live, err := s.Store.Source(context.Background(), source.ID)
	if err != nil || live.Kind != "rss" || live.Version != source.Version {
		t.Fatal("rejected kind edit changed source", live, err)
	}
}
