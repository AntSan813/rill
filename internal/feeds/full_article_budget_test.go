package feeds

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestFullArticleHostPolitenessAndParallelHosts(t *testing.T) {
	const interval = 70 * time.Millisecond
	var mu sync.Mutex
	starts := map[string][]time.Time{}
	entered, release := make(chan string, 4), make(chan struct{})
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		starts[r.Host] = append(starts[r.Host], time.Now())
		mu.Unlock()
		entered <- r.Host
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	client.ArticleLimits.HostInterval = interval
	source := permittedSource()
	source.FullerEvidence.AllowedHosts = []string{"polite.example", "parallel.example"}
	reports := []domain.Article{}
	for _, host := range source.FullerEvidence.AllowedHosts {
		for i := range 2 {
			report := feedReport()
			report.URL = fmt.Sprintf("https://%s/%d", host, i)
			reports = append(reports, report)
		}
	}
	done := make(chan []domain.Article, 1)
	go func() { done <- client.EnrichReports(context.Background(), source, reports, nil) }()
	hosts := []string{}
	for range 2 {
		select {
		case host := <-entered:
			hosts = append(hosts, host)
		case <-time.After(2 * time.Second):
			close(release)
			<-done
			t.Fatal("two hosts did not proceed in parallel")
		}
	}
	close(release)
	values := <-done
	if hosts[0] == hosts[1] {
		t.Fatal("same host overlapped", hosts)
	}
	for _, report := range values {
		if report.FullerEvidence.Status != "acquired" {
			t.Fatalf("capture failed: %+v", report.FullerEvidence)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for host, times := range starts {
		if len(times) != 2 || times[1].Sub(times[0]) < interval-time.Millisecond {
			t.Fatal("host interval was not respected", host, times)
		}
	}
}

func TestFullArticleRefreshBudgetDrainsNewestFirst(t *testing.T) {
	var paths []string
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	client.ArticleLimits.MaxRequests = 2
	source := permittedSource()
	reports := []domain.Article{}
	for i := range 4 {
		report := feedReport()
		report.URL = fmt.Sprintf("https://news.example/%d", i)
		report.PublishedAt = report.PublishedAt.Add(time.Duration(i) * time.Minute)
		reports = append(reports, report)
	}
	first := client.EnrichReports(context.Background(), source, reports, nil)
	if !reflect.DeepEqual(paths, []string{"/3", "/2"}) {
		t.Fatal("budget did not select newest pending items", paths)
	}
	cached := map[string]domain.Article{}
	for i, report := range first {
		cached[report.URL] = report
		if i < 2 && (report.FullerEvidence.Status != "limit_reached" || report.FullerEvidence.AttemptCount != 0) {
			t.Fatal("unreached report was not an honest budget miss", report.FullerEvidence)
		}
	}
	second := client.EnrichReports(context.Background(), source, reports, cached)
	if !reflect.DeepEqual(paths, []string{"/3", "/2", "/1", "/0"}) {
		t.Fatal("next refresh did not drain newest first", paths)
	}
	for _, report := range second {
		if report.FullerEvidence.Status != "acquired" {
			t.Fatal("pending report starved", report.FullerEvidence)
		}
	}
}

func TestFullArticleRefreshTimeBudgetDoesNotSpendUnsentAttempts(t *testing.T) {
	calls := 0
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	client.ArticleLimits = FullerEvidenceLimits{HostInterval: 100 * time.Millisecond, RefreshTimeout: 25 * time.Millisecond}
	source := permittedSource()
	reports := []domain.Article{feedReport(), feedReport()}
	reports[0].URL = "https://timed.example/first"
	reports[1].URL = "https://timed.example/second"
	source.FullerEvidence.AllowedHosts = []string{"timed.example"}
	first := client.EnrichReports(context.Background(), source, reports, nil)
	if calls != 1 || first[1].FullerEvidence.Status != "limit_reached" || first[1].FullerEvidence.FailureCode != "refresh_time_limit" || first[1].FullerEvidence.AttemptCount != 0 {
		t.Fatal("time budget did not preserve an unsent report", calls, first[1].FullerEvidence)
	}
	client.ArticleLimits.RefreshTimeout = time.Second
	second := client.EnrichReports(context.Background(), source, reports, map[string]domain.Article{reports[0].URL: first[0], reports[1].URL: first[1]})
	if calls != 2 || second[1].FullerEvidence.Status != "acquired" {
		t.Fatal("budget miss was not retried next refresh", calls, second[1].FullerEvidence)
	}
}

func TestFullArticleConcurrentRefreshRequestCap(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	limits := FullerEvidenceLimits{HostInterval: time.Nanosecond, MaxRequests: 7}
	ctx := WithFullerEvidenceBudget(context.Background(), limits)
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			source := permittedSource()
			host := fmt.Sprintf("cap-%d.example", i)
			source.FullerEvidence.AllowedHosts = []string{host}
			report := feedReport()
			report.URL = "https://" + host + "/article"
			client.EnrichReports(ctx, source, []domain.Article{report}, nil)
		}()
	}
	wg.Wait()
	if calls != 7 {
		t.Fatal("refresh admission was not bounded across concurrent sources", calls)
	}
}
