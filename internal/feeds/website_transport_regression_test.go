package feeds

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestWebsiteListingAndRobotsRespectExhaustedRefreshBudget(t *testing.T) {
	var calls atomic.Int32
	client := localArticleClient(t, func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.URL.Path == "/robots.txt" {
			_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<title>Listing</title>")
	})
	client.Robots = &Robots{HTTP: client.HTTP}
	refresh := WithFullerEvidenceBudget(context.Background(), FullerEvidenceLimits{HostInterval: time.Nanosecond, MaxRequests: 1})
	budget := refresh.Value(fullerBudgetKey{}).(*fullerBudget)
	if err := budget.admit(); err != nil {
		t.Fatal(err)
	}
	_, err := client.ReadWebsiteListing(client.WithWebsitePollBudget(refresh), "https://spent-refresh.example/listing")
	if !errors.Is(err, errArticleRefreshLimit) || calls.Load() != 0 {
		t.Fatalf("spent budget dispatched %d robots/listing requests, err=%v", calls.Load(), err)
	}
	// Local admission failures must not become a cached publisher denial.
	if _, err := client.ReadWebsiteListing(client.WithWebsitePollBudget(context.Background()), "https://spent-refresh.example/listing"); err != nil || calls.Load() != 2 {
		t.Fatal("fresh refresh inherited local budget failure", calls.Load(), err)
	}
}

func TestWebsiteListingAndRobotsRedirectsConsumeSharedBudget(t *testing.T) {
	var calls atomic.Int32
	client := localArticleClient(t, func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if strings.HasPrefix(request.URL.Path, "/robots") {
			step := strings.Count(request.URL.Path, "-next")
			if step < HTTPRedirectLimit {
				http.Redirect(w, request, request.URL.Path+"-next", http.StatusFound)
				return
			}
			_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
			return
		}
		var origin int
		_, _ = fmt.Sscanf(request.Host, "listing-%d.example", &origin)
		if origin < HTTPRedirectLimit {
			http.Redirect(w, request, fmt.Sprintf("https://listing-%d.example/listing", origin+1), http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<title>Listing</title>")
	})
	client.Robots = &Robots{HTTP: client.HTTP}
	const allowance = 7
	refresh := WithFullerEvidenceBudget(context.Background(), FullerEvidenceLimits{HostInterval: time.Nanosecond, MaxRequests: allowance})
	_, err := client.ReadWebsiteListing(client.WithWebsitePollBudget(refresh), "https://listing-0.example/listing")
	if !errors.Is(err, errArticleRefreshLimit) || calls.Load() != allowance {
		t.Fatalf("redirects dispatched %d requests with allowance %d, err=%v", calls.Load(), allowance, err)
	}
	budget := refresh.Value(fullerBudgetKey{}).(*fullerBudget)
	if budget.used != allowance {
		t.Fatalf("shared refresh recorded %d of %d dispatches", budget.used, calls.Load())
	}
}

func TestWebsiteRequestBudgetKeepsSeparateMetadataAllowance(t *testing.T) {
	var calls atomic.Int32
	client := localArticleClient(t, func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.URL.Path == "/robots.txt" {
			_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<title>Fictional item</title><article>"+articleFixtureText+"</article>")
	})
	client.Robots = &Robots{HTTP: client.HTTP}
	const allowance = WebsitePagesPerPoll + 3 // Robots, listing, three metadata attempts, one article capture.
	refresh := WithFullerEvidenceBudget(context.Background(), FullerEvidenceLimits{HostInterval: time.Nanosecond, MaxRequests: allowance})
	poll := client.WithWebsitePollBudget(refresh)
	if _, err := client.ReadWebsiteListing(poll, "https://separate-budget.example/listing"); err != nil {
		t.Fatal(err)
	}
	for index := range WebsitePagesPerPoll {
		if _, err := client.ReadWebsitePage(poll, fmt.Sprintf("https://separate-budget.example/stories/%d", index), "https://separate-budget.example/listing"); err != nil {
			t.Fatal("listing/robots consumed the metadata allowance", index, err)
		}
	}
	if _, err := client.ReadWebsitePage(poll, "https://separate-budget.example/stories/extra", "https://separate-budget.example/listing"); !errors.Is(err, errArticleRefreshLimit) {
		t.Fatal("fourth metadata request was admitted", err)
	}
	source, report := permittedSource(), feedReport()
	source.FullerEvidence.AllowedHosts = []string{"separate-budget.example"}
	report.URL = "https://separate-budget.example/article/capture"
	result := client.EnrichReports(refresh, source, []domain.Article{report}, nil)
	if result[0].FullerEvidence.Status != "acquired" {
		t.Fatal("Website metadata allowance consumed remaining article capacity", result[0].FullerEvidence)
	}
	if _, err := client.ReadWebsiteListing(client.WithWebsitePollBudget(refresh), "https://separate-budget.example/listing"); !errors.Is(err, errArticleRefreshLimit) {
		t.Fatal("listing ignored exhausted aggregate budget", err)
	}
	if calls.Load() != allowance {
		t.Fatalf("dispatched %d requests, want %d", calls.Load(), allowance)
	}
}

func TestWebsiteListingAndRobotsShareArticleHostGate(t *testing.T) {
	for _, cold := range []bool{false, true} {
		t.Run(fmt.Sprintf("cold-policy=%v", cold), func(t *testing.T) {
			type arrival struct {
				path string
				at   time.Time
			}
			arrivals := make(chan arrival, 8)
			release := make(chan struct{})
			var once sync.Once
			client := localArticleClient(t, func(w http.ResponseWriter, request *http.Request) {
				arrivals <- arrival{request.URL.Path, time.Now()}
				if request.URL.Path == "/robots.txt" {
					_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
					return
				}
				w.Header().Set("Content-Type", "text/html")
				if request.URL.Path == "/stories/held" {
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					<-release
				}
				_, _ = io.WriteString(w, "<title>Fictional item</title>")
			})
			t.Cleanup(func() { once.Do(func() { close(release) }) })
			client.ArticleLimits.HostInterval = 25 * time.Millisecond
			client.Robots = &Robots{HTTP: client.HTTP}
			pageDone := make(chan error, 1)
			go func() {
				_, err := client.ReadWebsitePage(context.Background(), "https://shared-website-gate.example/stories/held", "https://shared-website-gate.example/listing")
				pageDone <- err
			}()
			robots := <-arrivals
			page := <-arrivals // Article response holds the existing shared host gate.
			if page.at.Sub(robots.at) < client.ArticleLimits.HostInterval {
				t.Errorf("robots and metadata requests spaced only %v apart", page.at.Sub(robots.at))
			}
			scheme := "https"
			if cold {
				scheme = "http" // Another origin with the same publisher host gate.
			}
			listingDone := make(chan error, 1)
			go func() {
				_, err := client.ReadWebsiteListing(context.Background(), scheme+"://shared-website-gate.example/listing")
				listingDone <- err
			}()
			select {
			case request := <-arrivals:
				t.Errorf("%s bypassed article host admission while its body was open", request.path)
			case <-time.After(100 * time.Millisecond):
			}
			once.Do(func() { close(release) })
			if err := <-pageDone; err != nil {
				t.Fatal(err)
			}
			if err := <-listingDone; err != nil {
				t.Fatal(err)
			}
			close(arrivals)
			var previous time.Time
			for request := range arrivals {
				if !previous.IsZero() && request.at.Sub(previous) < client.ArticleLimits.HostInterval {
					t.Errorf("robots/listing requests were spaced only %v apart", request.at.Sub(previous))
				}
				previous = request.at
			}
		})
	}
}

func TestWebsiteSchemeRedirectReleasesHostBeforeRobots(t *testing.T) {
	var calls atomic.Int32
	client := localArticleClient(t, func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.URL.Path == "/robots.txt" {
			_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
			return
		}
		if request.URL.Path == "/listing" {
			http.Redirect(w, request, "https://upgrade-website.example/listing/final", http.StatusMovedPermanently)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<title>Listing</title>")
	})
	client.Robots = &Robots{HTTP: client.HTTP}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := client.ReadWebsiteListing(ctx, "http://upgrade-website.example/listing"); err != nil || calls.Load() != 4 {
		t.Fatal("scheme redirect held the source gate during destination robots check", calls.Load(), err)
	}
}
