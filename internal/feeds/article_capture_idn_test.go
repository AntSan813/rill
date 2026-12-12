package feeds

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestArticleCaptureRejectsIDNLookalikesAtEveryHop(t *testing.T) {
	for _, host := range []string{"thehİll.com", "xn--.thehill.com", "xn--abc-.thehill.com", "xn--a.thehill.com"} {
		for _, redirect := range []bool{false, true} {
			name := "initial/" + host
			if redirect {
				name = "redirect/" + host
			}
			t.Run(name, func(t *testing.T) {
				var calls atomic.Int32
				client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) {
					if calls.Add(1) == 1 && redirect {
						w.Header().Set("Location", "https://"+host+"/article")
						w.WriteHeader(http.StatusFound)
						return
					}
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
				})
				source, report := permittedSource(), feedReport()
				source.FullerEvidence.AllowedHosts = []string{"thehill.com"}
				report.URL = "https://" + host + "/article"
				wantCalls, wantFailure := int32(0), "permanent_article_url_not_allowed"
				if redirect {
					report.URL = "https://thehill.com/article"
					wantCalls, wantFailure = 1, "permanent_article_redirect_not_allowed"
				}
				evidence := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0].FullerEvidence
				if calls.Load() != wantCalls || evidence.Status != "not_permitted" || evidence.FailureCode != wantFailure {
					t.Fatalf("invalid IDN escaped article policy: requests=%d want=%d, status=%q failure=%q", calls.Load(), wantCalls, evidence.Status, evidence.FailureCode)
				}
			})
		}
	}
}

func TestArticleCaptureIDNAliasesSharePolitenessGate(t *testing.T) {
	const interval = 50 * time.Millisecond
	for _, fixture := range []struct{ unicode, ascii string }{
		{unicode: "bücher.gate.example", ascii: "xn--bcher-kva.gate.example"},
		{unicode: "thehİll.gate.example", ascii: "xn--thehill-bie.gate.example"},
	} {
		t.Run(fixture.unicode, func(t *testing.T) {
			type arrival struct {
				host string
				at   time.Time
			}
			arrivals := make(chan arrival, 2)
			client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
				arrivals <- arrival{host: r.Host, at: time.Now()}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
			})
			client.ArticleLimits.HostInterval = interval
			source := permittedSource()
			source.FullerEvidence.AllowedHosts = []string{fixture.ascii}
			for _, host := range []string{fixture.unicode, fixture.ascii} {
				report := feedReport()
				report.URL = "https://" + host + "/article"
				evidence := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0].FullerEvidence
				if evidence.Status != "acquired" || evidence.URL != "https://"+fixture.ascii+"/article" {
					t.Fatalf("valid IDN capture lost its actual destination: host=%q status=%q failure=%q capturedURL=%q", host, evidence.Status, evidence.FailureCode, evidence.URL)
				}
			}
			first, second := <-arrivals, <-arrivals
			if first.host != fixture.ascii || second.host != fixture.ascii {
				t.Fatalf("HTTP identity differs from authorized IDNA identity: got %q and %q, want %q", first.host, second.host, fixture.ascii)
			}
			if gap := second.at.Sub(first.at); gap < interval-time.Millisecond {
				t.Fatalf("equivalent IDN requests bypassed host interval: gap=%s, want at least %s", gap, interval)
			}
		})
	}
}
