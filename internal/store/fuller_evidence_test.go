package store_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/store"
)

type fullerRoundTrip func(*http.Request) (*http.Response, error)

func (fn fullerRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func fullerConnector(t *testing.T, db *store.Store, owner, name string) (domain.Source, domain.Connection) {
	t.Helper()
	ctx := context.Background()
	source, err := db.SaveSource(ctx, domain.Source{OwnerID: owner, Name: name, Kind: "rss", URL: "https://example.com/" + name + ".rss", Access: "public", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	var topic domain.Topic
	topics, err := db.Topics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range topics {
		if candidate.Name == "Technology" {
			topic = candidate
		}
	}
	if topic.ID == "" {
		topic, err = db.SaveTopic(ctx, domain.Topic{Name: "Technology", Enabled: true}, 0, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	conn, err := db.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	return source, conn
}

func capturedEvidence(source domain.Source, report domain.Article, text string) *domain.FullerEvidence {
	return &domain.FullerEvidence{Status: "acquired", SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: source.FullerEvidencePolicyHash(), URL: report.URL, CheckedAt: now, AcquiredAt: now, Extractor: "html-main-v1", Text: text, ContentSHA256: domain.SHA256Bytes([]byte("<article>" + text + "</article>")), TextSHA256: domain.SHA256Bytes([]byte(text))}
}

func TestFullerEvidenceReuseEnrichmentHistoryAndStalePolicy(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	source, conn := fullerConnector(t, db, "alice", "permitted")
	excerpt := "A fictional indoor trial."
	text := "This fictional laboratory tested a small navigation system in an indoor course. The supplied report describes three mapped rooms, a slow walking pace, and an operator who stopped each trial at a marked boundary. These details are synthetic evidence for extraction checks, not a claim about real research."
	articleCalls, feedCalls := 0, 0
	clock := now
	client := feeds.Client{Now: func() time.Time { return clock }, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
		body, contentType := "<article>"+text+"</article>", "text/html"
		if strings.HasSuffix(r.URL.Path, ".rss") {
			feedCalls++
			contentType = "application/rss+xml"
			body = `<rss><channel><item><title>Atlas releases an open language model for developers</title><link>https://example.com/atlas</link><description>` + excerpt + `</description><pubDate>` + now.Add(-time.Hour).Format(time.RFC1123Z) + `</pubDate></item></channel></rss>`
		} else {
			articleCalls++
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}
	enricher := acquisition.Enricher{Client: client, EvidenceCache: db}
	values, err := fetchEnrichedRSS(ctx, enricher, source, now)
	if err != nil || articleCalls != 0 {
		t.Fatal("disabled source captured an article", err, articleCalls)
	}
	if _, err = db.ImportSource(ctx, source, []domain.Connection{conn}, values, 0, now); err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(ctx)
	original := stories[0]
	channel, _ := db.EnsureChannel(ctx, domain.DefaultChannel())
	segment := domain.Segment{ID: "fuller-before", StoryID: original.ID, StoryVersion: original.Version, CacheKey: "fuller-before", Sources: original.Sources}
	show := domain.Show{ID: "fuller-before-show", ChannelID: channel.ID, CreatedAt: now, Items: []domain.ShowItem{{SegmentID: segment.ID}}}
	if err = db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Expressly permitted synthetic fixture"}
	source, err = db.SaveSource(ctx, source, source.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	values, err = fetchEnrichedRSS(ctx, enricher, source, now)
	if err != nil || articleCalls != 1 || values[0].FullerEvidence.Status != "acquired" {
		t.Fatal("opt-in did not acquire richer text", err, articleCalls, values)
	}
	imported, err := db.ImportSource(ctx, source, []domain.Connection{conn}, values, 0, now.Add(time.Minute))
	current, _ := db.Story(ctx, original.ID)
	if err != nil || imported.EvidenceOnly != 1 || imported.Developments != 0 || current.Development() != original.Development() || current.LatestPublishedAt != original.LatestPublishedAt || current.Summary != original.Summary {
		t.Fatal("enrichment manufactured a development/freshness reset", imported, current, err)
	}
	firstCapture := *values[0].FullerEvidence
	clock = now.Add(2 * time.Minute)
	values, err = fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || articleCalls != 1 || domain.JSONHash(values[0].FullerEvidence) != domain.JSONHash(firstCapture) {
		t.Fatal("unchanged poll refetched or recreated capture metadata", err, articleCalls, values)
	}
	imported, err = db.ImportSource(ctx, source, []domain.Connection{conn}, values, 0, clock)
	if err != nil || imported.Unchanged != 1 {
		t.Fatal("observation time invented an evidence revision", imported, err)
	}
	detail, _ := db.Report(ctx, current.Sources[0].ID)
	if len(detail.Versions) != 2 || detail.Versions[1].Report.FullerEvidence != nil {
		t.Fatal("report revisions lost original RSS snapshot", detail)
	}
	// A selection-only source edit does not invalidate the capture permission.
	source.Categories = []string{"Research"}
	source, err = db.SaveSource(ctx, source, source.Version, clock)
	if err != nil {
		t.Fatal(err)
	}
	values, err = fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || articleCalls != 1 || values[0].FullerEvidence.SourceVersion != firstCapture.SourceVersion {
		t.Fatal("unchanged policy did not reuse exact old capture", err, articleCalls)
	}
	// Another same-owner feed can replace current report evidence without losing
	// this connector's immutable reusable article capture.
	other, otherConn := fullerConnector(t, db, "alice", "other")
	raw := values[0]
	raw.FullerEvidence = nil
	if _, err = db.ImportSource(ctx, other, []domain.Connection{otherConn}, []domain.Article{raw}, 0, clock); err != nil {
		t.Fatal(err)
	}
	values, err = fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || articleCalls != 1 || values[0].FullerEvidence.Status != "acquired" {
		t.Fatal("shared URL lost per-source capture reuse", err, articleCalls)
	}
	// A changed feed report receives a fresh article capture and the existing
	// development rule, rather than treating acquisition time as reporting.
	excerpt = "A fictional corrected indoor trial specifies different navigation limits."
	text += " A later fictional report states a different maximum navigation distance."
	values, err = fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || articleCalls != 2 || values[0].FullerEvidence.Text == firstCapture.Text {
		t.Fatal("matched changed feed used stale fuller evidence", err, articleCalls)
	}
	imported, err = db.ImportSource(ctx, source, []domain.Connection{conn}, values, 0, clock)
	if err != nil || imported.Developments != 1 {
		t.Fatal("RSS change no longer used existing development rule", imported, err)
	}
	old, _ := db.Segment(ctx, segment.ID)
	if domain.JSONHash(old) != domain.JSONHash(segment) {
		t.Fatal("new capture rewrote historical publication")
	}
	before, _ := db.Report(ctx, current.Sources[0].ID)
	stale := source
	policy := *source.FullerEvidence
	policy.PermissionNote = "Changed explicit permission basis"
	source.FullerEvidence = &policy
	if _, err = db.SaveSource(ctx, source, source.Version, clock); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ImportSource(ctx, stale, []domain.Connection{conn}, values, 0, clock); !errors.Is(err, store.ErrConflict) {
		t.Fatal("obsolete permission policy was imported", err)
	}
	after, _ := db.Report(ctx, current.Sources[0].ID)
	if domain.JSONHash(before.Report) != domain.JSONHash(after.Report) {
		t.Fatal("stale source import changed report")
	}
	if feedCalls != 6 {
		t.Fatal("fixture did not exercise all scheduled checks", feedCalls)
	}
}

func TestFullerEvidenceOriginScopeDoesNotWidenSharedReportSelection(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	first, firstConn := fullerConnector(t, db, "alice", "excerpt-only")
	second, secondConn := fullerConnector(t, db, "alice", "article-permitted")
	report := article("https://example.com/same-report", "Atlas releases an open language model for developers")
	if _, err := db.ImportSource(ctx, first, []domain.Connection{firstConn}, []domain.Article{report}, 0, now); err != nil {
		t.Fatal(err)
	}
	second.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Synthetic permitted article"}
	second, err := db.SaveSource(ctx, second, second.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	report.FullerEvidence = capturedEvidence(second, report, "Private connector's frozen richer evidence")
	if _, err = db.ImportSource(ctx, second, []domain.Connection{secondConn}, []domain.Article{report}, 0, now); err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(ctx)
	channel := domain.DefaultChannel()
	channel.OwnerID = "alice"
	channel.SourceIDs = []string{first.ID}
	scoped, err := db.ScopeStories(ctx, channel, stories)
	if err != nil || len(scoped) != 1 || len(scoped[0].Sources) != 1 || scoped[0].Sources[0].FullerEvidence != nil {
		t.Fatal("unselected article origin leaked via shared report URL", scoped, err)
	}
	channel.SourceIDs = []string{second.ID}
	scoped, err = db.ScopeStories(ctx, channel, stories)
	if err != nil || scoped[0].Sources[0].FullerEvidence == nil {
		t.Fatal("selected article origin lost its evidence", scoped, err)
	}
	channel.SourceIDs = nil
	scoped, err = db.ScopeStories(ctx, channel, stories)
	if err != nil || scoped[0].Sources[0].FullerEvidence == nil {
		t.Fatal("implicit permitted sources lost capture", err)
	}
	second.Enabled = false
	if _, err = db.SaveSource(ctx, second, second.Version, now); err != nil {
		t.Fatal(err)
	}
	scoped, err = db.ScopeStories(ctx, channel, stories)
	if err != nil || len(scoped) != 1 || scoped[0].Sources[0].FullerEvidence != nil || stories[0].Sources[0].FullerEvidence == nil {
		t.Fatal("implicit deselection leaked text or mutated old snapshot", scoped, err)
	}
	channel.OwnerID = "bob"
	scoped, err = db.ScopeStories(ctx, channel, stories)
	if err != nil || len(scoped) != 0 {
		t.Fatal("another owner received private acquired evidence", scoped, err)
	}
	cache, err := db.ReusableFullerEvidence(ctx, domain.Source{ID: second.ID, OwnerID: "bob", Version: second.Version, Kind: second.Kind, URL: second.URL, FullerEvidence: second.FullerEvidence}, []domain.Article{report})
	if err != nil || len(cache) != 0 {
		t.Fatal("capture cache crossed account scope", cache, err)
	}
}

func enableFullerConnector(t *testing.T, db *store.Store, owner, name string) (domain.Source, domain.Connection) {
	t.Helper()
	source, connection := fullerConnector(t, db, owner, name)
	source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Permitted synthetic retry fixture"}
	source, err := db.SaveSource(context.Background(), source, source.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	connections, err := db.Connections(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, current := range connections {
		if current.SourceID == source.ID {
			connection = current
		}
	}
	return source, connection
}

func TestFullerEvidencePreparationUsesURLCooldownAcrossSameOwnerSources(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	first, firstConnection := enableFullerConnector(t, db, "alice", "cooldown-first")
	second, secondConnection := enableFullerConnector(t, db, "alice", "cooldown-second")
	report := article("https://example.com/shared-cooldown", "Atlas releases an open language model for developers")
	clock := now
	calls := 0
	client := feeds.Client{Now: func() time.Time { return clock }, ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": []string{"86400"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}}
	captured := client.EnrichReports(ctx, first, []domain.Article{report}, nil)
	if _, err := db.ImportSource(ctx, first, []domain.Connection{firstConnection}, captured, 0, clock); err != nil {
		t.Fatal(err)
	}
	// A second feed has the same canonical URL, but supplies no capture metadata.
	// It must not erase the publisher's URL cooldown or inherit first's text.
	report.URL = "https://EXAMPLE.com/shared-cooldown?utm_source=second#feed"
	if _, err := db.ImportSource(ctx, second, []domain.Connection{secondConnection}, []domain.Article{report}, 0, clock.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal(stories, err)
	}
	channel := domain.DefaultChannel()
	channel.OwnerID, channel.SourceIDs = "alice", []string{second.ID}
	clock = now.Add(2 * time.Minute)
	candidates, err := db.FullerEvidenceCandidates(ctx, channel, stories[0], clock)
	if err != nil {
		t.Fatal(err)
	}
	preparer := feeds.ArticlePreparation{Client: client}
	preparer.CaptureMissing(ctx, candidates, db.SaveFullerEvidence)
	if calls != 1 || len(candidates) != 0 {
		t.Fatalf("preparation bypassed same-owner canonical URL's 24-hour cooldown: requests=%d candidates=%d", calls, len(candidates))
	}
	retries, err := db.FullerEvidenceRetryStates(ctx, second, []domain.Article{report})
	canonical, _ := domain.CanonicalURL(report.URL)
	if err != nil || !retries[canonical].NextAttemptAt.Equal(now.Add(24*time.Hour)) {
		t.Fatal("scheduled refresh did not share the same URL cooldown", retries, err)
	}
	// Reading the same cooldown for refresh must not invent an attempt by B.
	enricher := acquisition.Enricher{Client: client, EvidenceCache: db}
	unchanged, err := enricher.EnrichReports(ctx, second, []domain.Article{report})
	if err != nil || calls != 1 || unchanged[0].FullerEvidence != nil {
		t.Fatal("no-dispatch refresh invented capture evidence", unchanged, calls, err)
	}
	if _, err = db.ImportSource(ctx, second, []domain.Connection{secondConnection}, unchanged, 0, clock); err != nil {
		t.Fatal(err)
	}
	stats, err := db.SourceCaptureStats(ctx, "alice", now.Add(-time.Minute), clock)
	if err != nil {
		t.Fatal(err)
	}
	for _, stat := range stats {
		if stat.SourceID == first.ID && stat.Attempted != 1 || stat.SourceID == second.ID && stat.Attempted != 0 {
			t.Fatal("URL cooldown was attributed as another source's network attempt", stats)
		}
	}
	// Separate owners retain separate URL admission histories.
	other, otherConnection := enableFullerConnector(t, db, "bob", "cooldown-other-owner")
	if _, err = db.ImportSource(ctx, other, []domain.Connection{otherConnection}, []domain.Article{report}, 0, clock); err != nil {
		t.Fatal(err)
	}
	all, err := db.Stories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, story := range all {
		if story.AcquisitionScope != "bob" {
			continue
		}
		channel.OwnerID, channel.SourceIDs = "bob", []string{other.ID}
		candidates, err = db.FullerEvidenceCandidates(ctx, channel, story, clock)
		if err != nil || len(candidates) != 1 {
			t.Fatal("another owner's cooldown suppressed an unrelated owner", candidates, err)
		}
		preparer.CaptureMissing(ctx, candidates, db.SaveFullerEvidence)
	}
	if calls != 2 {
		t.Fatal("independent owner did not receive its own attempt", calls)
	}
	clock = now.Add(24 * time.Hour)
	channel.OwnerID, channel.SourceIDs = "alice", []string{second.ID}
	candidates, err = db.FullerEvidenceCandidates(ctx, channel, stories[0], clock)
	if err != nil || len(candidates) != 1 || candidates[0].Retry == nil || candidates[0].Retry.AttemptCount != 1 || candidates[0].Report.FullerEvidence != nil || candidates[0].Source.ID != second.ID {
		t.Fatal("elapsed URL cooldown did not preserve attempt count/current source provenance", candidates, err)
	}
}

func TestFullerEvidenceOverlappingRefreshAndPreparationKeepLongestRetry(t *testing.T) {
	for _, last := range []string{"preparation", "refresh"} {
		t.Run(last+" persists last", func(t *testing.T) {
			ctx := context.Background()
			db, request, story := articlePreparationFixture(t)
			clock := now
			status := http.StatusTooManyRequests
			client := feeds.Client{Now: func() time.Time { return clock }, ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
				header := http.Header{}
				if status == http.StatusTooManyRequests {
					header.Set("Retry-After", "86400")
				}
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			})}}
			connections, err := db.Connections(ctx)
			if err != nil {
				t.Fatal(err)
			}
			candidates, err := db.FullerEvidenceCandidates(ctx, domain.DefaultChannel(), story, clock)
			if err != nil || len(candidates) != 1 {
				t.Fatal(candidates, err)
			}
			var refresh domain.Article
			var preparation feeds.ArticleCaptureRequest
			prepare := func() {
				preparer := feeds.ArticlePreparation{Client: client}
				preparer.CaptureMissing(ctx, candidates, func(_ context.Context, captured feeds.ArticleCaptureRequest) error {
					preparation = captured
					return nil
				})
			}
			refreshResult := func() {
				enricher := acquisition.Enricher{Client: client, EvidenceCache: db}
				values, captureErr := enricher.EnrichReports(ctx, request.Source, []domain.Article{request.Report})
				if captureErr != nil {
					t.Fatal(captureErr)
				}
				refresh = values[0]
			}
			// Both paths make their retry decision from attempt zero before either
			// result is committed. Persist the long 429 result before the short 503.
			if last == "preparation" {
				refreshResult()
				status = http.StatusServiceUnavailable
				prepare()
			} else {
				prepare()
				status = http.StatusServiceUnavailable
				refreshResult()
			}
			if refresh.FullerEvidence.AttemptCount != 1 || preparation.Report.FullerEvidence == nil || preparation.Report.FullerEvidence.AttemptCount != 1 {
				t.Fatal("fixture did not overlap equal-count decisions", refresh, preparation)
			}
			persistRefresh := func() {
				if _, err := db.ImportSource(ctx, request.Source, connections, []domain.Article{refresh}, 0, clock); err != nil {
					t.Fatal(err)
				}
			}
			persistPreparation := func() {
				if err := db.SaveFullerEvidence(ctx, preparation); err != nil {
					t.Fatal(err)
				}
			}
			if last == "preparation" {
				persistRefresh()
				persistPreparation()
			} else {
				persistPreparation()
				persistRefresh()
			}
			saved, err := db.Report(ctx, request.Report.ID)
			if err != nil || saved.Report.FullerEvidence == nil || saved.Report.FullerEvidence.AttemptCount != 1 || !saved.Report.FullerEvidence.NextAttemptAt.Equal(now.Add(24*time.Hour)) {
				t.Fatalf("overlapping 503 shortened 429's 24-hour deadline: capture=%+v err=%v", saved.Report.FullerEvidence, err)
			}
			cache, err := db.ReusableFullerEvidence(ctx, request.Source, []domain.Article{request.Report})
			if err != nil || !cache[request.Report.URL].FullerEvidence.NextAttemptAt.Equal(now.Add(24*time.Hour)) {
				t.Fatal("refresh cache lost merged retry state", cache, err)
			}
			candidates, err = db.FullerEvidenceCandidates(ctx, domain.DefaultChannel(), story, now.Add(2*time.Minute))
			if err != nil || len(candidates) != 0 {
				t.Fatal("stale story snapshot bypassed committed retry state", candidates, err)
			}
			// An older result arriving after a second attempt cannot move either
			// persisted counter or deadline backwards.
			nextAttempt := preparation
			capture := *nextAttempt.Report.FullerEvidence
			capture.AttemptCount, capture.NextAttemptAt = 2, now.Add(48*time.Hour)
			nextAttempt.Report.FullerEvidence = &capture
			if err := db.SaveFullerEvidence(ctx, nextAttempt); err != nil {
				t.Fatal(err)
			}
			persistRefresh()
			saved, err = db.Report(ctx, request.Report.ID)
			if err != nil || saved.Report.FullerEvidence.AttemptCount != 2 || !saved.Report.FullerEvidence.NextAttemptAt.Equal(now.Add(48*time.Hour)) {
				t.Fatal("stale result reduced the URL counter/deadline", saved.Report.FullerEvidence, err)
			}
			older := *refresh.FullerEvidence
			older.NextAttemptAt = now.Add(72 * time.Hour)
			refresh.FullerEvidence = &older
			persistRefresh()
			retries, err := db.FullerEvidenceRetryStates(ctx, request.Source, []domain.Article{request.Report})
			if err != nil || retries[request.Report.URL].AttemptCount != 2 || !retries[request.Report.URL].NextAttemptAt.Equal(now.Add(72*time.Hour)) {
				t.Fatal("lower-count result's longer cooldown was discarded", retries, err)
			}
		})
	}
}

func TestFullerEvidencePermanentRecheckIsOneTotalButSuccessIsNotTerminal(t *testing.T) {
	for _, succeeds := range []bool{false, true} {
		t.Run(map[bool]string{false: "permanent refusal", true: "success"}[succeeds], func(t *testing.T) {
			ctx := context.Background()
			db := database(t)
			source, connection := enableFullerConnector(t, db, "alice", "permanent-history")
			report := article("https://example.com/permanent-history", "Atlas releases an open language model for developers")
			clock, calls := now, 0
			client := feeds.Client{Now: func() time.Time { return clock }, ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				status, body := http.StatusForbidden, ""
				if calls == 2 && succeeds {
					status, body = http.StatusOK, "<article>"+strings.Repeat("Permitted fictional reporting detail for a successful recheck. ", 20)+"</article>"
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})}}
			enricher := acquisition.Enricher{Client: client, EvidenceCache: db}
			for _, at := range []time.Time{now, now.Add(24 * time.Hour)} {
				clock = at
				values, err := enricher.EnrichReports(ctx, source, []domain.Article{report})
				if err != nil {
					t.Fatal(err)
				}
				if _, err = db.ImportSource(ctx, source, []domain.Connection{connection}, values, 0, clock); err != nil {
					t.Fatal(err)
				}
			}
			other, otherConnection := enableFullerConnector(t, db, "alice", "permanent-history-other")
			if _, err := db.ImportSource(ctx, other, []domain.Connection{otherConnection}, []domain.Article{report}, 0, clock); err != nil {
				t.Fatal(err)
			}
			stories, err := db.Stories(ctx)
			if err != nil || len(stories) != 1 {
				t.Fatal(stories, err)
			}
			channel := domain.DefaultChannel()
			channel.OwnerID, channel.SourceIDs = "alice", []string{other.ID}
			candidates, err := db.FullerEvidenceCandidates(ctx, channel, stories[0], now.Add(30*24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			if !succeeds && len(candidates) != 0 {
				t.Fatal("same-owner connector regained a permanent recheck after it was consumed", candidates)
			}
			if succeeds && (len(candidates) != 1 || candidates[0].Report.FullerEvidence != nil || candidates[0].Retry == nil || candidates[0].Retry.AttemptCount != 2 || !candidates[0].Retry.PermanentRechecked || !candidates[0].Retry.PermanentFailure) {
				t.Fatal("successful recheck poisoned URL retry state or shared another connector's text", candidates)
			}
			if calls != 2 {
				t.Fatal("fixture did not make exactly the first attempt and one recheck", calls)
			}
		})
	}
}

func TestFullerEvidenceLegacyURLCooldownFallbackIsReadOnly(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-retries.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	source, connection := enableFullerConnector(t, db, "alice", "legacy-retry")
	report := article("https://example.com/legacy-history", "Atlas releases an open language model for developers")
	// Older captures have no attempt counter or explicit next-attempt timestamp.
	report.FullerEvidence = &domain.FullerEvidence{SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: source.FullerEvidencePolicyHash(), URL: report.URL, CheckedAt: now, Status: "fetch_failed", FailureCode: "http_403"}
	if _, err = db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{report}, 0, now); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal(stories, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer fixture.Close()
	if _, err = fixture.ExecContext(ctx, "DROP TABLE fuller_evidence_retries"); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	assertEmpty := func() {
		t.Helper()
		var count int
		if err := fixture.QueryRowContext(ctx, "SELECT count(*) FROM fuller_evidence_retries").Scan(&count); err != nil || count != 0 {
			t.Fatal("startup/read rewrote historical retry state", count, err)
		}
	}
	assertEmpty()
	retries, err := db.FullerEvidenceRetryStates(ctx, source, []domain.Article{report})
	if err != nil || retries[report.URL].AttemptCount != 0 || !retries[report.URL].NextAttemptAt.Equal(now.Add(24*time.Hour)) {
		t.Fatal("legacy indexed history fallback lost its cooldown or invented an attempt count", retries, err)
	}
	stories[0].Sources[0].FullerEvidence = nil
	channel := domain.DefaultChannel()
	channel.OwnerID, channel.SourceIDs = "alice", []string{source.ID}
	candidates, err := db.FullerEvidenceCandidates(ctx, channel, stories[0], now.Add(2*time.Minute))
	if err != nil || len(candidates) != 0 {
		t.Fatal("preparation bypassed legacy URL cooldown", candidates, err)
	}
	assertEmpty()
}

func TestFullerEvidencePermanentObservationSurvivesOverlappingTransient(t *testing.T) {
	ctx := context.Background()
	db, request, story := articlePreparationFixture(t)
	clock, status, calls := now, http.StatusForbidden, 0
	client := feeds.Client{Now: func() time.Time { return clock }, ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}}
	candidates, err := db.FullerEvidenceCandidates(ctx, domain.DefaultChannel(), story, clock)
	if err != nil || len(candidates) != 1 {
		t.Fatal(candidates, err)
	}
	// Both attempts are admitted from the same count-zero pre-result snapshot.
	permanent := client.EnrichReports(ctx, request.Source, []domain.Article{request.Report}, nil)
	status = http.StatusServiceUnavailable
	var transient feeds.ArticleCaptureRequest
	preparer := feeds.ArticlePreparation{Client: client}
	preparer.CaptureMissing(ctx, candidates, func(_ context.Context, value feeds.ArticleCaptureRequest) error { transient = value; return nil })
	connections, err := db.Connections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ImportSource(ctx, request.Source, connections, permanent, 0, clock); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveFullerEvidence(ctx, transient); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || permanent[0].FullerEvidence.AttemptCount != 1 || transient.Report.FullerEvidence.AttemptCount != 1 {
		t.Fatal("overlap fixture did not produce equal-count results", calls, permanent, transient)
	}

	// At the preserved 24-hour deadline, the next permanent refusal must
	// consume the URL's sole permanent recheck, regardless of latest status.
	clock, status = now.Add(24*time.Hour), http.StatusForbidden
	enricher := acquisition.Enricher{Client: client, EvidenceCache: db}
	rechecked, err := enricher.EnrichReports(ctx, request.Source, []domain.Article{request.Report})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("after first permanent recheck: calls=%d outcome=%+v", calls, rechecked[0].FullerEvidence)
	if !rechecked[0].FullerEvidence.PermanentRechecked {
		t.Error("transient overlap erased the initial permanent observation and granted another recheck")
	}
	if _, err = db.ImportSource(ctx, request.Source, connections, rechecked, 0, clock); err != nil {
		t.Fatal(err)
	}
	clock = now.Add(48 * time.Hour)
	if _, err = enricher.EnrichReports(ctx, request.Source, []domain.Article{request.Report}); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("URL exceeded one permanent recheck total: calls=%d, want 3 (initial permanent + overlapping transient + one recheck)", calls)
	}
}

func fetchEnrichedRSS(ctx context.Context, enricher acquisition.Enricher, source domain.Source, now time.Time) ([]domain.Article, error) {
	result, err := (acquisition.RSS{Client: enricher.Client}).Fetch(ctx, source, now)
	if err != nil {
		return nil, err
	}
	return enricher.EnrichReports(ctx, source, result.Reports)
}
