package feeds

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
)

const blueskyTestDID = "did:plc:aaaaaaaaaaaaaaaaaaaaaaaa"

var blueskyTestNow = time.Date(2026, 10, 22, 20, 0, 0, 0, time.UTC)

func blueskyFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/bluesky/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func blueskyTestSource() domain.Source {
	return domain.Source{ID: "test-sky", Name: "Synthetic News", Kind: "bluesky", URL: domain.BlueskyProfileURL(blueskyTestDID), Access: "public", OwnerID: "owner"}
}

func TestBlueskyActorAndQuery(t *testing.T) {
	for _, test := range []struct {
		input, actor string
		explicit     bool
	}{
		{" @news.example ", "news.example", true},
		{"news.example", "news.example", true},
		{blueskyTestDID, blueskyTestDID, true},
		{"did:web:news.example", "did:web:news.example", true},
		{"https://bsky.app/profile/news.example", "news.example", true},
		{"https://bsky.app/profile/" + blueskyTestDID + "/post/123", blueskyTestDID, true},
		{"https://bsky.app/profile/news.example/rss", "news.example", true},
		{" synthetic news ", "synthetic news", false},
		{"https://other.example/profile/news.example", "https://other.example/profile/news.example", false},
		{"https://bsky.app.evil.example/profile/news.example", "https://bsky.app.evil.example/profile/news.example", false},
		{"https://user@bsky.app/profile/news.example", "https://user@bsky.app/profile/news.example", false},
	} {
		t.Run(test.input, func(t *testing.T) {
			actor, explicit := BlueskyActor(test.input)
			if actor != test.actor || explicit != test.explicit {
				t.Fatalf("got (%q, %v), want (%q, %v)", actor, explicit, test.actor, test.explicit)
			}
		})
	}
	for _, query := range []string{"", " ", strings.Repeat("x", BlueskyQueryRunes+1), string([]byte{0xff})} {
		if err := ValidateBlueskyQuery(query); !errors.Is(err, ErrBlueskyInvalidQuery) {
			t.Fatalf("query %q: %v", query, err)
		}
	}
	longHandle := strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + ".example"
	for _, query := range []string{longHandle, "https://bsky.app/profile/" + longHandle, strings.Repeat("界", BlueskyQueryRunes)} {
		if err := ValidateBlueskyQuery(query); err != nil {
			t.Fatalf("valid query %q: %v", query, err)
		}
	}
}

func blueskyTestFacet(start, end int, uri string) blueskyFacet {
	var result blueskyFacet
	result.Index.Start, result.Index.End = start, end
	result.Features = append(result.Features, struct {
		Type string `json:"$type"`
		URI  string `json:"uri"`
	}{"app.bsky.richtext.facet#link", uri})
	return result
}

func TestBlueskyPostText(t *testing.T) {
	for _, test := range []struct {
		name, text, want string
		facets           []blueskyFacet
	}{
		{"link removed", "A new feature example.com/fea... is ready", "A new feature is ready", []blueskyFacet{blueskyTestFacet(14, 32, "https://example.com/feature")}},
		{"UTF8 byte offsets", "Café 界 example.com/x rest", "Café 界 rest", []blueskyFacet{blueskyTestFacet(len("Café 界 "), len("Café 界 example.com/x"), "https://example.com/x")}},
		{"out of range", "hello world", "hello world", []blueskyFacet{blueskyTestFacet(-1, 2, "https://example.com/x"), blueskyTestFacet(3, 99, "https://example.com/x")}},
		{"overlapping", "alpha beta gamma", "alpha beta gamma", []blueskyFacet{blueskyTestFacet(6, 10, "https://example.com/x"), blueskyTestFacet(8, 12, "https://example.com/y")}},
		{"nested overlapping", "alpha beta gamma", "alpha beta gamma", []blueskyFacet{blueskyTestFacet(0, 14, "https://example.com/x"), blueskyTestFacet(5, 7, "https://example.com/y"), blueskyTestFacet(9, 11, "https://example.com/z")}},
		{"mid rune", "Café world", "Café world", []blueskyFacet{blueskyTestFacet(4, 6, "https://example.com/x"), blueskyTestFacet(0, 4, "https://example.com/y")}},
		{"adjacent links", "one xx yy end", "one end", []blueskyFacet{blueskyTestFacet(4, 6, "https://example.com/x"), blueskyTestFacet(7, 9, "https://example.com/y")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if result := postText(blueskyRecord{Text: test.text, Facets: test.facets}); result != test.want {
				t.Fatalf("got %q, want %q", result, test.want)
			}
		})
	}
}

func blueskyTestEmbed(t *testing.T, body string) blueskyEmbed {
	t.Helper()
	var embed blueskyEmbed
	if err := json.Unmarshal([]byte(body), &embed); err != nil {
		t.Fatal(err)
	}
	return embed
}

func TestBlueskyPostLinkPrecedenceAndSafety(t *testing.T) {
	card := `{"$type":"app.bsky.embed.external#view","external":{"uri":"https://example.com/card?utm_source=sky","title":"Card title","description":"Card description"}}`
	quote := `{"$type":"app.bsky.embed.record#view","record":{"$type":"app.bsky.embed.record#viewRecord","author":{"handle":"author.example"},"value":{"text":"Quoted news","facets":[{"features":[{"$type":"app.bsky.richtext.facet#link","uri":"https://example.com/quoted-facet"}]}]},"embeds":[` + card + `]}}`
	for _, test := range []struct {
		name, embed, facet, uri, title string
	}{
		{"own card before facet", card, "https://example.com/facet", "https://example.com/card", "Card title"},
		{"own facet before quoted card", quote, "https://example.com/facet", "https://example.com/facet", ""},
		{"quoted card before quoted facet", quote, "", "https://example.com/card", "Card title"},
		{"quoted facet", strings.Replace(quote, `"embeds":[`+card+`]`, `"embeds":[]`, 1), "", "https://example.com/quoted-facet", ""},
		{"own media card", `{"$type":"app.bsky.embed.recordWithMedia#view","record":{"record":{"$type":"app.bsky.embed.record#viewRecord","author":{"handle":"author.example"}}},"media":` + card + `}`, "https://example.com/facet", "https://example.com/card", "Card title"},
		{"Bluesky card ignored", strings.Replace(card, "https://example.com/card?utm_source=sky", "https://bsky.app/profile/author.example", 1), "https://example.com/facet", "https://example.com/facet", ""},
		{"Bluesky facet ignored", `{}`, "https://bsky.app/profile/author.example/post/123", "", ""},
		{"private IP ignored", `{}`, "http://192.168.1.9/private", "", ""},
		{"credential link ignored", `{}`, "https://user:password@example.com/private", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := blueskyRecord{}
			if test.facet != "" {
				record.Facets = []blueskyFacet{blueskyTestFacet(0, 1, test.facet)}
			}
			uri, title, _ := postLink(record, blueskyTestEmbed(t, test.embed))
			if uri != test.uri || title != test.title {
				t.Fatalf("got (%q, %q), want (%q, %q)", uri, title, test.uri, test.title)
			}
		})
	}
}

func TestBlueskyHeadline(t *testing.T) {
	for _, test := range []struct{ text, want string }{
		{"First complete sentence. A second sentence follows.", "First complete sentence."},
		{"A short useful heading", "A short useful heading"},
		{strings.Repeat("word ", 35), strings.TrimSpace(strings.Repeat("word ", 24)) + "…"},
	} {
		if got := headline(test.text); got != test.want {
			t.Fatalf("headline = %q, want %q", got, test.want)
		}
	}
}

func TestBlueskyReportsSyntheticShapes(t *testing.T) {
	body, source := blueskyFixture(t, "feed"), blueskyTestSource()
	result, err := BlueskyReports(body, source, blueskyTestNow, DefaultMaxItems)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Reports) != 7 || result.DroppedDates != 0 {
		t.Fatalf("got %d reports, %d dropped dates", len(result.Reports), result.DroppedDates)
	}
	want := []struct{ key, title, excerpt, linked, published string }{
		{"future", "A future client clock cannot promote this post.", "A future client clock cannot promote this post.", "", "2026-10-22T18:00:02Z"},
		{"emptyquote", "An independent team publishes useful results.", "Quoting @reporter.example: An independent team publishes useful results.\n\nLinked article (example.com)", "https://example.com/results", "2026-10-22T17:00:00Z"},
		{"media", "Media article title", "A useful second perspective on this release.\n\nQuoting @reporter.example: A software team announces a useful feature.\n\nLinked article (example.com): Media article title. A synthetic media description.", "https://example.com/media", "2026-10-22T16:00:00Z"},
		{"text", "Local developers release a small useful tool.", "Local developers release a small useful tool. More context follows.", "", "2026-10-22T15:00:00Z"},
		{"quote", "Workspace controls launch", "A useful change for software teams.\n\nQuoting @reporter.example: Example introduces shared workspace controls.\n\nLinked article (example.com): Workspace controls launch. Teams gain a shared setting.", "https://example.com/workspace", "2026-10-22T14:00:00Z"},
		{"image", "Café builders publish a useful new tool.", "Café builders publish a useful new tool.\n\nLinked article (example.com)", "https://example.com/image", "2026-10-22T13:00:00Z"},
		{"link", "Example tool launches", "A new example tool helps readers.\n\nLinked article (example.com): Example tool launches. A synthetic link-card description.", "https://www.example.com/tool", "2026-10-22T12:00:00Z"},
	}
	for i, expected := range want {
		report := result.Reports[i]
		if report.Type != "post" || report.Publisher != source.Name || report.AcquisitionScope != source.OwnerID || report.URL != domain.BlueskyPostURL(blueskyTestDID, expected.key) || report.Title != expected.title || report.Excerpt != expected.excerpt || report.LinkedURL != expected.linked || report.PublishedAt.Format(time.RFC3339) != expected.published {
			t.Errorf("%s: report = %+v", expected.key, report)
		}
	}
	again, err := BlueskyReports(body, source, blueskyTestNow, DefaultMaxItems)
	if err != nil {
		t.Fatal(err)
	}
	firstJSON, _ := json.Marshal(result)
	secondJSON, _ := json.Marshal(again)
	if !bytes.Equal(firstJSON, secondJSON) {
		t.Fatal("same immutable feed produced different report JSON")
	}
}

func TestBlueskyReportLimitAndLateAccountOptOut(t *testing.T) {
	var fixture struct{ Feed []blueskyFeedPost }
	if err := json.Unmarshal(blueskyFixture(t, "feed"), &fixture); err != nil {
		t.Fatal(err)
	}
	base := fixture.Feed[3]
	fixture.Feed = nil
	for i := 0; i < DefaultMaxItems+6; i++ {
		item := base
		item.Post.URI = "at://" + blueskyTestDID + "/app.bsky.feed.post/" + fmt.Sprint(i)
		item.Post.Record.CreatedAt = blueskyTestNow.Add(-time.Duration(i+1) * time.Minute).Format(time.RFC3339)
		item.Post.IndexedAt = item.Post.Record.CreatedAt
		fixture.Feed = append(fixture.Feed, item)
	}
	body, _ := json.Marshal(fixture)
	result, err := BlueskyReports(body, blueskyTestSource(), blueskyTestNow, 0)
	if err != nil || len(result.Reports) != DefaultMaxItems {
		t.Fatalf("default batch = %d, %v", len(result.Reports), err)
	}
	for i, report := range result.Reports {
		if report.URL != domain.BlueskyPostURL(blueskyTestDID, fmt.Sprint(i)) {
			t.Fatalf("report %d is out of order: %s", i, report.URL)
		}
	}
	fixture.Feed[len(fixture.Feed)-1].Post.Author.Labels = []blueskyLabel{{Value: "!no-unauthenticated"}}
	body, _ = json.Marshal(fixture)
	result, err = BlueskyReports(body, blueskyTestSource(), blueskyTestNow, 1)
	if !errors.Is(err, ErrBlueskyAccountUnavailable) || len(result.Reports) != 0 {
		t.Fatalf("late opt-out = %+v, %v", result, err)
	}
}

func TestBlueskyReportsRejectUnavailableQuotes(t *testing.T) {
	for _, shape := range []string{"record", "recordWithMedia"} {
		for _, test := range []struct {
			name, authorLabels, postLabels string
			want                           int
		}{
			{"available", `[]`, `[]`, 1},
			{"bot author", `[{"val":"bot"}]`, `[]`, 1},
			{"author opts out", `[{"val":"bot"},{"val":"!no-unauthenticated"}]`, `[]`, 0},
			{"labelled record", `[]`, `[{"val":"sexual"}]`, 0},
			{"unknown record label", `[]`, `[{"val":"unknown"}]`, 0},
		} {
			t.Run(shape+"/"+test.name, func(t *testing.T) {
				quote := `{"$type":"app.bsky.embed.record#viewRecord","author":{"handle":"quoted.example","labels":` + test.authorLabels + `},"labels":` + test.postLabels + `,"value":{"text":"Quoted evidence must respect its author."}}`
				embed := `{"$type":"app.bsky.embed.record#view","record":` + quote + `}`
				if shape == "recordWithMedia" {
					embed = `{"$type":"app.bsky.embed.recordWithMedia#view","record":` + embed + `,"media":{"$type":"app.bsky.embed.external#view","external":{"uri":"https://example.com/own-article","title":"Own card must not bypass a rejected quote"}}}`
				}
				body := []byte(`{"feed":[{"post":{"uri":"at://` + blueskyTestDID + `/app.bsky.feed.post/quote","author":{"did":"` + blueskyTestDID + `","handle":"news.example"},"record":{"text":"Enough independent text to otherwise survive.","createdAt":"2026-10-22T12:00:00Z","facets":[{"features":[{"$type":"app.bsky.richtext.facet#link","uri":"https://example.com/own-article"}]}]},"indexedAt":"2026-10-22T12:00:00Z","embed":` + embed + `}}]}`)
				result, err := BlueskyReports(body, blueskyTestSource(), blueskyTestNow, DefaultMaxItems)
				if err != nil || len(result.Reports) != test.want {
					t.Fatalf("got %d reports, %v; want %d", len(result.Reports), err, test.want)
				}
			})
		}
	}
}

func TestBlueskyReportsCardlessLinkOnly(t *testing.T) {
	for _, image := range []bool{false, true} {
		for _, test := range []struct{ name, address, title string }{
			{"clean path", "https://www.example.com/news/new_tool-launch?utm_source=sky&query=hidden#fragment", "example.com news new tool launch"},
			{"host only", "https://www.example.com/?query=hidden", "example.com"},
			{"bounded unicode", "https://example.com/" + strings.Repeat("界", 150), "example.com " + strings.Repeat("界", 108)},
		} {
			t.Run(fmt.Sprintf("image=%t/%s", image, test.name), func(t *testing.T) {
				var item blueskyFeedPost
				item.Post.URI = "at://" + blueskyTestDID + "/app.bsky.feed.post/linkonly"
				item.Post.Author.DID, item.Post.Author.Handle = blueskyTestDID, "news.example"
				item.Post.Record = blueskyRecord{
					Text: "example.com/story...", CreatedAt: "2026-10-22T12:00:00Z",
					Facets: []blueskyFacet{blueskyTestFacet(0, len("example.com/story..."), test.address)},
				}
				item.Post.IndexedAt = item.Post.Record.CreatedAt
				if image {
					item.Post.Embed = blueskyTestEmbed(t, `{"$type":"app.bsky.embed.images#view","images":[]}`)
				}
				body, err := json.Marshal(struct {
					Feed []blueskyFeedPost `json:"feed"`
				}{[]blueskyFeedPost{item}})
				if err != nil {
					t.Fatal(err)
				}
				result, err := BlueskyReports(body, blueskyTestSource(), blueskyTestNow, DefaultMaxItems)
				if err != nil || len(result.Reports) != 1 {
					t.Fatalf("link-only post disappeared: %+v, %v", result, err)
				}
				report := result.Reports[0]
				linked, err := domain.CanonicalURL(test.address)
				if err != nil || report.LinkedURL != linked || report.Title != test.title || !utf8.ValidString(report.Title) || utf8.RuneCountInString(report.Title) > BlueskyTitleRunes || report.Excerpt != "Linked article (example.com)" {
					t.Fatalf("unexpected address fallback: %+v, %v", report, err)
				}
				again, err := BlueskyReports(body, blueskyTestSource(), blueskyTestNow, DefaultMaxItems)
				if err != nil || !reflect.DeepEqual(result, again) {
					t.Fatalf("unchanged link-only post is unstable: %+v, %v", again, err)
				}
			})
		}
	}
}

func TestBlueskyProfilesAndCandidates(t *testing.T) {
	profile, err := BlueskyProfile(blueskyFixture(t, "profile"))
	if err != nil || profile.DID != blueskyTestDID || profile.Handle != "account0.example" || !profile.Verified || profile.Bot {
		t.Fatalf("profile = %+v, %v", profile, err)
	}
	candidates, err := BlueskyCandidates(blueskyFixture(t, "actors"))
	if err != nil || len(candidates) != 3 {
		t.Fatalf("candidates = %+v, %v", candidates, err)
	}
	if !candidates[0].Verified || !candidates[1].Bot || candidates[2].Handle != "account4.example" {
		t.Fatalf("candidate filtering = %+v", candidates)
	}
	for _, label := range []string{"!no-unauthenticated", "sexual", "unknown"} {
		body := []byte(`{"did":"` + blueskyTestDID + `","handle":"news.example","labels":[{"val":"` + label + `"}]}`)
		if _, err := BlueskyProfile(body); !errors.Is(err, ErrBlueskyAccountUnavailable) {
			t.Fatalf("label %q: %v", label, err)
		}
	}
	for _, body := range [][]byte{[]byte(`{`), []byte(`{}`), []byte(`null`)} {
		if _, err := BlueskyProfile(body); !errors.Is(err, ErrBlueskyInvalidResponse) {
			t.Fatalf("invalid profile %q: %v", body, err)
		}
		if _, err := BlueskyCandidates(body); !errors.Is(err, ErrBlueskyInvalidResponse) {
			t.Fatalf("invalid candidates %q: %v", body, err)
		}
		if _, err := BlueskyReports(body, blueskyTestSource(), blueskyTestNow, 20); !errors.Is(err, ErrBlueskyInvalidResponse) {
			t.Fatalf("invalid feed %q: %v", body, err)
		}
	}
}

func TestBlueskyErrorMapping(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		want   string
	}{
		{400, `{"error":"InvalidRequest","message":"Profile not found"}`, "account_not_found"},
		{400, `{"error":"AccountTakedown"}`, "account_unavailable"},
		{403, `{"error":"AccountDeactivated"}`, "account_unavailable"},
		{429, `{"error":"RateLimitExceeded"}`, "rate_limited"},
		{503, `{"error":"Unavailable"}`, "http_503"},
		{500, `not JSON`, "invalid_response"},
	} {
		if err := BlueskyError(test.status, []byte(test.body)); err == nil || err.Error() != test.want {
			t.Fatalf("status %d: %v, want %s", test.status, err, test.want)
		}
	}
}

func resetBlueskyPause(t *testing.T) {
	t.Helper()
	blueskyPauseMu.Lock()
	blueskyPausedUntil = time.Time{}
	blueskyPauseMu.Unlock()
	t.Cleanup(func() {
		blueskyPauseMu.Lock()
		blueskyPausedUntil = time.Time{}
		blueskyPauseMu.Unlock()
	})
}

func TestBlueskyRequestBoundaries(t *testing.T) {
	for _, test := range []struct {
		name, contentType, body string
		status                  int
		want                    error
	}{
		{"JSON charset accepted", "application/json; charset=utf-8", `{"actors":[]}`, 200, nil},
		{"wrong type", "text/html", `{"actors":[]}`, 200, ErrBlueskyInvalidResponse},
		{"malformed JSON", "application/json", `{`, 200, ErrBlueskyInvalidResponse},
		{"oversized", "application/json", strings.Repeat(" ", BlueskyResponseLimit+1), 200, ErrTooLarge},
		{"not found", "application/json", `{"error":"InvalidRequest","message":"Profile not found"}`, 400, ErrBlueskyAccountNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			resetBlueskyPause(t)
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path != "/xrpc/app.bsky.actor.searchActors" || r.URL.Query().Get("q") != "synthetic news" || r.URL.Query().Get("limit") != "8" || r.Header.Get("Accept") != "application/json" || r.Header.Get("User-Agent") != UserAgent {
					t.Errorf("unexpected request: %s %v", r.URL, r.Header)
				}
				w.Header().Set("Content-Type", test.contentType)
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			client := Client{HTTP: server.Client(), BlueskyAPI: server.URL}
			_, err := client.BlueskySearch(context.Background(), " synthetic news ")
			if !errors.Is(err, test.want) || requests.Load() != 1 {
				t.Fatalf("requests=%d err=%v, want %v", requests.Load(), err, test.want)
			}
		})
	}
}

func TestBlueskyRequestsRejectRedirects(t *testing.T) {
	resetBlueskyPause(t)
	for _, endpoint := range []struct {
		name    string
		request func(Client) ([]byte, error)
	}{
		{"search", func(c Client) ([]byte, error) { return c.BlueskySearch(context.Background(), "news") }},
		{"handle resolution", func(c Client) ([]byte, error) { return c.BlueskyProfileOf(context.Background(), "news.example") }},
		{"poll", func(c Client) ([]byte, error) { return c.BlueskyAuthorFeed(context.Background(), blueskyTestDID) }},
	} {
		for _, otherHost := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/other-host=%t", endpoint.name, otherHost), func(t *testing.T) {
				var initial, redirected atomic.Int32
				target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					redirected.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{}`))
				}))
				defer target.Close()
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/redirected" {
						redirected.Add(1)
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(`{}`))
						return
					}
					initial.Add(1)
					location := "/redirected"
					if otherHost {
						location = strings.Replace(target.URL, "127.0.0.1", "localhost", 1) + location
					}
					http.Redirect(w, r, location, http.StatusFound)
				}))
				defer server.Close()
				_, err := endpoint.request(Client{HTTP: server.Client(), BlueskyAPI: server.URL})
				if !errors.Is(err, ErrBlockedRedirect) || initial.Load() != 1 || redirected.Load() != 0 {
					t.Fatalf("fixed endpoint followed redirect: initial=%d redirected=%d err=%v", initial.Load(), redirected.Load(), err)
				}
			})
		}
	}
}

func TestBlueskyRateLimitPauseAcrossClientsAndExpiry(t *testing.T) {
	for _, test := range []struct {
		name    string
		headers http.Header
		pause   time.Duration
	}{
		{"default", nil, BlueskyRateLimitPause},
		{"retry seconds", http.Header{"Retry-After": {"90"}}, 90 * time.Second},
		{"retry date", http.Header{"Retry-After": {blueskyTestNow.Add(2 * time.Minute).Format(http.TimeFormat)}}, 2 * time.Minute},
		{"reset Unix time", http.Header{"Ratelimit-Reset": {fmt.Sprint(blueskyTestNow.Add(3 * time.Minute).Unix())}}, 3 * time.Minute},
		{"capped seconds", http.Header{"Retry-After": {"9999999999"}}, BlueskyRateLimitMaxPause},
		{"overflow seconds", http.Header{"Retry-After": {"999999999999999999999999999999999"}}, BlueskyRateLimitMaxPause},
		{"capped reset", http.Header{"Ratelimit-Reset": {fmt.Sprint(blueskyTestNow.Add(24 * time.Hour).Unix())}}, BlueskyRateLimitMaxPause},
		{"maximum Unix seconds", http.Header{"Ratelimit-Reset": {"9223372036854775807"}}, BlueskyRateLimitMaxPause},
		{"invalid retry falls back to reset", http.Header{"Retry-After": {"invalid"}, "Ratelimit-Reset": {fmt.Sprint(blueskyTestNow.Add(3 * time.Minute).Unix())}}, 3 * time.Minute},
	} {
		t.Run(test.name, func(t *testing.T) {
			resetBlueskyPause(t)
			now := blueskyTestNow
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) == 1 {
					for key, values := range test.headers {
						w.Header()[key] = values
					}
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"error":"RateLimitExceeded"}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"actors":[]}`))
			}))
			defer server.Close()
			client := Client{HTTP: server.Client(), BlueskyAPI: server.URL, Now: func() time.Time { return now }}
			if _, err := client.BlueskySearch(context.Background(), "news"); !errors.Is(err, ErrBlueskyRateLimited) {
				t.Fatal(err)
			}
			now = now.Add(test.pause - time.Second)
			other := client
			if _, err := other.BlueskyProfileOf(context.Background(), "news.example"); !errors.Is(err, ErrBlueskyRateLimited) || requests.Load() != 1 {
				t.Fatalf("paused call sent a request: %d, %v", requests.Load(), err)
			}
			now = now.Add(time.Second)
			if _, err := client.BlueskySearch(context.Background(), "news"); err != nil || requests.Load() != 2 {
				t.Fatalf("expired pause did not resume: %d, %v", requests.Load(), err)
			}
		})
	}
}

func TestBlueskyRequestWrapperQueries(t *testing.T) {
	resetBlueskyPause(t)
	want := map[string]map[string][]string{
		"/xrpc/app.bsky.actor.getProfile":   {"actor": {"news.example"}},
		"/xrpc/app.bsky.feed.getAuthorFeed": {"actor": {blueskyTestDID}, "limit": {"50"}, "filter": {"posts_no_replies"}},
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if !reflect.DeepEqual(map[string][]string(r.URL.Query()), want[r.URL.Path]) || r.Header.Get("User-Agent") != UserAgent {
			t.Errorf("unexpected request: %s %v", r.URL, r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), BlueskyAPI: server.URL}
	if _, err := client.BlueskyProfileOf(context.Background(), "news.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.BlueskyAuthorFeed(context.Background(), blueskyTestDID); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d", requests.Load())
	}
	if _, err := client.BlueskySearch(context.Background(), strings.Repeat("x", BlueskyQueryRunes+1)); !errors.Is(err, ErrBlueskyInvalidQuery) || requests.Load() != 2 {
		t.Fatalf("invalid query made request: %d %v", requests.Load(), err)
	}
}
