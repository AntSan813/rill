package acquisition_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

const blueskyFixtureDID = "did:plc:abcdefghijklmnopqrstuvwx"

// All posts and accounts are synthetic. The fixture server is the only transport.
func blueskyFixtureFeed(count int) map[string]any {
	items := []any{}
	for i := range count {
		items = append(items, map[string]any{"post": map[string]any{
			"uri":       "at://" + blueskyFixtureDID + "/app.bsky.feed.post/" + fmt.Sprintf("post%d", i),
			"author":    map[string]any{"did": blueskyFixtureDID, "handle": "example.com", "labels": []any{}},
			"record":    map[string]any{"text": fmt.Sprintf("Fictional research report number %d provides useful results.", i), "createdAt": discoveryNow.Add(-time.Duration(i+1) * time.Minute).Format(time.RFC3339)},
			"indexedAt": discoveryNow.Add(-time.Duration(i+1) * time.Minute).Format(time.RFC3339),
			"labels":    []any{},
		}})
	}
	return map[string]any{"feed": items}
}

func blueskyFixtureProfile() map[string]any {
	return map[string]any{
		"did": blueskyFixtureDID, "handle": "example.com", "displayName": "Fictional Research",
		"description": "Fictional directory description.", "labels": []any{},
		"verification": map[string]string{"verifiedStatus": "valid"},
	}
}

type blueskyFixture struct {
	mu       sync.Mutex
	requests []*http.Request
	profile  map[string]any
	feed     map[string]any
	actors   []any
}

func newBlueskyFixture(t *testing.T) (feeds.Client, *blueskyFixture) {
	t.Helper()
	fixture := &blueskyFixture{profile: blueskyFixtureProfile(), feed: blueskyFixtureFeed(25), actors: []any{blueskyFixtureProfile()}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		fixture.requests = append(fixture.requests, r.Clone(context.Background()))
		if r.Method != http.MethodGet || r.Header.Get("User-Agent") != feeds.UserAgent || r.Header.Get("Accept") != "application/json" {
			t.Errorf("request bypassed shared feed headers: %s %v", r.Method, r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/xrpc/app.bsky.actor.getProfile":
			if r.URL.Query().Get("actor") == "missing.example" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "InvalidRequest", "message": "Profile not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(fixture.profile)
		case "/xrpc/app.bsky.actor.searchActors":
			if r.URL.Query().Get("limit") != "8" {
				t.Errorf("search lost request bound: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"actors": fixture.actors})
		case "/xrpc/app.bsky.feed.getAuthorFeed":
			if !reflect.DeepEqual(r.URL.Query(), url.Values{"actor": {blueskyFixtureDID}, "filter": {"posts_no_replies"}, "limit": {"50"}}) {
				t.Errorf("feed lost stable identity or query bounds: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(fixture.feed)
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return feeds.Client{HTTP: server.Client(), BlueskyAPI: server.URL}, fixture
}

func TestBlueskyFetchUsesStableDIDAndOneRequest(t *testing.T) {
	client, fixture := newBlueskyFixture(t)
	connector := acquisition.Bluesky{Client: client}
	source := domain.Source{Kind: "bluesky", URL: domain.BlueskyProfileURL(blueskyFixtureDID), Name: "Saved publisher", Access: "public", Bluesky: &domain.BlueskyConfig{Handle: "stale.example"}}
	result, err := connector.Fetch(context.Background(), source, discoveryNow)
	if err != nil || len(result.Reports) != feeds.DefaultMaxItems || result.DroppedDates != 0 || len(fixture.requests) != 1 {
		t.Fatalf("bounded fetch: %+v requests=%d err=%v", result, len(fixture.requests), err)
	}
	if result.Reports[0].Publisher != source.Name || result.Reports[0].URL != domain.BlueskyPostURL(blueskyFixtureDID, "post0") || result.Reports[0].Type != "post" {
		t.Fatalf("fetch lost publisher or permanent attribution: %+v", result.Reports[0])
	}
	source.URL = "https://bsky.app/profile/example.com"
	_, err = connector.Fetch(context.Background(), source, discoveryNow)
	if err == nil || err.Error() != "invalid_configuration" || len(fixture.requests) != 1 {
		t.Fatalf("invalid identity reached network: requests=%d err=%v", len(fixture.requests), err)
	}
}

func TestBlueskyInspectAndPreviewUseTwoRequests(t *testing.T) {
	for _, address := range []string{"https://bsky.app/profile/example.com", domain.BlueskyPostURL(blueskyFixtureDID, "post0")} {
		t.Run(address, func(t *testing.T) {
			client, fixture := newBlueskyFixture(t)
			client.MaxItems = 1
			connector := acquisition.Bluesky{Client: client}
			result, err := connector.Inspect(context.Background(), domain.Source{URL: address}, discoveryNow)
			if err != nil || result.Source.Kind != "bluesky" || result.Source.Access != "public" || result.Source.URL != domain.BlueskyProfileURL(blueskyFixtureDID) || result.Source.Name != "Fictional Research" || result.Source.Bluesky == nil || result.Source.Bluesky.Handle != "example.com" || len(result.Items) != feeds.PreviewItemLimit || len(fixture.requests) != 2 {
				t.Fatalf("inspection metadata or request bounds: %+v requests=%d err=%v", result, len(fixture.requests), err)
			}
			if result.Items[0].SummaryWords == 0 || result.Items[0].PublishedAt.IsZero() || result.Items[0].URL != domain.BlueskyPostURL(blueskyFixtureDID, "post0") {
				t.Fatalf("preview lost report metadata: %+v", result.Items[0])
			}
			items, err := connector.Preview(context.Background(), result.Source, discoveryNow)
			if err != nil || !reflect.DeepEqual(items, result.Items) || len(fixture.requests) != 4 {
				t.Fatalf("preview diverged from inspection: %+v requests=%d err=%v", items, len(fixture.requests), err)
			}
		})
	}
}

func TestBlueskySearchRequestBoundsAndFallback(t *testing.T) {
	for _, test := range []struct {
		query string
		paths []string
	}{
		{"fictional research", []string{"/xrpc/app.bsky.actor.searchActors"}},
		{"@example.com", []string{"/xrpc/app.bsky.actor.getProfile"}},
		{"https://bsky.app/profile/example.com/post/post0", []string{"/xrpc/app.bsky.actor.getProfile"}},
		{"missing.example", []string{"/xrpc/app.bsky.actor.getProfile", "/xrpc/app.bsky.actor.searchActors"}},
	} {
		t.Run(test.query, func(t *testing.T) {
			client, fixture := newBlueskyFixture(t)
			result, err := (acquisition.Bluesky{Client: client}).Search(context.Background(), test.query)
			paths := []string{}
			for _, request := range fixture.requests {
				paths = append(paths, request.URL.Path)
			}
			if err != nil || len(result) != 1 || !reflect.DeepEqual(paths, test.paths) || result[0].Kind != "bluesky" || result[0].URL != domain.BlueskyProfileURL(blueskyFixtureDID) || result[0].Handle != "example.com" || !result[0].Verified {
				t.Fatalf("search=%+v paths=%v err=%v", result, paths, err)
			}
			if len(paths) == 2 && fixture.requests[1].URL.Query().Get("q") != test.query {
				t.Fatalf("fallback changed query: %s", fixture.requests[1].URL)
			}
		})
	}
}

func TestBlueskySearchAndInspectRefuseLabelledAccounts(t *testing.T) {
	for _, operation := range []string{"search", "inspect"} {
		t.Run(operation, func(t *testing.T) {
			client, fixture := newBlueskyFixture(t)
			fixture.profile["labels"] = []any{map[string]string{"val": "!no-unauthenticated"}}
			connector := acquisition.Bluesky{Client: client}
			var err error
			if operation == "search" {
				_, err = connector.Search(context.Background(), "@example.com")
			} else {
				_, err = connector.Inspect(context.Background(), domain.Source{URL: "https://bsky.app/profile/example.com"}, discoveryNow)
			}
			if err == nil || err.Error() != "account_unavailable" || len(fixture.requests) != 1 {
				t.Fatalf("labelled account read its feed: requests=%d err=%v", len(fixture.requests), err)
			}
		})
	}
}

func TestBlueskyInspectEmptyAccountRemainsUsable(t *testing.T) {
	client, fixture := newBlueskyFixture(t)
	fixture.feed = blueskyFixtureFeed(0)
	fixture.profile["displayName"] = ""
	result, err := (acquisition.Bluesky{Client: client}).Inspect(context.Background(), domain.Source{URL: "https://bsky.app/profile/example.com"}, discoveryNow)
	if err != nil || result.Source.Name != "example.com" || result.Items == nil || len(result.Items) != 0 || len(fixture.requests) != 2 {
		t.Fatalf("empty account became unavailable: %+v requests=%d err=%v", result, len(fixture.requests), err)
	}
	if err := result.Source.Validate(); err != nil {
		t.Fatalf("empty account cannot be saved: %v", err)
	}
}

func TestBlueskySearchBoundsCleanedMetadataAndEmptyResults(t *testing.T) {
	client, fixture := newBlueskyFixture(t)
	fixture.profile["displayName"] = strings.Repeat("界", domain.SourceNameLimit)
	fixture.profile["description"] = strings.Repeat("界", feeds.BlueskyDescriptionRunes+1)
	result, err := (acquisition.Bluesky{Client: client}).Search(context.Background(), "@example.com")
	if err != nil || len(result) != 1 || len(result[0].Name) > domain.SourceNameLimit || !utf8.ValidString(result[0].Name) || len([]rune(result[0].Description)) != feeds.BlueskyDescriptionRunes {
		t.Fatalf("metadata violated source bounds: %+v %v", result, err)
	}
	fixture.actors = []any{}
	result, err = (acquisition.Bluesky{Client: client}).Search(context.Background(), "no matching accounts")
	if err != nil || result == nil || len(result) != 0 {
		t.Fatalf("empty directory result: %+v %v", result, err)
	}
	before := len(fixture.requests)
	_, err = (acquisition.Bluesky{Client: client}).Search(context.Background(), strings.Repeat("x", 101))
	if err == nil || err.Error() != "invalid_query" || len(fixture.requests) != before {
		t.Fatalf("invalid query reached transport: %d %v", len(fixture.requests), err)
	}
}

func TestDiscoverBlueskyRoutesBeforePageRequest(t *testing.T) {
	client, fixture := newBlueskyFixture(t)
	result, err := acquisition.Discover(context.Background(), client, "https://bsky.app/profile/example.com", discoveryNow)
	if err != nil || result.Source.Kind != "bluesky" || result.Source.URL != domain.BlueskyProfileURL(blueskyFixtureDID) || len(fixture.requests) != 2 {
		t.Fatalf("Bluesky discovery=%+v requests=%d err=%v", result, len(fixture.requests), err)
	}
	for _, request := range fixture.requests {
		if request.URL.Hostname() == "bsky.app" || !strings.HasPrefix(request.URL.Path, "/xrpc/") {
			t.Fatalf("discovery fetched the profile page: %s", request.URL)
		}
	}
}
