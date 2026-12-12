package acquisition_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/store"
)

type websiteMemoryLinks struct {
	rows             map[string]map[string]domain.WebsiteLink
	reads, saves     int
	readErr, saveErr error
}

func (cache *websiteMemoryLinks) WebsiteLinks(_ context.Context, sourceID, listingURL string, currentURLs []string) (map[string]domain.WebsiteLink, bool, error) {
	cache.reads++
	result := map[string]domain.WebsiteLink{}
	rows := cache.rows[sourceID+"\x00"+listingURL]
	for _, key := range currentURLs {
		if link, exists := rows[key]; exists {
			result[key] = link
		}
	}
	return result, len(rows) != 0, cache.readErr
}

func (cache *websiteMemoryLinks) SaveWebsiteLinks(_ context.Context, sourceID, listingURL string, links []domain.WebsiteLink) error {
	cache.saves++
	if cache.saveErr != nil {
		return cache.saveErr
	}
	if cache.rows == nil {
		cache.rows = map[string]map[string]domain.WebsiteLink{}
	}
	key := sourceID + "\x00" + listingURL
	if cache.rows[key] == nil {
		cache.rows[key] = map[string]domain.WebsiteLink{}
	}
	for _, link := range links {
		cache.rows[key][link.URL] = link
	}
	return nil
}

func (cache *websiteMemoryLinks) listing(source domain.Source) map[string]domain.WebsiteLink {
	return cache.rows[source.ID+"\x00"+source.URL]
}

type websiteFixture struct {
	client     feeds.Client
	listing    string
	robots     string
	pages      map[string]discoveryResponse
	retryAfter map[string]string
	calls      map[string]int
	now        time.Time
}

func newWebsiteFixture(t *testing.T, count int) *websiteFixture {
	t.Helper()
	fixture := &websiteFixture{listing: websiteListing(count), robots: "User-agent: *\nAllow: /\n", pages: map[string]discoveryResponse{}, retryAfter: map[string]string{}, calls: map[string]int{}, now: discoveryNow}
	fixture.client = feeds.Client{Now: func() time.Time { return fixture.now }, ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: richerTransport(func(request *http.Request) (*http.Response, error) {
		path := request.URL.Path
		fixture.calls[path]++
		entry := discoveryResponse{contentType: "text/html"}
		switch path {
		case "/robots.txt":
			entry.body, entry.contentType = fixture.robots, "text/plain"
		case "/news", "/other":
			entry.body = fixture.listing
		default:
			var exists bool
			entry, exists = fixture.pages[path]
			if !exists {
				t.Fatalf("unexpected fixture request: %s", request.URL)
			}
		}
		status := entry.status
		if status == 0 {
			status = http.StatusOK
		}
		header := http.Header{"Content-Type": []string{entry.contentType}, "Location": []string{entry.location}, "Retry-After": []string{fixture.retryAfter[path]}}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(entry.body)), Request: request}, nil
	})}}
	fixture.client.Robots = &feeds.Robots{HTTP: fixture.client.HTTP, Now: fixture.client.Now}
	for i := range count {
		fixture.pages[fmt.Sprintf("/news/post-%02d", i)] = discoveryResponse{body: websitePage(i, ""), contentType: "text/html"}
	}
	return fixture
}

func websiteListing(count int) string {
	var body strings.Builder
	body.WriteString(`<html><head><title>Fixture news page</title><meta property="og:site_name" content="Fixture News"></head><body><main>`)
	for i := range count {
		fmt.Fprintf(&body, `<article class="card"><h2><a href="/news/post-%02d">Fixture article %02d</a></h2></article>`, i, i)
	}
	body.WriteString(`</main></body></html>`)
	return body.String()
}

func websitePage(index int, date string) string {
	return fmt.Sprintf(`<html><head><meta property="og:title" content="Report number %02d"><meta name="description" content="Fictional source evidence number %02d."><meta property="article:published_time" content="%s"></head></html>`, index, index, date)
}

func websiteSource() domain.Source {
	return domain.Source{ID: "website-fixture", Name: "Fixture News", Kind: "website", URL: "https://website.example/news", Access: "public", Enabled: true, Website: &domain.WebsiteConfig{LinkPattern: "/news/*"}}
}

func itemCalls(fixture *websiteFixture) int {
	count := 0
	for path, calls := range fixture.calls {
		if strings.HasPrefix(path, "/news/post-") {
			count += calls
		}
	}
	return count
}

func TestWebsiteBaselineNewItemsAndStableImport(t *testing.T) {
	ctx := context.Background()
	fixture := newWebsiteFixture(t, feeds.WebsiteMinimumLinks)
	fixture.pages["/news/post-00"] = discoveryResponse{body: websitePage(0, discoveryNow.Add(-time.Hour).Format(time.RFC3339)), contentType: "text/html"}
	fixture.pages["/news/post-02"] = discoveryResponse{body: websitePage(2, discoveryNow.Add(24*time.Hour).Format(time.RFC3339)), contentType: "text/html"}
	cache := &websiteMemoryLinks{}
	source := websiteSource()
	connector := acquisition.Website{Client: fixture.client, Links: cache}
	first, err := connector.Fetch(ctx, source, fixture.now)
	if err != nil || len(first.Reports) != 1 || first.DroppedDates != 1 || itemCalls(fixture) != feeds.WebsitePagesPerPoll {
		t.Fatalf("baseline=%+v requests=%v err=%v", first, fixture.calls, err)
	}
	fixture.listing = websiteListing(feeds.WebsiteMinimumLinks + 1)
	fixture.pages["/news/post-03"] = discoveryResponse{body: websitePage(3, ""), contentType: "text/html"}
	fixture.now = fixture.now.Add(time.Hour)
	second, err := connector.Fetch(ctx, source, fixture.now)
	if err != nil || len(second.Reports) != 2 || second.Reports[0].URL != "https://website.example/news/post-03" || !second.Reports[0].PublishedAt.Equal(fixture.now) || itemCalls(fixture) != feeds.WebsitePagesPerPoll+1 {
		t.Fatalf("new item=%+v requests=%v err=%v", second, fixture.calls, err)
	}
	fixture.now = fixture.now.Add(time.Hour)
	third, err := connector.Fetch(ctx, source, fixture.now)
	secondBytes, _ := json.Marshal(second)
	thirdBytes, _ := json.Marshal(third)
	if err != nil || !bytes.Equal(secondBytes, thirdBytes) || itemCalls(fixture) != feeds.WebsitePagesPerPoll+1 {
		t.Fatalf("steady polls differ: %s / %s requests=%v err=%v", secondBytes, thirdBytes, fixture.calls, err)
	}
	db, err := store.OpenApplication(filepath.Join(t.TempDir(), "website.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	source, err = db.SaveSource(ctx, source, 0, discoveryNow)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := db.ImportSource(ctx, source, nil, second.Reports, 0, fixture.now)
	if err != nil || initial.Added != len(second.Reports) {
		t.Fatalf("initial import=%+v err=%v", initial, err)
	}
	repeated, err := db.ImportSource(ctx, source, nil, third.Reports, 0, fixture.now.Add(time.Hour))
	if err != nil || repeated.Unchanged != len(third.Reports) || repeated.Updated != 0 {
		t.Fatalf("repeated import=%+v err=%v", repeated, err)
	}
	for _, report := range third.Reports {
		detail, err := db.Report(ctx, report.ID)
		if err != nil || len(detail.Versions) != 1 {
			t.Fatalf("report versions=%+v err=%v", detail.Versions, err)
		}
	}
}

func TestWebsiteDrainsBacklogWithoutChangingFirstSeen(t *testing.T) {
	const backlog = 25 // A listing larger than several page budgets verifies deferred item observations.
	fixture := newWebsiteFixture(t, backlog)
	cache := &websiteMemoryLinks{}
	source := websiteSource()
	connector := acquisition.Website{Client: fixture.client, Links: cache}
	// Establish an earlier listing baseline; all observed backlog rows below
	// are later posts with one stable first-seen date, even when read hours later.
	baseline := domain.WebsiteLink{URL: "https://website.example/news/earlier", FirstSeen: discoveryNow.Add(-time.Hour), Baseline: true, Status: "item", Title: "Earlier baseline"}
	if err := cache.SaveWebsiteLinks(context.Background(), source.ID, source.URL, []domain.WebsiteLink{baseline}); err != nil {
		t.Fatal(err)
	}
	for poll := 0; poll < (backlog+feeds.WebsitePagesPerPoll-1)/feeds.WebsitePagesPerPoll; poll++ {
		before := itemCalls(fixture)
		result, err := connector.Fetch(context.Background(), source, fixture.now)
		if err != nil || len(result.Reports) == 0 || itemCalls(fixture)-before > feeds.WebsitePagesPerPoll {
			t.Fatalf("poll=%d result=%+v calls=%v err=%v", poll, result, fixture.calls, err)
		}
		for _, report := range result.Reports {
			if !report.PublishedAt.Equal(discoveryNow) {
				t.Fatalf("deferred read changed publication date: %+v", report)
			}
		}
		fixture.now = fixture.now.Add(time.Hour)
	}
	if itemCalls(fixture) != backlog || len(cache.listing(source)) != backlog+1 {
		t.Fatalf("backlog requests=%d rows=%d", itemCalls(fixture), len(cache.listing(source)))
	}
	for _, link := range cache.listing(source) {
		if link.URL == baseline.URL {
			continue
		}
		if link.Status != "item" || !link.FirstSeen.Equal(discoveryNow) || link.Baseline {
			t.Fatalf("drained row=%+v", link)
		}
	}
}

// Requests retain the permitted publisher identity but are sent exclusively to
// a local fixture; no DNS lookup or public-network fallback is possible.
func localWebsitePublisher(t *testing.T, handler http.HandlerFunc) feeds.Client {
	t.Helper()
	publisher := httptest.NewServer(handler)
	t.Cleanup(publisher.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, publisher.Listener.Addr().String())
	}}
	t.Cleanup(transport.CloseIdleConnections)
	client := feeds.Client{HTTP: &http.Client{Transport: transport}, ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}}
	client.Robots = &feeds.Robots{HTTP: client.HTTP}
	return client
}

func TestWebsitePollNeverRetriesLinksOutsideListing(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	listing := websiteListing(feeds.WebsiteLinkLimit)
	calls := map[string]int{}
	client := localWebsitePublisher(t, func(w http.ResponseWriter, request *http.Request) {
		mu.Lock()
		calls[request.URL.Path]++
		body := listing
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		switch request.URL.Path {
		case "/robots.txt":
			_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
		case "/news":
			_, _ = io.WriteString(w, body)
		default:
			_, _ = io.WriteString(w, websitePage(0, discoveryNow.Add(-time.Hour).Format(time.RFC3339)))
		}
	})
	db, err := store.OpenApplication(filepath.Join(t.TempDir(), "rotating-listing.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	source := websiteSource()
	source.URL = "http://website.example/news"
	source, err = db.SaveSource(ctx, source, 0, discoveryNow)
	if err != nil {
		t.Fatal(err)
	}
	connector := acquisition.Website{Client: client, Links: db}
	if _, err := connector.Fetch(ctx, source, discoveryNow); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	listing = strings.NewReplacer("post-00", "post-30", "post-01", "post-31", "post-02", "post-32").Replace(websiteListing(feeds.WebsiteMinimumLinks))
	mu.Unlock()
	secondSeen := discoveryNow.Add(time.Hour)
	result, err := connector.Fetch(ctx, source, secondSeen)
	if err != nil || len(result.Reports) != feeds.WebsiteMinimumLinks {
		t.Fatalf("rotated listing did not receive its metadata slots: reports=%+v err=%v", result, err)
	}
	mu.Lock()
	for i := feeds.WebsitePagesPerPoll; i < feeds.WebsiteLinkLimit; i++ {
		if calls[fmt.Sprintf("/news/post-%02d", i)] != 0 {
			t.Errorf("retried obsolete link /news/post-%02d: calls=%v", i, calls)
		}
	}
	listing = websiteListing(feeds.WebsiteMinimumLinks + 1)
	mu.Unlock()
	// A returning baseline row retains its original identity, while a cached
	// completed page is reused and a pending page becomes eligible again.
	if _, err := connector.Fetch(ctx, source, discoveryNow.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	rows, _, err := db.WebsiteLinks(ctx, source.ID, source.URL, []string{"http://website.example/news/post-03", "http://website.example/news/post-30"})
	if err != nil {
		t.Fatal(err)
	}
	returning := rows["http://website.example/news/post-03"]
	if !returning.Baseline || !returning.FirstSeen.Equal(discoveryNow) || returning.Status != "item" {
		t.Fatalf("returning row lost its first-seen identity: %+v", returning)
	}
	newRow := rows["http://website.example/news/post-30"]
	if newRow.Baseline || !newRow.FirstSeen.Equal(secondSeen) {
		t.Fatalf("rotated listing reset the baseline: %+v", newRow)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls["/news/post-00"] != 1 || calls["/news/post-03"] != 1 {
		t.Fatalf("returning metadata reuse/attempts=%v", calls)
	}
}

type observedWebsiteLinks struct {
	*store.Store
	loaded []int
}

func (cache *observedWebsiteLinks) WebsiteLinks(ctx context.Context, sourceID, listingURL string, currentURLs []string) (map[string]domain.WebsiteLink, bool, error) {
	rows, anyRows, err := cache.Store.WebsiteLinks(ctx, sourceID, listingURL, currentURLs)
	cache.loaded = append(cache.loaded, len(rows))
	return rows, anyRows, err
}

func TestWebsiteListingCacheReadsStayBounded(t *testing.T) {
	ctx := context.Background()
	client := localWebsitePublisher(t, func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch request.URL.Path {
		case "/robots.txt":
			_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
		case "/news":
			_, _ = io.WriteString(w, websiteListing(feeds.WebsiteMinimumLinks))
		default:
			_, _ = io.WriteString(w, websitePage(0, ""))
		}
	})
	db, err := store.OpenApplication(filepath.Join(t.TempDir(), "listing-history.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	source := websiteSource()
	source.URL = "http://website.example/news"
	source, err = db.SaveSource(ctx, source, 0, discoveryNow)
	if err != nil {
		t.Fatal(err)
	}
	var history []domain.WebsiteLink
	for i := range 10 * feeds.WebsiteLinkLimit {
		history = append(history, domain.WebsiteLink{URL: fmt.Sprintf("http://website.example/news/historical-%03d", i), FirstSeen: discoveryNow.Add(-time.Hour), Baseline: true, Status: "item", Title: "Earlier listing item"})
	}
	if err := db.SaveWebsiteLinks(ctx, source.ID, source.URL, history); err != nil {
		t.Fatal(err)
	}
	cache := &observedWebsiteLinks{Store: db}
	connector := acquisition.Website{Client: client, Links: cache}
	for poll := range 2 {
		result, err := connector.Fetch(ctx, source, discoveryNow.Add(time.Duration(poll)*time.Hour))
		if err != nil || len(result.Reports) != feeds.WebsiteMinimumLinks || result.DroppedDates != 0 {
			t.Fatalf("history-only baseline must survive a fully rotated listing: reports=%+v err=%v", result, err)
		}
	}
	if !reflect.DeepEqual(cache.loaded, []int{0, feeds.WebsiteMinimumLinks}) {
		t.Fatalf("cache loaded historical rows outside the current listing: %v", cache.loaded)
	}
}

func TestWebsiteSharedBudgetMissLeavesPagePending(t *testing.T) {
	fixture := newWebsiteFixture(t, feeds.WebsiteMinimumLinks)
	cache := &websiteMemoryLinks{}
	source := websiteSource()
	connector := acquisition.Website{Client: fixture.client, Links: cache}
	ctx := feeds.WithFullerEvidenceBudget(context.Background(), feeds.FullerEvidenceLimits{MaxRequests: 3, HostInterval: time.Nanosecond}) // Robots, listing, then one metadata page.
	if _, err := connector.Fetch(ctx, source, fixture.now); err != nil {
		t.Fatal(err)
	}
	if itemCalls(fixture) != 1 {
		t.Fatalf("shared budget allowed extra page requests: %v", fixture.calls)
	}
	for _, path := range []string{"/news/post-01", "/news/post-02"} {
		row := cache.listing(source)["https://website.example"+path]
		if row.Status != "pending" || row.Attempts != 0 || row.Failure != "" {
			t.Fatalf("undispatched page became terminal: %+v", row)
		}
	}
	fixture.now = fixture.now.Add(time.Hour)
	if _, err := connector.Fetch(context.Background(), source, fixture.now); err != nil || itemCalls(fixture) != feeds.WebsiteMinimumLinks {
		t.Fatalf("later budget did not drain pending pages: calls=%v err=%v", fixture.calls, err)
	}
}

func TestWebsiteTooLongRedirectChainDoesNotStarvePendingPages(t *testing.T) {
	fixture := newWebsiteFixture(t, feeds.WebsiteMinimumLinks)
	fixture.pages["/news/post-00"] = discoveryResponse{status: http.StatusFound, location: "/news/redirect-one"}
	fixture.pages["/news/redirect-one"] = discoveryResponse{status: http.StatusFound, location: "/news/redirect-two"}
	fixture.pages["/news/redirect-two"] = discoveryResponse{status: http.StatusFound, location: "/news/fourth-request"}
	cache := &websiteMemoryLinks{}
	source := websiteSource()
	connector := acquisition.Website{Client: fixture.client, Links: cache}
	if _, err := connector.Fetch(context.Background(), source, fixture.now); err != nil {
		t.Fatal(err)
	}
	row := cache.listing(source)["https://website.example/news/post-00"]
	if row.Status != "skipped" || row.Failure != "too_many_redirects" || fixture.calls["/news/fourth-request"] != 0 {
		t.Fatalf("unreadable redirect chain=%+v calls=%v", row, fixture.calls)
	}
	fixture.now = fixture.now.Add(time.Hour)
	if _, err := connector.Fetch(context.Background(), source, fixture.now); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/news/post-01", "/news/post-02"} {
		if row := cache.listing(source)["https://website.example"+path]; row.Status != "item" {
			t.Fatalf("redirect blocked later pending item: %+v calls=%v", row, fixture.calls)
		}
	}
}

func TestWebsiteRobotsDisallowDoesNotReadListing(t *testing.T) {
	fixture := newWebsiteFixture(t, feeds.WebsiteMinimumLinks)
	fixture.robots = "User-agent: *\nDisallow: /news\n"
	cache := &websiteMemoryLinks{}
	_, err := (acquisition.Website{Client: fixture.client, Links: cache}).Fetch(context.Background(), websiteSource(), fixture.now)
	if err == nil || err.Error() != "robots_disallowed" || fixture.calls["/news"] != 0 || itemCalls(fixture) != 0 || cache.reads != 0 || cache.saves != 0 {
		t.Fatalf("disallow requests=%v reads=%d saves=%d err=%v", fixture.calls, cache.reads, cache.saves, err)
	}
}

func TestWebsiteRetryAfterPersistsUntilDue(t *testing.T) {
	fixture := newWebsiteFixture(t, feeds.WebsiteMinimumLinks)
	fixture.pages["/news/post-00"] = discoveryResponse{status: http.StatusTooManyRequests, contentType: "text/html"}
	fixture.retryAfter["/news/post-00"] = "7200"
	cache := &websiteMemoryLinks{}
	source := websiteSource()
	connector := acquisition.Website{Client: fixture.client, Links: cache}
	if _, err := connector.Fetch(context.Background(), source, fixture.now); err != nil {
		t.Fatal(err)
	}
	link := cache.listing(source)["https://website.example/news/post-00"]
	if link.Status != "pending" || link.Attempts != 1 || !link.NextAttempt.Equal(discoveryNow.Add(2*time.Hour)) {
		t.Fatalf("retry row=%+v", link)
	}
	fixture.now = fixture.now.Add(time.Hour)
	if _, err := connector.Fetch(context.Background(), source, fixture.now); err != nil || fixture.calls["/news/post-00"] != 1 {
		t.Fatalf("early retry calls=%v err=%v", fixture.calls, err)
	}
	fixture.now = fixture.now.Add(time.Hour)
	fixture.pages["/news/post-00"] = discoveryResponse{contentType: "text/html", body: websitePage(0, "")}
	if _, err := connector.Fetch(context.Background(), source, fixture.now); err != nil || fixture.calls["/news/post-00"] != 2 || cache.listing(source)[link.URL].Status != "item" {
		t.Fatalf("due retry calls=%v row=%+v err=%v", fixture.calls, cache.listing(source)[link.URL], err)
	}
}

func TestWebsiteListingEditStartsNewBaseline(t *testing.T) {
	fixture := newWebsiteFixture(t, feeds.WebsiteMinimumLinks)
	cache := &websiteMemoryLinks{}
	source := websiteSource()
	connector := acquisition.Website{Client: fixture.client, Links: cache}
	if _, err := connector.Fetch(context.Background(), source, fixture.now); err != nil {
		t.Fatal(err)
	}
	source.URL = "https://website.example/other"
	fixture.now = fixture.now.Add(time.Hour)
	result, err := connector.Fetch(context.Background(), source, fixture.now)
	if err != nil || result.DroppedDates != feeds.WebsiteMinimumLinks || len(result.Reports) != 0 {
		t.Fatalf("new listing baseline=%+v err=%v", result, err)
	}
	for _, row := range cache.listing(source) {
		if !row.Baseline || !row.FirstSeen.Equal(fixture.now) {
			t.Fatalf("new baseline row=%+v", row)
		}
	}
}

func TestWebsiteOffSiteRedirectIsSkipped(t *testing.T) {
	fixture := newWebsiteFixture(t, feeds.WebsiteMinimumLinks)
	fixture.pages["/news/post-00"] = discoveryResponse{status: http.StatusFound, location: "https://another.example/private/page"}
	cache := &websiteMemoryLinks{}
	source := websiteSource()
	_, err := (acquisition.Website{Client: fixture.client, Links: cache}).Fetch(context.Background(), source, fixture.now)
	link := cache.listing(source)["https://website.example/news/post-00"]
	if err != nil || link.Status != "skipped" || link.Failure != "redirect_not_allowed" || fixture.calls["/private/page"] != 0 {
		t.Fatalf("redirect row=%+v calls=%v err=%v", link, fixture.calls, err)
	}
}

func TestWebsitePreviewNeverUsesStore(t *testing.T) {
	fixture := newWebsiteFixture(t, feeds.PreviewItemLimit+2)
	fixture.pages["/news/post-00"] = discoveryResponse{body: websitePage(0, discoveryNow.Add(-time.Hour).Format(time.RFC3339)), contentType: "text/html"}
	cache := &websiteMemoryLinks{readErr: errors.New("must not read"), saveErr: errors.New("must not save")}
	connector := acquisition.Website{Client: fixture.client, Links: cache}
	result, err := connector.Inspect(context.Background(), domain.Source{URL: websiteSource().URL}, fixture.now)
	if err != nil || cache.reads != 0 || cache.saves != 0 || len(result.Items) != feeds.PreviewItemLimit || itemCalls(fixture) != feeds.WebsitePagesPerPoll || result.Source.Name != "Fixture News" || result.Source.Website.LinkPattern != "/news/*" || result.Items[0].PublishedAt.IsZero() || result.Items[feeds.WebsitePagesPerPoll].Title != "Fixture article 03" {
		t.Fatalf("preview=%+v calls=%v store=%+v err=%v", result, fixture.calls, cache, err)
	}
}

func TestDiscoverWebsiteReusesListingAndKeepsPattern(t *testing.T) {
	fixture := newWebsiteFixture(t, feeds.WebsiteMinimumLinks)
	result, err := acquisition.Discover(context.Background(), fixture.client, websiteSource().URL, fixture.now)
	if err != nil || result.Source.Kind != "website" || result.Source.Website.LinkPattern != "/news/*" || result.Source.Name != "Fixture News" || len(result.Items) != feeds.WebsiteMinimumLinks || fixture.calls["/news"] != 1 {
		t.Fatalf("discovery=%+v calls=%v err=%v", result, fixture.calls, err)
	}
	if !reflect.DeepEqual(result.Alternatives, []acquisition.Alternative{}) {
		t.Fatalf("unexpected alternatives=%+v", result.Alternatives)
	}
}

func TestWebsiteInspectRetainsExplicitAutomaticPattern(t *testing.T) {
	fixture := newWebsiteFixture(t, feeds.WebsiteMinimumLinks)
	connector := acquisition.Website{Client: fixture.client}
	for _, test := range []struct {
		name   string
		config *domain.WebsiteConfig
		want   string
	}{
		{"discovered", nil, "/news/*"},
		{"explicit-automatic", &domain.WebsiteConfig{LinkPattern: ""}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := connector.Inspect(context.Background(), domain.Source{URL: websiteSource().URL, Website: test.config}, fixture.now)
			if err != nil || result.Source.Website == nil || result.Source.Website.LinkPattern != test.want {
				t.Fatalf("config=%+v preview=%+v err=%v", test.config, result.Source, err)
			}
		})
	}
}
