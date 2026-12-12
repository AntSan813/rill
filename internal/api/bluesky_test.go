package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/providers"
)

const apiBlueskyDID = "did:plc:abcdefghijklmnopqrstuvwx"

func apiBlueskyClient(t *testing.T) (feeds.Client, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	profile := map[string]any{"did": apiBlueskyDID, "handle": "example.com", "displayName": "Fictional Research", "description": "A synthetic account.", "labels": []any{}, "verification": map[string]string{"verifiedStatus": "valid"}}
	feed := map[string]any{"feed": []any{
		map[string]any{"post": map[string]any{
			"uri":       "at://" + apiBlueskyDID + "/app.bsky.feed.post/linkpost",
			"author":    map[string]any{"did": apiBlueskyDID, "handle": "example.com", "labels": []any{}},
			"record":    map[string]any{"text": "A fictional research team reports useful AI results.", "createdAt": now.Add(-time.Hour).Format(time.RFC3339)},
			"indexedAt": now.Add(-time.Hour).Format(time.RFC3339), "labels": []any{},
			"embed": map[string]any{"$type": "app.bsky.embed.external#view", "external": map[string]string{"uri": "https://article.example/measurements", "title": "Fictional research measurement results", "description": "The linked article explains the research."}},
		}},
		map[string]any{"post": map[string]any{
			"uri":       "at://" + apiBlueskyDID + "/app.bsky.feed.post/textpost",
			"author":    map[string]any{"did": apiBlueskyDID, "handle": "example.com", "labels": []any{}},
			"record":    map[string]any{"text": "An unrelated fictional telescope project opens today.", "createdAt": now.Add(-2 * time.Hour).Format(time.RFC3339)},
			"indexedAt": now.Add(-2 * time.Hour).Format(time.RFC3339), "labels": []any{},
		}},
	}}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("User-Agent") != feeds.UserAgent {
			t.Errorf("missing shared User-Agent: %v", r.Header)
		}
		switch r.URL.Path {
		case "/xrpc/app.bsky.actor.getProfile":
			_ = json.NewEncoder(w).Encode(profile)
		case "/xrpc/app.bsky.actor.searchActors":
			_ = json.NewEncoder(w).Encode(map[string]any{"actors": []any{profile}})
		case "/xrpc/app.bsky.feed.getAuthorFeed":
			_ = json.NewEncoder(w).Encode(feed)
		default:
			t.Errorf("unexpected external path: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fixture.Close)
	return feeds.Client{HTTP: fixture.Client(), BlueskyAPI: fixture.URL, Now: func() time.Time { return now }}, calls
}

func TestBlueskySearchRequiresCreatorAndAdminAuthority(t *testing.T) {
	f := invitedFixture(t)
	client, calls := apiBlueskyClient(t)
	f.server.FeedClient = client
	_, free := planAccount(t, f, "bluesky-free", plans.Free)
	_, creator := planAccount(t, f, "bluesky-creator", plans.Creator)
	body := map[string]string{"kind": "bluesky", "query": "fictional research"}
	secureRequest(t, f.handler, nil, "POST", "/v1/sources/search", body, 401, nil)
	w := secureRequest(t, f.handler, free, "POST", "/v1/sources/search", body, 403, articleAdminHeaders)
	requirePlanResponse(t, w.Body.Bytes(), plans.CreateSources)
	secureRequest(t, f.handler, creator, "POST", "/v1/admin/source-search", body, 403, articleAdminHeaders)
	if calls.Load() != 0 {
		t.Fatal("search dispatched before capability/authority checks")
	}
	w = secureRequest(t, f.handler, creator, "POST", "/v1/sources/search", body, 200, nil)
	var result struct {
		Candidates []acquisition.Candidate `json:"candidates"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Candidates) != 1 || result.Candidates[0].Handle != "example.com" || !result.Candidates[0].Verified || result.Candidates[0].URL != domain.BlueskyProfileURL(apiBlueskyDID) || calls.Load() != 1 {
		t.Fatal("search lost stable account identity", w.Body.String(), err, calls.Load())
	}
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("directory lookup lost private cache policy", w.Header())
	}
}

func TestBlueskySearchAndPreviewShareAccountLimit(t *testing.T) {
	f := invitedFixture(t)
	client, calls := apiBlueskyClient(t)
	f.server.FeedClient = client
	_, creator := planAccount(t, f, "bluesky-limit", plans.Creator)
	for i := range api.SourcePreviewStartLimit {
		if i%2 == 0 {
			secureRequest(t, f.handler, creator, "POST", "/v1/sources/search", map[string]string{"kind": "bluesky", "query": "fictional research"}, 200, nil)
		} else {
			secureRequest(t, f.handler, creator, "POST", "/v1/sources/preview", map[string]string{"kind": "bluesky", "url": domain.BlueskyProfileURL(apiBlueskyDID)}, 200, nil)
		}
	}
	before := calls.Load()
	for _, request := range []struct {
		path string
		body map[string]string
	}{
		{"/v1/sources/search", map[string]string{"kind": "bluesky", "query": "fictional research"}},
		{"/v1/sources/preview", map[string]string{"kind": "bluesky", "url": domain.BlueskyProfileURL(apiBlueskyDID)}},
	} {
		w := secureRequest(t, f.handler, creator, "POST", request.path, request.body, 429, nil)
		if !strings.Contains(w.Body.String(), `"error":"preview_limit"`) || calls.Load() != before {
			t.Fatal("combined lookup limit dispatched work", w.Body.String(), calls.Load())
		}
	}
	// The account limit applies to neither administrator route.
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	s.FeedClient = client
	for _, path := range []string{"/v1/admin/source-search", "/v1/sources/search"} {
		for range api.SourcePreviewStartLimit + 1 {
			secureRequest(t, h, nil, "POST", path, map[string]string{"kind": "bluesky", "query": "fictional research"}, 200, articleAdminHeaders)
		}
	}
}

func TestBlueskySearchCannotOverlapPreview(t *testing.T) {
	f := invitedFixture(t)
	_, creator := planAccount(t, f, "bluesky-active", plans.Creator)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	connector := &blueskyLookupConnector{entered: entered, release: release}
	f.server.Connectors = acquisition.Registry{"bluesky": connector}
	r := httptest.NewRequest("POST", secureOrigin+"/v1/sources/search", strings.NewReader(`{"kind":"bluesky","query":"fictional research"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", secureOrigin)
	r.AddCookie(creator)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(response, r) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("search did not enter connector")
	}
	w := secureRequest(t, f.handler, creator, "POST", "/v1/sources/preview", map[string]string{"kind": "bluesky", "url": domain.BlueskyProfileURL(apiBlueskyDID)}, 429, nil)
	if !strings.Contains(w.Body.String(), `"error":"preview_limit"`) {
		t.Fatal("preview bypassed active search", w.Body.String())
	}
	unblock()
	<-done
	if response.Code != 200 {
		t.Fatal("admitted search failed", response.Body.String())
	}
}

type blueskyLookupConnector struct {
	failure error
	entered chan struct{}
	release chan struct{}
}

func (c *blueskyLookupConnector) Fetch(context.Context, domain.Source, time.Time) (feeds.FetchResult, error) {
	return feeds.FetchResult{}, c.failure
}

func (c *blueskyLookupConnector) Preview(context.Context, domain.Source, time.Time) ([]feeds.PreviewItem, error) {
	return nil, c.failure
}

func (c *blueskyLookupConnector) Search(ctx context.Context, _ string) ([]acquisition.Candidate, error) {
	if c.entered != nil {
		close(c.entered)
		select {
		case <-c.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, c.failure
}

func TestBlueskyLookupRejectsUnknownFieldsUnsupportedSearchAndUnsafeErrors(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	client, calls := apiBlueskyClient(t)
	s.FeedClient = client
	for _, input := range []struct {
		path string
		body map[string]any
	}{
		{"/v1/admin/source-search", map[string]any{"kind": "bluesky", "query": "fictional research", "unexpected": true}},
		{"/v1/admin/feed-preview", map[string]any{"kind": "bluesky", "url": domain.BlueskyProfileURL(apiBlueskyDID), "unexpected": true}},
	} {
		secureRequest(t, h, nil, "POST", input.path, input.body, 400, articleAdminHeaders)
	}
	w := secureRequest(t, h, nil, "POST", "/v1/admin/source-search", map[string]string{"kind": "website", "query": "fictional research"}, 400, articleAdminHeaders)
	if !strings.Contains(w.Body.String(), `"error":"search_unsupported"`) || calls.Load() != 0 {
		t.Fatal("unsupported search dispatched", w.Body.String(), calls.Load())
	}
	connector := &blueskyLookupConnector{}
	s.Connectors = acquisition.Registry{"bluesky": connector}
	for _, code := range []string{"account_not_found", "account_unavailable", "rate_limited", "invalid_response", "invalid_query", "body contained @private.example and https://secret.example/private"} {
		connector.failure = errors.New(code)
		for _, input := range []struct {
			path string
			body map[string]string
		}{
			{"/v1/admin/source-search", map[string]string{"kind": "bluesky", "query": "fictional research"}},
			{"/v1/admin/feed-preview", map[string]string{"kind": "bluesky", "url": domain.BlueskyProfileURL(apiBlueskyDID)}},
		} {
			w = secureRequest(t, h, nil, "POST", input.path, input.body, 400, articleAdminHeaders)
			want := code
			if strings.Contains(code, "secret.example") {
				want = "feed_preview_failed"
			}
			if !strings.Contains(w.Body.String(), `"error":"`+want+`"`) || strings.Contains(w.Body.String(), "secret.example") || strings.Contains(w.Body.String(), "@private.example") {
				t.Fatal("lookup exposed unsafe transport error", w.Body.String())
			}
		}
	}
}

func TestBlueskyPreviewFindsAndProjectsLinkedArticleWithoutPersistence(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	client, calls := apiBlueskyClient(t)
	s.FeedClient = client
	for _, input := range []map[string]any{
		{"kind": "bluesky", "url": domain.BlueskyProfileURL(apiBlueskyDID), "bluesky": map[string]string{"handle": "example.com"}},
		{"url": "https://bsky.app/profile/example.com"},
		{"kind": "bluesky", "url": domain.BlueskyProfileURL(apiBlueskyDID), "allowed_hosts": []string{"bsky.app"}},
	} {
		before := calls.Load()
		w := secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", input, 200, articleAdminHeaders)
		var result struct {
			Kind         string               `json:"kind"`
			Bluesky      domain.BlueskyConfig `json:"bluesky"`
			AllowedHosts []string             `json:"allowed_hosts"`
			Items        []struct {
				feeds.PreviewItem
				ArticleHostAllowed bool `json:"article_host_allowed"`
			} `json:"items"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Kind != "bluesky" || result.Bluesky.Handle != "example.com" || len(result.Items) != 2 || calls.Load() != before+2 {
			t.Fatal("preview lost Bluesky metadata or request bounds", w.Body.String(), err, calls.Load()-before)
		}
		if result.Items[0].URL != domain.BlueskyPostURL(apiBlueskyDID, "linkpost") || result.Items[0].LinkedURL != "https://article.example/measurements" || result.Items[0].SummaryWords == 0 || result.Items[0].PublishedAt.IsZero() {
			t.Fatal("preview lost link attribution or dates", result.Items)
		}
		_, explicitHosts := input["allowed_hosts"]
		if result.Items[0].ArticleHostAllowed == explicitHosts || result.Items[1].ArticleHostAllowed {
			t.Fatal("host allowance used a post permalink instead of linked article", result.Items)
		}
		if !explicitHosts && strings.Join(result.AllowedHosts, ",") != "article.example" {
			t.Fatal("Bluesky suggested its profile host", result.AllowedHosts)
		}
	}
	sources, _ := s.Store.Sources(context.Background())
	fetches, _ := s.Store.Fetches(context.Background())
	stories, _ := s.Store.Stories(context.Background())
	if len(sources)+len(fetches)+len(stories) != 0 {
		t.Fatal("preview persisted sources, fetches or reports")
	}
}

func TestBlueskySourceSaveAcceptsLegacyAndNewBodiesAndKeepsConfigPrivate(t *testing.T) {
	f := invitedFixture(t)
	f.server.DynamicSources = true
	body := domain.Source{Name: "Owned Bluesky fixture", Kind: "bluesky", URL: domain.BlueskyProfileURL(apiBlueskyDID), Access: "public", Enabled: true, Bluesky: &domain.BlueskyConfig{Handle: "example.com"}}
	w := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/sources", body, 200, nil)
	var saved domain.Source
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || saved.Bluesky == nil || saved.Bluesky.Handle != "example.com" {
		t.Fatal("save did not accept new optional settings", w.Body.String(), err)
	}
	sourceResearchConnection(t, f, f.aliceCookie, saved)
	body.Version, body.Kind, body.Bluesky = saved.Version, "rss", nil
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/sources/"+saved.ID, body, 400, nil)
	w = secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/sources", nil, 200, nil)
	if strings.Contains(w.Body.String(), saved.ID) || strings.Contains(w.Body.String(), `"bluesky"`) {
		t.Fatal("owned Bluesky settings leaked", w.Body.String())
	}
	body = domain.Source{Name: "Catalog Bluesky fixture", Kind: "bluesky", URL: domain.BlueskyProfileURL("did:web:other.example"), Access: "public", Enabled: true, Bluesky: &domain.BlueskyConfig{Handle: "other.example"}}
	if _, err := f.server.Store.SaveSource(context.Background(), body, 0, now); err != nil {
		t.Fatal(err)
	}
	w = secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/sources", nil, 200, nil)
	var sources []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &sources); err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		if source["name"] == body.Name && (source["bluesky"] != nil || source["url"] != nil) {
			t.Fatal("catalog Bluesky settings leaked", source)
		}
	}
	// The preceding browser release saves a discovered kind without bluesky.
	body = domain.Source{Name: "Legacy body", Kind: "bluesky", URL: domain.BlueskyProfileURL("did:web:legacy.example"), Access: "public", Enabled: true}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/sources", body, 200, nil)
}

func TestBlueskyRefreshImportsAndSuggestsCaptureHosts(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	s.DynamicSources = true
	client, calls := apiBlueskyClient(t)
	s.FeedClient = client
	ctx := context.Background()
	w := secureRequest(t, h, nil, "POST", "/v1/admin/full-article-defaults", map[string]string{"url": domain.BlueskyProfileURL(apiBlueskyDID)}, 200, articleAdminHeaders)
	if !strings.Contains(w.Body.String(), `"allowed_hosts":[]`) || strings.Contains(w.Body.String(), "bsky.app") || calls.Load() != 0 {
		t.Fatal("unsaved Bluesky defaults suggested a profile or fetched a source", w.Body.String(), calls.Load())
	}
	source, err := s.Store.SaveSource(ctx, domain.Source{Name: "Scheduled Bluesky", Kind: "bluesky", URL: domain.BlueskyProfileURL(apiBlueskyDID), Access: "public", Enabled: true, Bluesky: &domain.BlueskyConfig{Handle: "example.com"}}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	topic, err := s.Store.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Store.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 30}, 0, now); err != nil {
		t.Fatal(err)
	}
	result, err := s.RefreshSources(ctx)
	if err != nil || calls.Load() != 1 || len(result.Feeds) != 1 || result.Feeds[0].Articles != 2 {
		t.Fatal("refresh did not use default Bluesky registry", result, err, calls.Load())
	}
	fetches, err := s.Store.Fetches(ctx)
	if err != nil || len(fetches) != 1 || fetches[0].Status != "success" || fetches[0].Reports != 2 || fetches[0].SourceSnapshot.Kind != "bluesky" || fetches[0].DroppedDates == nil || *fetches[0].DroppedDates != 0 {
		t.Fatal("Bluesky fetch run did not retain import evidence", fetches, err)
	}
	stories, err := s.Store.Stories(ctx)
	if err != nil || len(stories) == 0 {
		t.Fatal("Bluesky refresh did not import reports", stories, err)
	}
	w = secureRequest(t, h, nil, "POST", "/v1/admin/full-article-defaults", map[string]string{"source_id": source.ID, "url": source.URL}, 200, articleAdminHeaders)
	if !strings.Contains(w.Body.String(), `"allowed_hosts":["article.example"]`) || strings.Contains(w.Body.String(), "bsky.app") {
		t.Fatal("saved post defaults used profile host", w.Body.String())
	}
	source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true}
	w = secureRequest(t, h, nil, "PATCH", "/v1/admin/sources/"+source.ID, source, 200, articleAdminHeaders)
	if !strings.Contains(w.Body.String(), `"allowed_hosts":["article.example"]`) {
		t.Fatal("source save did not reuse capture host suggestions", w.Body.String())
	}
}
