package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
)

type websitePreviewConnector struct {
	source  domain.Source
	calls   int
	fetches int
	failure error
}

func (c *websitePreviewConnector) Fetch(context.Context, domain.Source, time.Time) (feeds.FetchResult, error) {
	c.fetches++
	return feeds.FetchResult{}, nil
}

func (c *websitePreviewConnector) Preview(_ context.Context, source domain.Source, _ time.Time) ([]feeds.PreviewItem, error) {
	c.source = source
	c.calls++
	return []feeds.PreviewItem{{Title: "Local Website fixture", URL: "https://site.example/news/first"}}, c.failure
}

func TestWebsitePreviewDispatchesConfiguredPatternAndSafeErrors(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	connector := &websitePreviewConnector{}
	s.Connectors = acquisition.Registry{"website": connector}
	body := map[string]any{"url": "https://site.example/news", "kind": "website", "website": map[string]string{"link_pattern": "/news/*"}}
	w := secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", body, 200, articleAdminHeaders)
	if connector.calls != 1 || connector.fetches != 0 || connector.source.Website == nil || connector.source.Website.LinkPattern != "/news/*" || !strings.Contains(w.Body.String(), `"website":{"link_pattern":"/news/*"}`) || !strings.Contains(w.Body.String(), `"allowed_hosts":["site.example"]`) {
		t.Fatal("Website preview did not use configured connector", w.Body.String(), connector)
	}
	for _, pattern := range []string{"bad", "/news/**", "/" + strings.Repeat("a", domain.WebsiteLinkPatternLimit)} {
		body["website"] = map[string]string{"link_pattern": pattern}
		secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", body, 400, articleAdminHeaders)
	}
	if connector.calls != 1 {
		t.Fatal("invalid patterns dispatched network work")
	}
	body["website"] = map[string]string{"link_pattern": "/news/*"}
	for _, code := range []string{"no_items_found", "robots_disallowed", "robots_unavailable", "not_html", "redirect_not_allowed"} {
		connector.failure = fmt.Errorf("%s", code)
		w = secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", body, 400, articleAdminHeaders)
		if !strings.Contains(w.Body.String(), `"error":"`+code+`"`) || strings.Contains(w.Body.String(), body["url"].(string)) {
			t.Fatal("Website failure lost its safe code", w.Body.String())
		}
	}
	for _, kind := range []string{"", "rss"} {
		body["kind"] = kind
		w = secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", body, 400, articleAdminHeaders)
		if !strings.Contains(w.Body.String(), `"error":"invalid_configuration"`) {
			t.Fatal("Website settings accepted for another kind", w.Body.String())
		}
	}
}

func TestWebsiteSourceConfigurationIsPrivateAndHourlyOptionsAreAvailable(t *testing.T) {
	f := invitedFixture(t)
	s, h := f.server, f.handler
	s.DynamicSources = true
	body := domain.Source{Name: "Owned Website fixture", Kind: "website", URL: "https://site.example/news", Access: "public", Enabled: true, Website: &domain.WebsiteConfig{LinkPattern: "/news/*"}, FullerEvidence: &domain.FullerEvidencePolicy{Enabled: true}}
	w := secureRequest(t, h, f.aliceCookie, "POST", "/v1/sources", body, 200, nil)
	var saved domain.Source
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || saved.Website == nil || saved.Kind != body.Kind || saved.FullerEvidence == nil || len(saved.FullerEvidence.AllowedHosts) != 1 || saved.FullerEvidence.AllowedHosts[0] != "site.example" {
		t.Fatal("Website source lost private settings or capture defaults", w.Body.String(), err)
	}
	body.Version = saved.Version
	body.Kind, body.Website = "rss", nil
	secureRequest(t, h, f.aliceCookie, "PATCH", "/v1/sources/"+saved.ID, body, 400, nil)
	w = secureRequest(t, h, f.bobCookie, "GET", "/v1/sources", nil, 200, nil)
	if strings.Contains(w.Body.String(), saved.ID) || strings.Contains(w.Body.String(), "/news/*") {
		t.Fatal("private Website configuration leaked", w.Body.String())
	}
	w = secureRequest(t, h, f.aliceCookie, "GET", "/v1/sources/options", nil, 200, nil)
	var options struct {
		WebsiteMinimum int `json:"website_min_interval_minutes"`
		OwnedLimit     int `json:"owned_source_limit"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &options); err != nil || options.WebsiteMinimum != domain.WebsiteMinIntervalMinutes || options.OwnedLimit != domain.OwnedSourceLimit {
		t.Fatal("Website options changed shared source limits", w.Body.String(), err)
	}
	topics, err := s.Store.Topics(context.Background())
	if err != nil || len(topics) == 0 {
		t.Fatal("missing fixture topics", err)
	}
	connection := map[string]any{"version": 0, "interval_minutes": domain.WebsiteMinIntervalMinutes - 1, "enabled": true}
	path := "/v1/sources/" + saved.ID + "/topics/" + topics[0].ID
	w = secureRequest(t, h, f.aliceCookie, "PUT", path, connection, 400, nil)
	if !strings.Contains(w.Body.String(), fmt.Sprintf("at least %d minutes", domain.WebsiteMinIntervalMinutes)) {
		t.Fatal("Website interval error did not explain its floor", w.Body.String())
	}
	connection["interval_minutes"] = domain.WebsiteMinIntervalMinutes
	secureRequest(t, h, f.aliceCookie, "PUT", path, connection, 200, nil)
	// Catalog Website patterns, like their URLs, are not exposed to listeners.
	body = domain.Source{Name: "Catalog Website fixture", Kind: "website", URL: "https://catalog.example/news", Access: "public", Enabled: true, Website: &domain.WebsiteConfig{LinkPattern: "/news/*"}}
	if _, err := s.Store.SaveSource(context.Background(), body, 0, now); err != nil {
		t.Fatal(err)
	}
	w = secureRequest(t, h, f.aliceCookie, "GET", "/v1/sources", nil, 200, nil)
	if !strings.Contains(w.Body.String(), body.Name) || strings.Contains(w.Body.String(), body.URL) {
		t.Fatal("catalog Website projection leaked URL", w.Body.String())
	}
	var views []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view["name"] == body.Name && view["website"] != nil {
			t.Fatal("catalog Website pattern leaked", view)
		}
	}
}

func TestWebsiteRefreshFloorSpansTopicSchedulesAndForcedChecks(t *testing.T) {
	s, _ := setup(t, providers.DisabledSpeech{})
	s.DynamicSources = true
	ctx := context.Background()
	clock := now
	s.Now = func() time.Time { return clock }
	source, err := s.Store.SaveSource(ctx, domain.Source{Name: "Scheduled Website", Kind: "website", URL: "https://site.example/news", Access: "public", Enabled: true}, 0, clock)
	if err != nil {
		t.Fatal(err)
	}
	connector := &websitePreviewConnector{}
	s.Connectors = acquisition.Registry{"website": connector}
	addTopic := func(name string) {
		t.Helper()
		topic, err := s.Store.SaveTopic(ctx, domain.Topic{Name: name, Enabled: true}, 0, clock)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.Store.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: domain.WebsiteMinIntervalMinutes}, 0, clock)
		if err != nil {
			t.Fatal(err)
		}
	}
	addTopic("First schedule")
	if _, err = s.RefreshSources(ctx); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	addTopic("Offset schedule")
	if _, err = s.RefreshSources(ctx); err != nil {
		t.Fatal(err)
	}
	if connector.fetches != 1 {
		t.Fatal("offset topic bypassed Website source floor", connector.fetches)
	}
	clock = now.Add(time.Duration(domain.WebsiteMinIntervalMinutes) * time.Minute)
	if _, err = s.RefreshSources(ctx); err != nil {
		t.Fatal(err)
	}
	if connector.fetches != 2 {
		t.Fatal("Website source did not resume at its floor", connector.fetches)
	}
}
