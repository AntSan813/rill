package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

const fullerEvidenceSettingsPath = "/v1/admin/settings/fuller-evidence"

var articleAdminHeaders = map[string]string{"X-FinalFM-Admin": "true"}

type articlePreviewTransport struct {
	calls    atomic.Int32
	body     string
	code     int
	redirect string
	deadline atomic.Int64
}

func (transport *articlePreviewTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	transport.calls.Add(1)
	if deadline, ok := r.Context().Deadline(); ok {
		transport.deadline.Store(int64(time.Until(deadline)))
	}
	if r.URL.String() != "https://feed.example/rss" {
		return nil, fmt.Errorf("fixture rejects non-feed requests")
	}
	code := transport.code
	if code == 0 {
		code = 200
	}
	headers := http.Header{"Content-Type": []string{"application/rss+xml"}}
	if transport.redirect != "" {
		headers.Set("Location", transport.redirect)
	}
	return &http.Response{StatusCode: code, Header: headers, Body: io.NopCloser(strings.NewReader(transport.body)), Request: r}, nil
}

func saveArticleSource(t *testing.T, db *store.Store, name, host, owner, access string, policy *domain.FullerEvidencePolicy) domain.Source {
	t.Helper()
	value, err := db.SaveSource(context.Background(), domain.Source{Name: name, Kind: "rss", URL: "https://" + host + "/rss", OwnerID: owner, Access: access, Enabled: true, FullerEvidence: policy}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestFullArticleSwitchDefaultsFromRecentLinksAndKeepsSourceVersioning(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	ctx := context.Background()
	source := saveArticleSource(t, s.Store, "Feed defaults", "feed.example", "", "public", nil)
	other := saveArticleSource(t, s.Store, "Other defaults", "other.example", "", "public", nil)
	for index, host := range []string{"recent-a.example", "recent-b.example", "recent-c.example", "recent-d.example", "feed.example"} {
		report := domain.Article{URL: "https://" + host + "/story", Title: "Fictional AI evidence for " + host, Publisher: source.Name, Excerpt: "A small fixture summary.", PublishedAt: now.Add(-time.Duration(index+1) * time.Hour)}
		if _, err := s.Store.ImportSource(ctx, source, nil, []domain.Article{report}, 0, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Store.ImportSource(ctx, other, nil, []domain.Article{{URL: "https://foreign.example/story", Title: "Foreign fictional AI evidence", Publisher: other.Name, Excerpt: "A foreign fixture summary.", PublishedAt: now}}, 0, now); err != nil {
		t.Fatal(err)
	}
	defaults := secureRequest(t, h, nil, "POST", "/v1/admin/full-article-defaults", map[string]string{"url": source.URL, "source_id": source.ID}, 200, articleAdminHeaders)
	var suggested struct {
		AllowedHosts   []string `json:"allowed_hosts"`
		PermissionNote string   `json:"permission_note"`
	}
	if err := json.Unmarshal(defaults.Body.Bytes(), &suggested); err != nil || strings.Join(suggested.AllowedHosts, ",") != "feed.example,recent-a.example,recent-b.example,recent-c.example" || suggested.PermissionNote != store.DefaultFullerEvidencePermissionNote {
		t.Fatal("defaults lost feed host, recency, or four-host bound", defaults.Body.String(), err)
	}
	source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true}
	w := secureRequest(t, h, nil, "PATCH", "/v1/admin/sources/"+source.ID, source, 200, articleAdminHeaders)
	var saved domain.Source
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || saved.Version != source.Version+1 || saved.FullerEvidence == nil || len(saved.FullerEvidence.AllowedHosts) != 4 || saved.FullerEvidence.PermissionNote != "" {
		t.Fatal("single switch did not retain inherited note and source version", w.Body.String(), err)
	}
	secureRequest(t, h, nil, "PATCH", "/v1/admin/sources/"+source.ID, source, 409, articleAdminHeaders)
	policy := saved.FullerEvidence
	if strings.Contains(w.Body.String(), "foreign.example") || strings.Contains(w.Body.String(), "recent-d.example") {
		t.Fatal("source switch admitted another source or a fifth host", w.Body.String())
	}
	policy.AllowedHosts, policy.PermissionNote = []string{" EXPLICIT.example "}, "A source-specific basis"
	w = secureRequest(t, h, nil, "PATCH", "/v1/admin/sources/"+saved.ID, saved, 200, articleAdminHeaders)
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || strings.Join(saved.FullerEvidence.AllowedHosts, ",") != "explicit.example" || saved.FullerEvidence.PermissionNote != "A source-specific basis" {
		t.Fatal("save expanded an explicit host list or lost custom permission", w.Body.String(), err)
	}
	replacement := secureRequest(t, h, nil, "POST", "/v1/admin/full-article-defaults", map[string]string{"url": "https://replacement.example/rss", "source_id": saved.ID}, 200, articleAdminHeaders)
	if strings.Contains(replacement.Body.String(), "recent-") || !strings.Contains(replacement.Body.String(), "replacement.example") {
		t.Fatal("replacement feed inherited hosts from prior feed", replacement.Body.String())
	}
	owned := saveArticleSource(t, s.Store, "Owned defaults", "owned.example", "private-owner", "public", nil)
	secureRequest(t, h, nil, "POST", "/v1/admin/full-article-defaults", map[string]string{"url": owned.URL, "source_id": owned.ID}, 404, articleAdminHeaders)
	unchanged, _ := s.Store.Source(ctx, saved.ID)
	if unchanged.Version != saved.Version {
		t.Fatal("defaults read saved configuration")
	}
	created := secureRequest(t, h, nil, "POST", "/v1/admin/sources", domain.Source{Name: "New one-switch source", Kind: "rss", URL: "https://new.example/rss", Access: "public", Enabled: true, FullerEvidence: &domain.FullerEvidencePolicy{Enabled: true}}, 200, articleAdminHeaders)
	if !strings.Contains(created.Body.String(), `"allowed_hosts":["new.example"]`) {
		t.Fatal("new source required a separate host or permission edit", created.Body.String())
	}
}

func TestBulkFullArticlesKeepsOwnedSourcesCustomPolicyAndNormalVersionedSaves(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	ctx := context.Background()
	plain := saveArticleSource(t, s.Store, "Plain catalog", "plain.example", "", "public", nil)
	custom := saveArticleSource(t, s.Store, "Custom catalog", "custom.example", "", "public", &domain.FullerEvidencePolicy{AllowedHosts: []string{"explicit.example"}, PermissionNote: "CUSTOM BASIS"})
	already := saveArticleSource(t, s.Store, "Enabled catalog", "enabled.example", "", "public", &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"enabled.example"}, PermissionNote: "EXISTING BASIS"})
	paid := saveArticleSource(t, s.Store, "Paid catalog", "paid.example", "", "paid", nil)
	owned := saveArticleSource(t, s.Store, "Owned source", "owned.example", "some-owner", "public", nil)
	w := secureRequest(t, h, nil, "POST", "/v1/admin/sources/full-articles", map[string]any{}, 200, articleAdminHeaders)
	var response struct {
		Results []struct {
			SourceID string         `json:"source_id"`
			Status   string         `json:"status"`
			Error    string         `json:"error"`
			Source   *domain.Source `json:"source"`
		} `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Results) != 4 {
		t.Fatal("bulk results included owner sources or omitted failures", w.Body.String(), err)
	}
	statuses := map[string]string{}
	for _, result := range response.Results {
		statuses[result.SourceID] = result.Status
		if result.SourceID == paid.ID && (result.Error == "" || result.Source != nil) {
			t.Fatal("paid source did not return an explicit failure", w.Body.String())
		}
	}
	if statuses[plain.ID] != "enabled" || statuses[custom.ID] != "enabled" || statuses[already.ID] != "unchanged" || statuses[paid.ID] != "failed" || statuses[owned.ID] != "" {
		t.Fatal("bulk action statuses changed", statuses)
	}
	for _, original := range []domain.Source{plain, custom, already, paid, owned} {
		current, err := s.Store.Source(ctx, original.ID)
		if err != nil {
			t.Fatal(err)
		}
		expected := original.Version
		if statuses[original.ID] == "enabled" {
			expected++
		}
		if current.Version != expected || current.Enabled != original.Enabled || current.URL != original.URL || current.Access != original.Access || current.OwnerID != original.OwnerID {
			t.Fatal("bulk action bypassed versioning or changed another source field", original, current)
		}
		if original.ID == custom.ID && (current.FullerEvidence.PermissionNote != "CUSTOM BASIS" || strings.Join(current.FullerEvidence.AllowedHosts, ",") != "explicit.example") {
			t.Fatal("bulk action replaced custom article policy", current)
		}
	}
	secureRequest(t, h, nil, "PATCH", "/v1/admin/sources/"+plain.ID, plain, 409, articleAdminHeaders)
	events, err := s.Store.Events(ctx, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	savedEvents := 0
	for _, event := range events {
		if event.Kind == "source_saved" {
			savedEvents++
		}
	}
	if savedEvents != 7 {
		t.Fatal("bulk action bypassed the ordinary save event", savedEvents)
	}
	secureRequest(t, h, nil, "POST", "/v1/admin/sources/full-articles", map[string]any{}, 200, articleAdminHeaders)
	current, _ := s.Store.Source(ctx, plain.ID)
	if current.Version != plain.Version+1 {
		t.Fatal("repeated bulk action rewrote enabled policy", current)
	}
}

func TestFullerEvidenceAdminSettingsAreVersionedAndInheritedNotesStayUncopied(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	w := secureRequest(t, h, nil, "GET", fullerEvidenceSettingsPath, nil, 200, articleAdminHeaders)
	var initial store.FullerEvidenceSettings
	if err := json.Unmarshal(w.Body.Bytes(), &initial); err != nil || initial.Revision != 1 || initial.PermissionNote != store.DefaultFullerEvidencePermissionNote {
		t.Fatal("default note unavailable", w.Body.String(), err)
	}
	secureRequest(t, h, nil, "PUT", fullerEvidenceSettingsPath, map[string]any{"revision": 1, "permission_note": ""}, 400, articleAdminHeaders)
	secureRequest(t, h, nil, "PUT", fullerEvidenceSettingsPath, map[string]any{"revision": 1, "permission_note": strings.Repeat("界", 501)}, 400, articleAdminHeaders)
	w = secureRequest(t, h, nil, "PUT", fullerEvidenceSettingsPath, map[string]any{"revision": 1, "permission_note": "Default edited by the administrator"}, 200, articleAdminHeaders)
	if !strings.Contains(w.Body.String(), `"revision":2`) {
		t.Fatal("default note save did not advance revision", w.Body.String())
	}
	secureRequest(t, h, nil, "PUT", fullerEvidenceSettingsPath, map[string]any{"revision": 1, "permission_note": "Stale default"}, 409, articleAdminHeaders)
	w = secureRequest(t, h, nil, "GET", fullerEvidenceSettingsPath+"/revisions", nil, 200, articleAdminHeaders)
	if !strings.Contains(w.Body.String(), `"actor_id":"local-admin"`) || !strings.Contains(w.Body.String(), "Default edited by the administrator") {
		t.Fatal("default note lost immutable administrator audit", w.Body.String())
	}
	source := saveArticleSource(t, s.Store, "Inherited note", "inherited.example", "", "public", &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"inherited.example"}})
	beforeHash := source.FullerEvidencePolicyHash()
	defaults := secureRequest(t, h, nil, "POST", "/v1/admin/full-article-defaults", map[string]string{"url": source.URL, "source_id": source.ID}, 200, articleAdminHeaders)
	if !strings.Contains(defaults.Body.String(), "Default edited by the administrator") {
		t.Fatal("empty source note did not inherit current default", defaults.Body.String())
	}
	secureRequest(t, h, nil, "PUT", fullerEvidenceSettingsPath, map[string]any{"revision": 2, "permission_note": "Later default edit"}, 200, articleAdminHeaders)
	current, _ := s.Store.Source(context.Background(), source.ID)
	if current.Version != source.Version || current.FullerEvidence.PermissionNote != "" || current.FullerEvidencePolicyHash() != beforeHash {
		t.Fatal("default edit rewrote source settings or capture policy", current)
	}
}

func previewFeedXML() string {
	var items strings.Builder
	for index := 0; index < feeds.PreviewItemLimit+2; index++ {
		content := "<p>" + strings.Repeat("article ", 180+index) + "</p>"
		fmt.Fprintf(&items, `<item><title>Fixture article %d</title><link>https://article.example/story-%d</link><description><![CDATA[<p>Short feed summary here.</p>]]></description><content:encoded><![CDATA[%s]]></content:encoded><pubDate>%s</pubDate></item>`, index, index, content, now.Add(-time.Duration(index)*time.Hour).Format(time.RFC1123Z))
	}
	return `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel>` + items.String() + `</channel></rss>`
}

func TestAdminFeedPreviewIsBoundedReadOnlyAndShowsSummaryAndInFeedBody(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	transport := &articlePreviewTransport{body: previewFeedXML()}
	s.FeedClient = feeds.Client{HTTP: &http.Client{Transport: transport, Timeout: time.Hour}, MaxItems: 1}
	writer := &countingWriter{}
	s.Producer.Text = writer
	ctx := context.Background()
	before, _ := s.Store.Events(ctx, "", "", 50)
	w := secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", map[string]any{"url": "https://feed.example/rss"}, 200, articleAdminHeaders)
	if w.Header().Get("Cache-Control") != "private, no-store" || transport.deadline.Load() <= 0 || transport.deadline.Load() > int64(feeds.FeedRequestTimeout) {
		t.Fatal("preview lost private caching or bounded transport deadline", w.Header(), transport.deadline.Load())
	}
	var response struct {
		AllowedHosts []string `json:"allowed_hosts"`
		Items        []struct {
			Title              string `json:"title"`
			Summary            string `json:"summary"`
			SummaryWords       int    `json:"summary_words"`
			FullArticleInFeed  bool   `json:"full_article_in_feed"`
			FullArticleWords   int    `json:"full_article_words"`
			ArticleHostAllowed bool   `json:"article_host_allowed"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Items) != feeds.PreviewItemLimit || response.Items[0].Title != "Fixture article 0" || response.Items[feeds.PreviewItemLimit-1].Title != fmt.Sprintf("Fixture article %d", feeds.PreviewItemLimit-1) {
		t.Fatal("preview did not use its item cap independently of acquisition limit", w.Body.String(), err)
	}
	for index, item := range response.Items {
		if item.Summary != "Short feed summary here." || item.SummaryWords != 4 || !item.FullArticleInFeed || item.FullArticleWords != 180+index || !item.ArticleHostAllowed {
			t.Fatal("preview lost original summary, in-feed article, or permitted host state", item)
		}
	}
	if strings.Join(response.AllowedHosts, ",") != "feed.example,article.example" {
		t.Fatal("preview suggestions did not include feed and article hosts", response.AllowedHosts)
	}
	w = secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", map[string]any{"url": "https://feed.example/rss", "allowed_hosts": []string{"feed.example"}}, 200, articleAdminHeaders)
	if strings.Contains(w.Body.String(), `"article_host_allowed":true`) {
		t.Fatal("preview ignored explicit host policy", w.Body.String())
	}
	for _, raw := range []string{"http://127.0.0.1/feed", "http://169.254.169.254/latest", "https://user:secret@feed.example/rss", "https://feed.example:8443/rss", "file:///feed.xml"} {
		secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", map[string]string{"url": raw}, 400, articleAdminHeaders)
	}
	secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", map[string]any{"url": "https://feed.example/rss", "allowed_hosts": []string{"*.example"}}, 400, articleAdminHeaders)
	if transport.calls.Load() != 2 || writer.calls.Load() != 0 {
		t.Fatal("preview fetched an article, dispatched a provider, or sent invalid URLs", transport.calls.Load(), writer.calls.Load())
	}
	after, _ := s.Store.Events(ctx, "", "", 50)
	sources, _ := s.Store.Sources(ctx)
	reports, _ := s.Store.Stories(ctx)
	if len(before) != len(after) || len(sources) != 0 || len(reports) != 0 {
		t.Fatal("preview persisted feed results or configuration")
	}
	transport.body = `<html>Not a feed</html>`
	secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", map[string]string{"url": "https://feed.example/rss"}, 400, articleAdminHeaders)
	transport.body = strings.Repeat("x", (2<<20)+1)
	secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", map[string]string{"url": "https://feed.example/rss"}, 400, articleAdminHeaders)
	transport.body, transport.code, transport.redirect = "", http.StatusFound, "http://127.0.0.1/private"
	redirectChecks := 0
	s.FeedClient.HTTP.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		redirectChecks++
		if acquisitionurl.Validate(r.URL.String()) != nil {
			return feeds.ErrBlockedRedirect
		}
		return nil
	}
	beforeCalls := transport.calls.Load()
	secureRequest(t, h, nil, "POST", "/v1/admin/feed-preview", map[string]string{"url": "https://feed.example/rss"}, 400, articleAdminHeaders)
	if redirectChecks != 1 || transport.calls.Load() != beforeCalls+1 {
		t.Fatal("preview bypassed the existing redirect guard", redirectChecks, transport.calls.Load())
	}
}

func TestFullArticleAdminOperationsRejectOrdinaryAccountsAndSpoofedHeaders(t *testing.T) {
	f := invitedFixture(t)
	transport := &articlePreviewTransport{body: previewFeedXML()}
	f.server.FeedClient = feeds.Client{HTTP: &http.Client{Transport: transport}}
	for _, route := range []struct {
		Method string
		Path   string
		Body   any
	}{
		{"GET", fullerEvidenceSettingsPath, nil},
		{"PUT", fullerEvidenceSettingsPath, map[string]any{"revision": 1, "permission_note": "Spoofed permission"}},
		{"GET", fullerEvidenceSettingsPath + "/revisions", nil},
		{"POST", "/v1/admin/sources/full-articles", map[string]any{}},
		{"POST", "/v1/admin/full-article-defaults", map[string]string{"url": "https://feed.example/rss"}},
		{"POST", "/v1/admin/feed-preview", map[string]string{"url": "https://feed.example/rss"}},
	} {
		secureRequest(t, f.handler, f.aliceCookie, route.Method, route.Path, route.Body, 403, articleAdminHeaders)
		secureRequest(t, f.handler, nil, route.Method, route.Path, route.Body, 401, articleAdminHeaders)
	}
	if transport.calls.Load() != 0 {
		t.Fatal("unauthorized preview reached the feed client")
	}
	admin, err := f.server.Auth.CreateAccount(context.Background(), "article-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	secureRequest(t, f.handler, cookie, "POST", "/v1/admin/feed-preview", map[string]string{"url": "https://feed.example/rss"}, 200, nil)
	secureRequest(t, f.handler, cookie, "PUT", fullerEvidenceSettingsPath, map[string]any{"revision": 1, "permission_note": "Invited administrator basis"}, 200, nil)
	history, err := f.server.Store.FullerEvidenceSettingsRevisions(context.Background())
	if err != nil || len(history) != 1 || history[0].ActorID != admin.AccountID {
		t.Fatal("invited administrator save lost account identity", history, err)
	}
	s, local := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	secureRequest(t, local, nil, "GET", fullerEvidenceSettingsPath, nil, 403, nil)
	secureRequest(t, local, nil, "POST", "/v1/admin/feed-preview", map[string]string{"url": "https://feed.example/rss"}, 403, nil)
}
