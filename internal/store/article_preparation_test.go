package store_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/store"
)

func articlePreparationFixture(t *testing.T) (*store.Store, feeds.ArticleCaptureRequest, domain.Story) {
	t.Helper()
	ctx := context.Background()
	db := database(t)
	source, _ := fullerConnector(t, db, "", "just-in-time")
	source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Synthetic permitted article"}
	source, err := db.SaveSource(ctx, source, source.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	report := article("https://example.com/atlas", "Atlas releases an open language model for developers")
	report.FullerEvidence = &domain.FullerEvidence{Status: "limit_reached", FailureCode: "source_request_limit", SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: source.FullerEvidencePolicyHash(), CheckedAt: now}
	connections, err := db.Connections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ImportSource(ctx, source, connections, []domain.Article{report}, 0, now); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal(stories, err)
	}
	return db, feeds.ArticleCaptureRequest{Source: source, Report: stories[0].Sources[0]}, stories[0]
}

func TestArticlePreparationPersistsEvidenceOnlyAndReusesCapture(t *testing.T) {
	ctx := context.Background()
	db, request, before := articlePreparationFixture(t)
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	requests, err := db.FullerEvidenceCandidates(ctx, channel, before, now)
	if err != nil || len(requests) != 1 || requests[0].Source.ID != request.Source.ID {
		t.Fatal("missing permitted source association", requests, err)
	}
	request.Report.FullerEvidence = capturedEvidence(request.Source, request.Report, "Additional frozen synthetic reporting.")
	request.Report.FullerEvidence.AcquiredAt = now.Add(time.Minute)
	if err = db.SaveFullerEvidence(ctx, request); err != nil {
		t.Fatal(err)
	}
	after, err := db.Story(ctx, before.ID)
	if err != nil || after.Version != before.Version+1 || after.Development() != before.Development() || after.LatestPublishedAt != before.LatestPublishedAt || after.FirstSeen != before.FirstSeen || after.Summary != before.Summary {
		t.Fatal("article preparation advanced reporting identity/freshness", before, after, err)
	}
	detail, err := db.Report(ctx, request.Report.ID)
	if err != nil || len(detail.Versions) != 2 || detail.Report.FullerEvidence.Status != "acquired" || detail.Versions[1].Report.FullerEvidence.Status != "limit_reached" {
		t.Fatal("capture outcome/revision not visible on saved report", detail, err)
	}
	reusable, err := db.ReusableFullerEvidence(ctx, request.Source, []domain.Article{request.Report})
	if err != nil || domain.JSONHash(reusable[request.Report.URL].FullerEvidence) != domain.JSONHash(request.Report.FullerEvidence) {
		t.Fatal("just-in-time capture not reusable by background refresh", reusable, err)
	}
	requests, err = db.FullerEvidenceCandidates(ctx, channel, after, now)
	if err != nil || len(requests) != 0 {
		t.Fatal("saved capture was still missing", requests, err)
	}
	// A delayed second success must not replace an already acquired capture.
	request.Report.FullerEvidence = capturedEvidence(request.Source, request.Report, "Later result must not replace the first success.")
	if err = db.SaveFullerEvidence(ctx, request); err != nil {
		t.Fatal(err)
	}
	still, _ := db.Report(ctx, request.Report.ID)
	if domain.JSONHash(still) != domain.JSONHash(detail) {
		t.Fatal("concurrent capture overwrote better saved evidence")
	}
}

func TestArticlePreparationRejectsStaleCapture(t *testing.T) {
	for _, scenario := range []string{"source version", "feed changed", "wrong association", "wrong scope", "failed capture"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			db, request, _ := articlePreparationFixture(t)
			request.Report.FullerEvidence = capturedEvidence(request.Source, request.Report, "Frozen permitted synthetic reporting.")
			switch scenario {
			case "source version":
				replacement := request.Source
				replacement.Enabled = false
				if _, err := db.SaveSource(ctx, replacement, replacement.Version, now); err != nil {
					t.Fatal(err)
				}
			case "feed changed":
				changed := request.Report
				changed.FullerEvidence = nil
				changed.Excerpt = "New reporting replaces the feed evidence while an article is being acquired."
				connections, _ := db.Connections(ctx)
				if _, err := db.ImportSource(ctx, request.Source, connections, []domain.Article{changed}, 0, now); err != nil {
					t.Fatal(err)
				}
			case "wrong association":
				other, _ := fullerConnector(t, db, "", "unrelated")
				other.FullerEvidence = request.Source.FullerEvidence
				var err error
				request.Source, err = db.SaveSource(ctx, other, other.Version, now)
				if err != nil {
					t.Fatal(err)
				}
				request.Report.FullerEvidence = capturedEvidence(request.Source, request.Report, "Not from this report's source.")
			case "wrong scope":
				request.Report.AcquisitionScope = "another-owner"
			case "failed capture":
				request.Report.FullerEvidence = &domain.FullerEvidence{Status: "fetch_failed", FailureCode: "http_503"}
			}
			before, _ := db.Report(ctx, request.Report.ID)
			if err := db.SaveFullerEvidence(ctx, request); !errors.Is(err, store.ErrConflict) {
				t.Fatal("stale/unassociated capture persisted", scenario, err)
			}
			after, _ := db.Report(ctx, request.Report.ID)
			if domain.JSONHash(before) != domain.JSONHash(after) {
				t.Fatal("rejected capture changed saved report")
			}
		})
	}
}

func TestArticlePreparationSuccessSurvivesOverlappingRefreshFallback(t *testing.T) {
	for _, fallback := range []string{"missing", "limit_reached"} {
		t.Run(fallback, func(t *testing.T) {
			ctx := context.Background()
			db, request, _ := articlePreparationFixture(t)
			stale := request.Report
			if fallback == "missing" {
				stale.FullerEvidence = nil
			}
			request.Report.FullerEvidence = capturedEvidence(request.Source, request.Report, "Completed just-in-time capture.")
			if err := db.SaveFullerEvidence(ctx, request); err != nil {
				t.Fatal(err)
			}
			before, _ := db.Report(ctx, request.Report.ID)
			connections, _ := db.Connections(ctx)
			if _, err := db.ImportSource(ctx, request.Source, connections, []domain.Article{stale}, 0, now.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			after, _ := db.Report(ctx, request.Report.ID)
			if after.Report.FullerEvidence == nil || after.Report.FullerEvidence.Status != "acquired" || domain.JSONHash(after.Versions) != domain.JSONHash(before.Versions) {
				t.Fatal("overlapping refresh erased a successful capture", before, after)
			}
			stale.Excerpt = "Changed RSS reporting must not inherit the previous article text."
			stale.FullerEvidence = nil
			if _, err := db.ImportSource(ctx, request.Source, connections, []domain.Article{stale}, 0, now.Add(2*time.Minute)); err != nil {
				t.Fatal(err)
			}
			changed, _ := db.Report(ctx, request.Report.ID)
			if changed.Report.FullerEvidence != nil {
				t.Fatal("changed feed reused an unrelated old capture", changed)
			}
		})
	}
}

func TestArticlePreparationDoesNotRetainRemovedInFeedText(t *testing.T) {
	ctx := context.Background()
	db, request, _ := articlePreparationFixture(t)
	full := request.Report
	full.FullerEvidence = capturedEvidence(request.Source, full, "Full embedded feed article that the next feed response removes.")
	full.FullerEvidence.Status, full.FullerEvidence.Extractor = "in_feed", "feed-text-v1"
	full.FullerEvidence.PolicySHA256 = request.Source.InFeedEvidenceHash()
	connections, _ := db.Connections(ctx)
	if _, err := db.ImportSource(ctx, request.Source, connections, []domain.Article{full}, 0, now); err != nil {
		t.Fatal(err)
	}
	// The summary is unchanged, but content:encoded no longer supplies an article.
	full.FullerEvidence = nil
	if _, err := db.ImportSource(ctx, request.Source, connections, []domain.Article{full}, 0, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	after, err := db.Report(ctx, full.ID)
	if err != nil || after.Report.FullerEvidence != nil {
		t.Fatal("removed embedded feed text was resurrected", after, err)
	}
}

func TestArticlePreparationCandidatesRespectSourceAndOwnerScope(t *testing.T) {
	ctx := context.Background()
	db, request, story := articlePreparationFixture(t)
	channel := domain.DefaultChannel()
	channel.SourceIDs = []string{"unselected"}
	if candidates, err := db.FullerEvidenceCandidates(ctx, channel, story, now); err != nil || len(candidates) != 0 {
		t.Fatal("unselected connector authorized a fetch", candidates, err)
	}
	channel.SourceIDs = []string{request.Source.ID}
	channel.TopicIDs = []string{"unselected-topic"}
	if candidates, err := db.FullerEvidenceCandidates(ctx, channel, story, now); err != nil || len(candidates) != 0 {
		t.Fatal("unselected topic association authorized a fetch", candidates, err)
	}
	channel.TopicIDs = nil
	story.AcquisitionScope = "another-owner"
	story.Sources[0].AcquisitionScope = "another-owner"
	if candidates, err := db.FullerEvidenceCandidates(ctx, channel, story, now); err != nil || len(candidates) != 0 {
		t.Fatal("other owner's story authorized a fetch", candidates, err)
	}
}

func TestFullerEvidenceRefreshDrainsLimitReached(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	source, _ := fullerConnector(t, db, "", "drain")
	source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Synthetic permitted article"}
	source, err := db.SaveSource(ctx, source, source.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	connections, err := db.Connections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	requests := []domain.Article{}
	for _, path := range []string{"one", "two", "three"} {
		requests = append(requests, article("https://example.com/"+path, "Atlas releases an open language model for developers"))
	}
	calls := 0
	client := feeds.Client{ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond, MaxRequests: 2}, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader("<article>" + strings.Repeat("More synthetic permitted reporting detail. ", 60) + "</article>")), Request: r}, nil
	})}, Now: func() time.Time { return now }}
	first := client.EnrichReports(feeds.WithFullerEvidenceBudget(ctx, client.ArticleLimits), source, requests, nil)
	if calls != 2 || first[2].FullerEvidence.Status != "limit_reached" {
		t.Fatal("fixture did not exhaust source budget", calls, first)
	}
	if _, err = db.ImportSource(ctx, source, connections, first, 0, now); err != nil {
		t.Fatal(err)
	}
	reusable, err := db.ReusableFullerEvidence(ctx, source, requests)
	if err != nil || len(reusable) != 3 || reusable[requests[2].URL].FullerEvidence.Status != "limit_reached" {
		t.Fatal("refresh lost successful capture reuse or pending retry state", reusable, err)
	}
	second := client.EnrichReports(feeds.WithFullerEvidenceBudget(ctx, client.ArticleLimits), source, requests, reusable)
	if calls != 3 || second[2].FullerEvidence.Status != "acquired" {
		t.Fatal("later refresh did not drain limit_reached", calls, second)
	}
	if _, err = db.ImportSource(ctx, source, connections, second, 0, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	detail, err := db.Report(ctx, domain.Hash(requests[2].URL))
	if err != nil || detail.Report.FullerEvidence.Status != "acquired" || len(detail.Versions) != 2 {
		t.Fatal("later acquired result was not persisted", detail, err)
	}
}
