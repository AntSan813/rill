package store_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/store"
)

func TestInFeedCaptureReuseBodyChangesAndOriginScope(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	source, conn := fullerConnector(t, db, "alice", "full-feed")
	body := strings.Repeat("Synthetic article evidence for the fictional open model. ", 400)
	clock := now
	calls := 0
	client := feeds.Client{Now: func() time.Time { return clock }, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != source.URL {
			t.Fatal("in-feed capture fetched an article", r.URL)
		}
		raw := `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><title>Atlas releases an open language model for developers</title><link>https://example.com/atlas-full-feed</link><description>Fictional short publisher summary.</description><content:encoded><![CDATA[<p>` + body + `</p>]]></content:encoded><pubDate>` + now.Add(-time.Hour).Format(time.RFC1123Z) + `</pubDate></item></channel></rss>`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/rss+xml"}}, Body: io.NopCloser(strings.NewReader(raw)), Request: r}, nil
	})}}
	enricher := acquisition.Enricher{Client: client, EvidenceCache: db}
	reports, err := fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || len(reports) != 1 || reports[0].FullerEvidence == nil {
		t.Fatal("disabled article-fetch policy lost in-feed full text", reports, err)
	}
	if _, err = db.ImportSource(ctx, source, []domain.Connection{conn}, reports, 0, clock); err != nil {
		t.Fatal("valid in-feed provenance rejected at import", err)
	}
	first := *reports[0].FullerEvidence
	stories, _ := db.Stories(ctx)
	original := stories[0]
	if original.Summary != reports[0].Excerpt || original.Summary != "Fictional short publisher summary." || len(first.Text) != domain.FullerEvidenceTextLimit {
		t.Fatal("listener summary contains article body or capture is too short", original, first)
	}
	clock = now.Add(time.Minute)
	reports, err = fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || domain.JSONHash(first) != domain.JSONHash(reports[0].FullerEvidence) {
		t.Fatal("unchanged poll changed immutable capture dates", reports, err)
	}
	imported, err := db.ImportSource(ctx, source, []domain.Connection{conn}, reports, 0, clock)
	if err != nil || imported.Unchanged != 1 {
		t.Fatal("unchanged feed invented an evidence revision", imported, err)
	}
	// Article-request settings do not govern content already delivered in RSS.
	source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"other.example"}}
	source, err = db.SaveSource(ctx, source, source.Version, clock)
	if err != nil {
		t.Fatal(err)
	}
	reports, err = fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || domain.JSONHash(first) != domain.JSONHash(reports[0].FullerEvidence) {
		t.Fatal("new request settings invalidated feed capture", reports, err)
	}
	// Changing only text past the 12,000-character capture cap still changes its
	// content hash, while preserving the report's meaningful-development clock.
	body += " Additional uncaptured synthetic evidence."
	clock = now.Add(2 * time.Minute)
	reports, err = fetchEnrichedRSS(ctx, enricher, source, clock)
	if err != nil || reports[0].FullerEvidence.ContentSHA256 == first.ContentSHA256 || reports[0].FullerEvidence.TextSHA256 != first.TextSHA256 || !reports[0].FullerEvidence.AcquiredAt.Equal(clock) {
		t.Fatal("body beyond excerpt/capture reused stale evidence", reports, err)
	}
	imported, err = db.ImportSource(ctx, source, []domain.Connection{conn}, reports, 0, clock)
	current, _ := db.Story(ctx, original.ID)
	if err != nil || imported.EvidenceOnly != 1 || imported.Developments != 0 || current.Development() != original.Development() || current.LatestPublishedAt != original.LatestPublishedAt || current.Summary != original.Summary {
		t.Fatal("in-feed enrichment manufactured a development or freshness", imported, current, err)
	}
	channel := domain.DefaultChannel()
	channel.OwnerID, channel.SourceIDs = "alice", []string{source.ID}
	for _, enabled := range []bool{true, false} {
		source.FullerEvidence.Enabled = enabled
		source, err = db.SaveSource(ctx, source, source.Version, clock)
		if err != nil {
			t.Fatal(err)
		}
		scoped, err := db.ScopeStories(ctx, channel, []domain.Story{current})
		if err != nil || len(scoped) != 1 || scoped[0].Sources[0].FullerEvidence == nil {
			t.Fatal("selected feed lost full text when fetch switch changed", enabled, scoped, err)
		}
	}
	other, otherConn := fullerConnector(t, db, "alice", "other-feed")
	plain := reports[0]
	plain.FullerEvidence = nil
	if _, err = db.ImportSource(ctx, other, []domain.Connection{otherConn}, []domain.Article{plain}, 0, clock); err != nil {
		t.Fatal(err)
	}
	channel.SourceIDs = []string{other.ID}
	scoped, err := db.ScopeStories(ctx, channel, []domain.Story{current})
	if err != nil || len(scoped) != 1 || scoped[0].Sources[0].FullerEvidence != nil || current.Sources[0].FullerEvidence == nil {
		t.Fatal("unselected feed origin leaked through a shared report URL", scoped, err)
	}
	channel.OwnerID = "bob"
	scoped, err = db.ScopeStories(ctx, channel, []domain.Story{current})
	if err != nil || len(scoped) != 0 {
		t.Fatal("in-feed evidence crossed owner scope", scoped, err)
	}
	oldCapture := *reports[0].FullerEvidence
	source.URL = "https://example.com/replaced-feed.rss"
	source, err = db.SaveSource(ctx, source, source.Version, clock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ImportSource(ctx, source, []domain.Connection{conn}, reports, 0, clock); !errors.Is(err, store.ErrConflict) {
		t.Fatal("changed feed accepted obsolete in-feed origin", err)
	}
	channel.OwnerID, channel.SourceIDs = "alice", []string{source.ID}
	scoped, err = db.ScopeStories(ctx, channel, []domain.Story{current})
	if err != nil || len(scoped) != 1 || scoped[0].Sources[0].FullerEvidence != nil || oldCapture.PolicySHA256 == source.InFeedEvidenceHash() {
		t.Fatal("replaced feed retained old origin text", scoped, err)
	}
	if calls != 4 {
		t.Fatal("unexpected feed/article request count", calls)
	}
}

func TestInFeedCaptureMigrationPreservesDevelopmentAndOldReport(t *testing.T) {
	for _, capturedBefore := range []bool{false, true} {
		t.Run(map[bool]string{false: "feed-only", true: "web-capture"}[capturedBefore], func(t *testing.T) {
			ctx := context.Background()
			db := database(t)
			source, conn := fullerConnector(t, db, "alice", "legacy-full-feed")
			if capturedBefore {
				source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}}
				var err error
				source, err = db.SaveSource(ctx, source, source.Version, now)
				if err != nil {
					t.Fatal(err)
				}
				connections, err := db.Connections(ctx)
				if err != nil {
					t.Fatal(err)
				}
				for _, current := range connections {
					if current.SourceID == source.ID && current.TopicID == conn.TopicID {
						conn = current
					}
				}
			}
			text := strings.TrimSpace(strings.Repeat("Synthetic report gives fictional model training limits. ", 160))
			before := article("https://example.com/legacy-full-feed", "Atlas releases an open language model for developers")
			before.Excerpt = string([]rune(text)[:4000])
			if capturedBefore {
				before.FullerEvidence = capturedEvidence(source, before, "A previous frozen web article capture.")
			}
			if _, err := db.ImportSource(ctx, source, []domain.Connection{conn}, []domain.Article{before}, 0, now); err != nil {
				t.Fatal(err)
			}
			stories, err := db.Stories(ctx)
			if err != nil || len(stories) != 1 {
				t.Fatal("migration fixture did not create exactly one classified story", stories, err)
			}
			original := stories[0]
			after := before
			after.Excerpt = "Short publisher summary."
			after.FullerEvidence = capturedEvidence(source, after, text)
			after.FullerEvidence.Status, after.FullerEvidence.Extractor, after.FullerEvidence.PolicySHA256 = "in_feed", "feed-text-v1", source.InFeedEvidenceHash()
			imported, err := db.ImportSource(ctx, source, []domain.Connection{conn}, []domain.Article{after}, 0, now.Add(time.Minute))
			current, _ := db.Story(ctx, original.ID)
			if err != nil || imported.EvidenceOnly != 1 || imported.Developments != 0 || current.Development() != original.Development() || current.LatestPublishedAt != original.LatestPublishedAt || current.Summary != after.Excerpt {
				t.Fatal("old longer-excerpt representation renewed coverage or freshness", imported, current, err)
			}
			detail, err := db.Report(ctx, current.Sources[0].ID)
			if err != nil || len(detail.Versions) != 2 || detail.Versions[1].Report.Excerpt != before.Excerpt || (detail.Versions[1].Report.FullerEvidence != nil) != capturedBefore {
				t.Fatal("migration rewrote old immutable report", detail, err)
			}
		})
	}
}

func TestInFeedBodyOnlyTopicSurvivesMigrationAndStaysWithOrigin(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	source, _ := fullerConnector(t, db, "alice", "body-topic")
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Body-only topic", Keywords: []string{"benchmarkscope"}, Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	text := "The fictional benchmarkscope research has measured limitations. " + strings.Repeat("Synthetic report detail. ", 250)
	before := article("https://example.com/body-only-topic", "Fictional result")
	before.Excerpt = string([]rune(text)[:4000])
	if _, err = db.ImportSource(ctx, source, []domain.Connection{conn}, []domain.Article{before}, 0, now); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal("body-only fixture did not create exactly one classified story", stories, err)
	}
	original := stories[0]
	after := before
	after.Excerpt = "Publisher summary."
	after.FullerEvidence = capturedEvidence(source, after, text)
	after.FullerEvidence.Status, after.FullerEvidence.Extractor, after.FullerEvidence.PolicySHA256 = "in_feed", "feed-text-v1", source.InFeedEvidenceHash()
	imported, err := db.ImportSource(ctx, source, []domain.Connection{conn}, []domain.Article{after}, 0, now.Add(time.Minute))
	if err != nil || imported.Developments != 0 || imported.EvidenceOnly != 1 {
		t.Fatal("migration renewed the body-only story's development", imported, err)
	}
	channel := domain.DefaultChannel()
	channel.OwnerID, channel.SourceIDs, channel.TopicIDs = "alice", []string{source.ID}, []string{topic.ID}
	assertStationCount := func(want int) {
		t.Helper()
		stories, _ := db.Stories(ctx)
		scoped, err := db.ScopeStories(ctx, channel, stories)
		if err != nil || len(scoped) != want {
			t.Fatal("body-only topic lost station membership or crossed origin", channel.SourceIDs, scoped, err)
		}
	}
	assertStationCount(1)
	current, _ := db.Story(ctx, original.ID)
	if current.Development() != original.Development() || current.LatestPublishedAt != original.LatestPublishedAt {
		t.Fatal("topic retention altered freshness or heard coverage", current)
	}
	other, _ := fullerConnector(t, db, "alice", "same-url-topic")
	otherConn, err := db.SaveConnection(ctx, domain.Connection{SourceID: other.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	plain := after
	plain.FullerEvidence = nil
	if _, err = db.ImportSource(ctx, other, []domain.Connection{otherConn}, []domain.Article{plain}, 0, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ImportSource(ctx, source, []domain.Connection{conn}, []domain.Article{after}, 0, now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	topic.Description = "Recheck the saved topic rule."
	topic, err = db.SaveTopic(ctx, topic, topic.Version, now.Add(4*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	assertStationCount(1)
	channel.SourceIDs = []string{other.ID}
	assertStationCount(0)
	channel.OwnerID = "bob"
	assertStationCount(0)
}
