package feeds

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRobotsRFC9309Rules(t *testing.T) {
	for _, fixture := range []struct {
		name, policy, path string
		blocked            bool
	}{
		{"specific-product", "User-agent: *\nDisallow: /\nUser-agent: RILL\nAllow: /", "/news/story", false},
		{"longest-product", "User-agent: ri\nDisallow: /\nUser-agent: rill\nAllow: /", "/news/story", false},
		{"fallback-wildcard", "User-agent: OtherBot\nAllow: /\nUser-agent: *\nDisallow: /", "/news/story", true},
		{"merged-specific-groups", "User-agent: rill\nDisallow: /news\nUser-agent: Rill\nAllow: /news/public", "/news/public/story", false},
		{"longest-path", "User-agent: *\nDisallow: /news\nAllow: /news/public", "/news/public/story", false},
		{"disallow-path", "User-agent: *\nDisallow: /news\nAllow: /news/public", "/news/private/story", true},
		{"allow-tie", "User-agent: *\nDisallow: /same\nAllow: /same", "/same/path", false},
		{"wildcard", "User-agent: *\nDisallow: /*/private", "/news/private/story", true},
		{"terminal-matches", "User-agent: *\nDisallow: /*.atom$", "/releases.atom", true},
		{"terminal-not-suffix", "User-agent: *\nDisallow: /*.atom$", "/releases.atom/other", false},
		{"unreserved-encoding", "User-agent: *\nDisallow: /fish/%62ass", "/fish/bass", true},
		{"encoding-equivalent", "User-agent: *\nDisallow: /fish/bass", "/fish/%62ass", true},
		{"reserved-encoding", "User-agent: *\nDisallow: /fish%2fbass", "/fish%2Fbass", true},
		{"encoded-specificity", "User-agent: *\nDisallow: /foo%2F*\nAllow: /foo*bar", "/foo%2Fbar", false},
		{"reserved-not-decoded", "User-agent: *\nDisallow: /fish%2Fbass", "/fish/bass", false},
		{"utf8-encoding", "User-agent: *\nDisallow: /café", "/caf%C3%A9", true},
		{"empty-disallow", "User-agent: *\nDisallow:", "/news/story", false},
		{"specific-empty-group", "User-agent: *\nDisallow: /\nUser-agent: rill", "/news/story", false},
		{"comment", "User-agent: rill # version independent\nDisallow: /private # comment", "/private/story", true},
		{"query", "User-agent: *\nDisallow: /*?secret=", "/news/story?secret=value", true},
		{"case-sensitive-path", "User-agent: *\nDisallow: /Private", "/private/story", false},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			address, err := url.Parse("https://robots.example" + fixture.path)
			if err != nil {
				t.Fatal(err)
			}
			err = parseRobots([]byte(fixture.policy)).allows(address)
			if errors.Is(err, ErrRobotsDisallowed) != fixture.blocked {
				t.Fatalf("blocked=%v err=%v", fixture.blocked, err)
			}
		})
	}
}

func TestRobotsCacheStatusExpiryAndNetworkFailure(t *testing.T) {
	for _, fixture := range []struct {
		name     string
		status   int
		network  bool
		want     error
		lifetime time.Duration
	}{
		{"success", http.StatusOK, false, ErrRobotsDisallowed, RobotsCacheLifetime},
		{"missing", http.StatusNotFound, false, nil, RobotsCacheLifetime},
		{"unavailable", http.StatusServiceUnavailable, false, ErrRobotsUnavailable, RobotsFailureLifetime},
		{"network", 0, true, ErrRobotsUnavailable, RobotsFailureLifetime},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			now := articleFixtureTime
			calls := 0
			cache := Robots{Now: func() time.Time { return now }, HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
				calls++
				if request.URL.String() != "https://robots.example/robots.txt" {
					t.Error("robots address exposed page query or path", request.URL)
				}
				if fixture.network {
					return nil, errors.New("private diagnostic must not escape")
				}
				response := articleResponse(request, "User-agent: *\nDisallow: /", "text/plain")
				response.StatusCode = fixture.status
				return response, nil
			})}}
			check := func() {
				t.Helper()
				err := cache.Allowed(robotsFixtureContext(), "https://robots.example/news/story?private=value")
				if !errors.Is(err, fixture.want) {
					t.Fatal(err, fixture.want)
				}
			}
			check()
			check()
			if calls != 1 {
				t.Fatal("policy was not cached", calls)
			}
			now = now.Add(fixture.lifetime - time.Nanosecond)
			check()
			if calls != 1 {
				t.Fatal("cache expired early", calls)
			}
			now = now.Add(time.Nanosecond)
			check()
			if calls != 2 {
				t.Fatal("cache did not expire", calls)
			}
		})
	}
}

type countingRobotsBody struct {
	io.Reader
	read int
}

func (body *countingRobotsBody) Read(data []byte) (int, error) {
	count, err := body.Reader.Read(data)
	body.read += count
	return count, err
}
func (*countingRobotsBody) Close() error { return nil }

func TestRobotsBodyIsTruncatedAndRedirectsStayGuarded(t *testing.T) {
	body := &countingRobotsBody{Reader: strings.NewReader("#" + strings.Repeat("x", RobotsBodyLimit) + "\nUser-agent: *\nDisallow: /" + strings.Repeat(" ", 100<<10))}
	cache := Robots{HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		response := articleResponse(request, "", "text/plain")
		response.Body = body
		return response, nil
	})}}
	if err := cache.Allowed(robotsFixtureContext(), "https://robots.example/news/story"); err != nil {
		t.Fatal("rules beyond the cap were parsed", err)
	}
	if body.read > RobotsBodyLimit+1 {
		t.Fatal("body exceeded download cap", body.read)
	}
	requests := 0
	cache = Robots{HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		requests++
		response := articleResponse(request, "", "text/plain")
		response.StatusCode = http.StatusFound
		response.Header.Set("Location", "http://127.0.0.1/robots.txt")
		return response, nil
	})}}
	if err := cache.Allowed(robotsFixtureContext(), "https://robots.example/news/story"); !errors.Is(err, ErrRobotsUnavailable) || requests != 1 {
		t.Fatal("robots followed private redirect", err, requests)
	}
	requests = 0
	cache = Robots{HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		requests++
		response := articleResponse(request, "", "text/plain")
		response.StatusCode = http.StatusFound
		response.Header.Set("Location", "/redirected-robots")
		return response, nil
	})}}
	if err := cache.Allowed(robotsFixtureContext(), "https://robots.example/news/story"); !errors.Is(err, ErrRobotsUnavailable) || requests != HTTPRedirectLimit+1 {
		t.Fatal("robots exceeded redirect limit", err, requests)
	}
}

func TestRobotsConcurrentRequestsShareOneFetch(t *testing.T) {
	var requests atomic.Int32
	ready, release := make(chan struct{}), make(chan struct{})
	cache := Robots{HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		if requests.Add(1) == 1 {
			close(ready)
		}
		<-release
		return articleResponse(request, "User-agent: *\nAllow: /", "text/plain"), nil
	})}}
	var wait sync.WaitGroup
	for range WebsitePagesPerPoll + 1 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if err := cache.Allowed(robotsFixtureContext(), "https://robots.example/news/story"); err != nil {
				t.Error(err)
			}
		}()
	}
	<-ready
	close(release)
	wait.Wait()
	if requests.Load() != 1 {
		t.Fatal("concurrent Website requests fetched duplicate robots", requests.Load())
	}
}

func TestWebsiteListingRobotsBeforeRequestsAndRedirects(t *testing.T) {
	calls := map[string]int{}
	client := Client{HTTP: &http.Client{Transport: articleRoundTrip(func(request *http.Request) (*http.Response, error) {
		calls[request.URL.Host+request.URL.Path]++
		if request.URL.Path == "/robots.txt" {
			return articleResponse(request, "User-agent: rill\nDisallow: /blocked", "text/plain"), nil
		}
		response := articleResponse(request, "<title>Fictional listing</title>", "text/html")
		if request.URL.Path == "/redirect" {
			response.StatusCode = http.StatusFound
			response.Header.Set("Location", "https://redirected.example/blocked")
		}
		return response, nil
	})}}
	client.Robots = &Robots{HTTP: client.HTTP}
	if _, err := client.ReadWebsiteListing(robotsFixtureContext(), "https://robots.example/blocked"); !errors.Is(err, ErrRobotsDisallowed) {
		t.Fatal(err)
	}
	if calls["robots.example/blocked"] != 0 {
		t.Fatal("requested blocked listing")
	}
	if _, err := client.ReadWebsiteListing(robotsFixtureContext(), "https://robots.example/redirect"); !errors.Is(err, ErrRobotsDisallowed) {
		t.Fatal("redirect bypassed destination robots", err)
	}
	if calls["redirected.example/robots.txt"] != 1 || calls["redirected.example/blocked"] != 0 {
		t.Fatal("redirected listing skipped robots", calls)
	}
	if _, err := client.ReadWebsitePage(robotsFixtureContext(), "https://robots.example/blocked", "https://robots.example/news"); !errors.Is(err, ErrRobotsDisallowed) {
		t.Fatal("item ignored robots", err)
	}
	if calls["robots.example/blocked"] != 0 {
		t.Fatal("requested blocked item")
	}
}
