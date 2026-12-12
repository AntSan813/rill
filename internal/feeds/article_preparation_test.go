package feeds

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

// The transport maps permitted fixture DNS hosts to a local publisher while
// leaving the capture's URL and host-policy checks on their original identity.
func localArticleClient(t *testing.T, handler http.HandlerFunc) Client {
	t.Helper()
	publisher := httptest.NewServer(handler)
	t.Cleanup(publisher.Close)
	local, _ := url.Parse(publisher.URL)
	base := publisher.Client().Transport
	return Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		mapped := request.Clone(request.Context())
		mapped.URL.Scheme, mapped.URL.Host = local.Scheme, local.Host
		mapped.Host = request.URL.Hostname()
		response, err := base.RoundTrip(mapped)
		if response != nil {
			response.Request = request
		}
		return response, err
	})}, Now: func() time.Time { return articleFixtureTime }}
}

func preparationRequests(host string, count int) []ArticleCaptureRequest {
	var requests []ArticleCaptureRequest
	for i := range count {
		source, report := permittedSource(), feedReport()
		source.FullerEvidence.AllowedHosts = []string{host}
		report.ID, report.URL = fmt.Sprintf("%s-%d", host, i), fmt.Sprintf("https://%s/%d", host, i)
		report.PublishedAt = report.PublishedAt.Add(time.Duration(i) * time.Minute)
		requests = append(requests, ArticleCaptureRequest{Source: source, Report: report})
	}
	return requests
}

func TestArticlePreparationConcurrentPublishersAndSerialHost(t *testing.T) {
	started, release := make(chan string, 4), make(chan struct{})
	var mu sync.Mutex
	paths := map[string][]string{}
	active := map[string]int{}
	maxActive := map[string]int{}
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths[r.Host] = append(paths[r.Host], r.URL.Path)
		active[r.Host]++
		maxActive[r.Host] = max(maxActive[r.Host], active[r.Host])
		mu.Unlock()
		started <- r.Host
		select {
		case <-release:
		case <-r.Context().Done():
		}
		mu.Lock()
		active[r.Host]--
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	preparation := &ArticlePreparation{Client: client}
	requests := append(preparationRequests("news.example", 2), preparationRequests("other.example", 2)...)
	var saved atomic.Int32
	done := make(chan bool, 1)
	go func() {
		done <- preparation.CaptureMissing(context.Background(), requests, func(_ context.Context, request ArticleCaptureRequest) error {
			if err := request.Report.FullerEvidence.Validate(); err != nil {
				return err
			}
			saved.Add(1)
			return nil
		})
	}()
	var hosts []string
	for range 2 {
		select {
		case host := <-started:
			hosts = append(hosts, host)
		case <-time.After(time.Second):
			close(release)
			t.Fatal("different publishers were not fetched concurrently")
		}
	}
	close(release)
	if !<-done || saved.Load() != 4 || hosts[0] == hosts[1] {
		t.Fatal("missing concurrent captures", hosts, saved.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	for host, count := range maxActive {
		if count != 1 || !reflect.DeepEqual(paths[host], []string{"/1", "/0"}) {
			t.Fatal("publisher requests overlapped or newest report did not lead", host, count, paths)
		}
	}
}

func TestArticlePreparationBoundsReportsNewestFirst(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	requests := preparationRequests("news.example", 6)
	preparation := &ArticlePreparation{Client: client}
	var captures []ArticleCaptureRequest
	changed := preparation.CaptureMissing(context.Background(), requests, func(_ context.Context, request ArticleCaptureRequest) error {
		captures = append(captures, request)
		return nil
	})
	mu.Lock()
	defer mu.Unlock()
	if !changed || len(captures) != ArticlePreparationReports || !reflect.DeepEqual(paths, []string{"/5", "/4", "/3", "/2"}) {
		t.Fatal("capture lost the report bound/priority", len(captures), paths)
	}
	for _, request := range requests {
		if request.Report.FullerEvidence != nil {
			t.Fatal("capture mutated the input report")
		}
	}
}

func TestArticlePreparationPermissionsAndExistingEvidence(t *testing.T) {
	for _, scenario := range []string{"source disabled", "policy disabled", "no policy", "host blocked", "not RSS", "paid source", "wrong owner", "acquired", "in_feed", "fetch_failed", "not_permitted"} {
		t.Run(scenario, func(t *testing.T) {
			request := preparationRequests("news.example", 1)[0]
			switch scenario {
			case "source disabled":
				request.Source.Enabled = false
			case "policy disabled":
				request.Source.FullerEvidence.Enabled = false
			case "no policy":
				request.Source.FullerEvidence = nil
			case "host blocked":
				request.Source.FullerEvidence.AllowedHosts = []string{"another.example"}
			case "not RSS":
				request.Source.Kind = "api"
			case "paid source":
				request.Source.Access = "paid"
			case "wrong owner":
				request.Source.OwnerID = "other-owner"
			default:
				request.Report.FullerEvidence = &domain.FullerEvidence{Status: scenario, Text: "existing evidence"}
			}
			var calls atomic.Int32
			client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/html")
				_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
			})
			preparation := &ArticlePreparation{Client: client}
			saves := 0
			if preparation.CaptureMissing(context.Background(), []ArticleCaptureRequest{request}, func(context.Context, ArticleCaptureRequest) error { saves++; return nil }) || calls.Load() != 0 || saves != 0 {
				t.Fatal("ineligible report was fetched or overwritten", calls.Load(), saves)
			}
		})
	}
}

func TestArticlePreparationPersistsFailureAndHonorsCooldown(t *testing.T) {
	var calls atomic.Int32
	client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(503) })
	clock := articleFixtureTime
	client.Now = func() time.Time { return clock }
	preparation := &ArticlePreparation{Client: client}
	requests := preparationRequests("news.example", 1)
	requests[0].Report.FullerEvidence = &domain.FullerEvidence{Status: "limit_reached", FailureCode: "source_request_limit"}
	before := domain.JSONHash(requests)
	saves := 0
	var persisted ArticleCaptureRequest
	save := func(_ context.Context, request ArticleCaptureRequest) error { saves++; persisted = request; return nil }
	preparation.CaptureMissing(context.Background(), requests, save)
	clock = clock.Add(ArticlePreparationCooldown - time.Nanosecond)
	preparation.CaptureMissing(context.Background(), requests, save)
	if calls.Load() != 1 || saves != 1 || domain.JSONHash(requests) != before || persisted.Report.FullerEvidence.FailureCode != "transient_http_503" || persisted.Report.FullerEvidence.AttemptCount != 1 {
		t.Fatal("failed attempt was not persisted or retried during cooldown", calls.Load(), saves, persisted.Report.FullerEvidence)
	}
	requests[0] = persisted
	clock = clock.Add(time.Nanosecond)
	preparation.CaptureMissing(context.Background(), requests, save)
	if calls.Load() != 2 {
		t.Fatal("cooldown permanently blocked a missing report", calls.Load())
	}
	requests[0].Report.Excerpt = "A changed report is new acquisition work."
	requests[0].Report.FullerEvidence = nil
	preparation.CaptureMissing(context.Background(), requests, save)
	if calls.Load() != 3 {
		t.Fatal("changed feed evidence inherited the old cooldown", calls.Load())
	}
}

func TestArticlePreparationDeadlineRetainsCompletedCaptures(t *testing.T) {
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "slow.example" {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	preparation := &ArticlePreparation{Client: client}
	requests := append(preparationRequests("news.example", 1), preparationRequests("slow.example", 3)...)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	var saved atomic.Int32
	failure := make(chan *domain.FullerEvidence, 1)
	changed := preparation.CaptureMissing(ctx, requests, func(_ context.Context, request ArticleCaptureRequest) error {
		if strings.Contains(request.Report.URL, "slow.example") {
			failure <- request.Report.FullerEvidence
			return nil
		}
		saved.Add(1)
		return nil
	})
	if !changed || saved.Load() != 1 || time.Since(start) > time.Second {
		t.Fatal("deadline lost a completed capture or waited for a slow host", changed, saved.Load(), time.Since(start))
	}
	select {
	case capture := <-failure:
		if capture.Status != "fetch_failed" || capture.FailureCode != "transient_timeout" || capture.AttemptCount != 1 {
			t.Fatal("deadline did not retain the dispatched timeout", capture)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout retry metadata was not persisted")
	}
}

func TestArticlePreparationSerializesRedirectHostsAcrossStories(t *testing.T) {
	entered, release := make(chan string, 2), make(chan struct{})
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "other.example" {
			http.Redirect(w, r, "https://news.example/redirected", 302)
			return
		}
		entered <- r.URL.Path
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	preparation := &ArticlePreparation{Client: client}
	first := preparationRequests("news.example", 1)
	second := preparationRequests("other.example", 1)
	second[0].Source.FullerEvidence.AllowedHosts = []string{"other.example", "news.example"}
	var wg sync.WaitGroup
	save := func(context.Context, ArticleCaptureRequest) error { return nil }
	wg.Add(2)
	go func() { defer wg.Done(); preparation.CaptureMissing(context.Background(), first, save) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("first publisher did not start")
	}
	go func() { defer wg.Done(); preparation.CaptureMissing(context.Background(), second, save) }()
	select {
	case path := <-entered:
		close(release)
		wg.Wait()
		t.Fatal("redirect overlapped an active request to its destination", path)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	wg.Wait()
	select {
	case path := <-entered:
		if path != "/redirected" {
			t.Fatal(path)
		}
	default:
		t.Fatal("serialized redirect never completed")
	}
}

func TestArticlePreparationSharesCooldownAcrossConcurrentStories(t *testing.T) {
	var calls atomic.Int32
	client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(503) })
	preparation := &ArticlePreparation{Client: client}
	requests := preparationRequests("news.example", 1)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			preparation.CaptureMissing(context.Background(), requests, func(context.Context, ArticleCaptureRequest) error { return nil })
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("concurrent stations refetched the same article", calls.Load())
	}
}

func TestArticlePreparationJoinsSuccessfulAttemptUntilSaved(t *testing.T) {
	var calls, saved atomic.Int32
	client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	preparation := &ArticlePreparation{Client: client}
	requests := preparationRequests("news.example", 1)
	persisting, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	first := make(chan bool, 1)
	go func() {
		first <- preparation.CaptureMissing(context.Background(), requests, func(_ context.Context, request ArticleCaptureRequest) error {
			close(persisting)
			<-release
			if !request.Report.FullerEvidence.HasText() {
				return fmt.Errorf("missing successful evidence")
			}
			saved.Add(1)
			return nil
		})
	}()
	select {
	case <-persisting:
	case <-time.After(time.Second):
		t.Fatal("shared acquisition did not reach persistence")
	}
	second := make(chan bool, 1)
	go func() {
		second <- preparation.CaptureMissing(context.Background(), requests, func(context.Context, ArticleCaptureRequest) error {
			saved.Add(1)
			return nil
		})
	}()
	var early bool
	select {
	case <-second:
		early = true
	case <-time.After(75 * time.Millisecond):
	}
	unblock()
	if !<-first {
		t.Fatal("original capture did not persist")
	}
	if early {
		t.Fatal("joining station bypassed an in-flight successful capture before persistence")
	}
	if !<-second || saved.Load() != 1 || calls.Load() != 1 {
		t.Fatal("joining station did not share the completed success", saved.Load(), calls.Load())
	}
}

func TestArticlePreparationJoiningDeadlineDoesNotCancelSharedAttempt(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var calls, saved atomic.Int32
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	preparation := &ArticlePreparation{Client: client}
	requests := preparationRequests("news.example", 1)
	first := make(chan bool, 1)
	save := func(context.Context, ArticleCaptureRequest) error { saved.Add(1); return nil }
	go func() { first <- preparation.CaptureMissing(context.Background(), requests, save) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first acquisition did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Millisecond)
	defer cancel()
	start := time.Now()
	changed := preparation.CaptureMissing(ctx, requests, save)
	if changed || ctx.Err() == nil || time.Since(start) > time.Second || saved.Load() != 0 {
		unblock()
		<-first
		t.Fatal("join did not respect its own deadline", changed, ctx.Err(), time.Since(start), saved.Load())
	}
	unblock()
	if !<-first || calls.Load() != 1 || saved.Load() != 1 {
		t.Fatal("departing waiter canceled or refetched shared acquisition", calls.Load(), saved.Load())
	}
}
