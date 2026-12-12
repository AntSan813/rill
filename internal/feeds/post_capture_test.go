package feeds

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestPostCaptureUsesLinkedArticleAndPreservesAttribution(t *testing.T) {
	for _, scenario := range []string{"allowed", "blocked", "text", "disabled"} {
		t.Run(scenario, func(t *testing.T) {
			calls := 0
			client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Host != "news.example" || r.URL.Path != "/article" {
					t.Errorf("requested post instead of linked article: %s %s", r.Host, r.URL.Path)
				}
				w.Header().Set("Content-Type", "text/html")
				_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
			})
			source, report := permittedSource(), feedReport()
			source.Kind, source.URL = "bluesky", domain.BlueskyProfileURL("did:plc:abcdefghijklmnopqrstuvwx")
			report.Type, report.LinkedURL = "post", report.URL
			report.URL = domain.BlueskyPostURL("did:plc:abcdefghijklmnopqrstuvwx", "fixture")
			switch scenario {
			case "blocked":
				source.FullerEvidence.AllowedHosts = []string{"other.example"}
			case "text":
				report.LinkedURL = ""
			case "disabled":
				source.FullerEvidence.Enabled = false
			}
			got := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0]
			if scenario == "allowed" {
				if calls != 1 || got.FullerEvidence == nil || got.FullerEvidence.Status != "acquired" || got.FullerEvidence.URL != report.LinkedURL {
					t.Fatal("linked article was not captured", calls, got.FullerEvidence)
				}
			} else {
				if calls != 0 {
					t.Fatal("unpermitted or absent capture target was requested", calls)
				}
				if scenario == "blocked" {
					if got.FullerEvidence == nil || got.FullerEvidence.Status != "not_permitted" {
						t.Fatal("blocked linked article did not retain refusal", got.FullerEvidence)
					}
				} else if got.FullerEvidence != nil {
					t.Fatal("post without enabled capture gained evidence", got.FullerEvidence)
				}
			}
			got.FullerEvidence = nil
			if !reflect.DeepEqual(got, report) {
				t.Fatal("capture changed immutable post attribution", got, report)
			}
		})
	}
}

func TestPostArticlePreparationAndRetryReservationUseCaptureURL(t *testing.T) {
	source, report := permittedSource(), feedReport()
	source.Kind = "bluesky"
	report.ID, report.Type, report.LinkedURL = "post", "post", report.URL
	report.URL = domain.BlueskyPostURL("did:plc:abcdefghijklmnopqrstuvwx", "fixture")
	request := ArticleCaptureRequest{Source: source, Report: report}
	if !request.NeedsCapture(articleFixtureTime) {
		t.Fatal("linked post not eligible for preparation")
	}
	request.Report.LinkedURL = ""
	if request.NeedsCapture(articleFixtureTime) {
		t.Fatal("text-only post eligible for preparation")
	}

	release, err := reserveArticleRetry(context.Background(), source, report)
	if err != nil {
		t.Fatal(err)
	}
	defer release(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if releaseRSS, err := reserveArticleRetry(ctx, source, feedReport()); !errors.Is(err, context.DeadlineExceeded) {
		if releaseRSS != nil {
			releaseRSS(nil)
		}
		t.Fatal("RSS and post bypassed shared capture reservation", err)
	}
	other := source
	other.OwnerID = "other"
	otherRelease, err := reserveArticleRetry(context.Background(), other, feedReport())
	if err != nil {
		t.Fatal(err)
	}
	otherRelease(nil)
}

func TestPostPreparationRequestsLinkedPage(t *testing.T) {
	calls := 0
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Host != "news.example" || r.URL.Path != "/article" {
			t.Errorf("wrong preparation target: %s%s", r.Host, r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
	})
	source, report := permittedSource(), feedReport()
	source.Kind = "bluesky"
	report.ID, report.Type, report.LinkedURL = "post", "post", report.URL
	report.URL = domain.BlueskyPostURL("did:plc:abcdefghijklmnopqrstuvwx", "fixture")
	preparation := ArticlePreparation{Client: client}
	saved := 0
	changed := preparation.CaptureMissing(context.Background(), []ArticleCaptureRequest{{Source: source, Report: report}}, func(_ context.Context, request ArticleCaptureRequest) error {
		saved++
		if request.Report.URL != report.URL || request.Report.FullerEvidence.URL != report.LinkedURL || request.Report.FullerEvidence.Status != "acquired" {
			t.Error("preparation changed post identity or lost linked capture", request.Report)
		}
		return nil
	})
	if !changed || calls != 1 || saved != 1 {
		t.Fatal("post preparation failed", changed, calls, saved)
	}
}
