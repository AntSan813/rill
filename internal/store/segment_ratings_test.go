package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func ratingFixture(t *testing.T, legacy bool) (insightListeningFixture, domain.Segment, string) {
	t.Helper()
	f := seedInsightListening(t)
	segment := domain.Segment{ID: "rating-segment", StoryID: "story", StoryVersion: 1, DevelopmentVersion: 1, CacheKey: "rating-cache", Format: "solo_reporter", CreatedAt: f.window.From}
	var coverage *domain.StationCoverage
	if !legacy {
		value := domain.AutomaticCoverage("station-a", "story", "new", nil, f.window.From)
		coverage = &value
	}
	show := domain.Show{ID: "rating-show", ChannelID: "station-a", CreatedAt: f.window.From, Items: []domain.ShowItem{{Position: 0, StoryID: "story", SegmentID: segment.ID, Coverage: coverage}}}
	if err := f.db.Publish(context.Background(), show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := f.db.SaveDeveloperSettings(context.Background(), domain.DeveloperSettingsPatch{Revision: 1, SegmentRatings: &on}, "", true, f.window.From); err != nil {
		t.Fatal(err)
	}
	return f, segment, domain.AutomaticPublicationID("station-a", segment.ID)
}

func TestSegmentRatingConcurrentNoopRevisionsAndOneAutomaticReport(t *testing.T) {
	f, segment, publication := ratingFixture(t, false)
	ctx := context.Background()
	input := domain.SegmentRatingInput{Rating: "down", Reasons: []string{"fact_wrong", "other", "fact_wrong"}, Note: "First exact concern", PlayID: "exact-play", PositionMS: 2000}
	var work sync.WaitGroup
	for range 8 {
		work.Add(1)
		go func() {
			defer work.Done()
			value, _, err := f.db.SaveSegmentRating(ctx, "private-real-one", "account-real-one", false, publication, input, f.window.From, nil)
			if err != nil || value.Revision != 1 {
				t.Error(value, err)
			}
		}()
	}
	work.Wait()
	for _, next := range []domain.SegmentRatingInput{{Rating: "none"}, {Rating: "up", Reasons: []string{"natural_voices"}}, {Rating: "down", Reasons: []string{"audio_problem", "fact_wrong"}, Note: "A later note"}} {
		if _, _, err := f.db.SaveSegmentRating(ctx, "private-real-one", "account-real-one", false, publication, next, f.window.From.Add(time.Hour), nil); err != nil {
			t.Fatal(err)
		}
	}
	var revisions, reports, reportRevisions int
	if err := f.db.db.QueryRow("SELECT COUNT(*) FROM segment_rating_revisions").Scan(&revisions); err != nil || revisions != 4 {
		t.Fatal("revision history", revisions, err)
	}
	if err := f.db.db.QueryRow("SELECT COUNT(*) FROM listener_reports").Scan(&reports); err != nil || reports != 1 {
		t.Fatal("automatic report deduplication", reports, err)
	}
	if err := f.db.db.QueryRow("SELECT COUNT(*) FROM listener_report_revisions").Scan(&reportRevisions); err != nil || reportRevisions != 1 {
		t.Fatal("report revision duplicated", reportRevisions, err)
	}
	value, err := f.db.SegmentRating(ctx, "private-real-one", publication)
	if err != nil || value.Revision != 4 || value.SegmentID != segment.ID || !value.CreatedAt.Equal(f.window.From) {
		t.Fatal(value, err)
	}
	page, err := f.db.ListenerReports(ctx, ReportFilter{})
	if err != nil || len(page.Reports) != 1 || page.Reports[0].Data.Description != input.Note || page.Reports[0].Data.Context.Format != "solo_reporter" || page.Reports[0].Data.Context.PositionMS != 2000 {
		t.Fatal(page, err)
	}
	var key string
	if err := f.db.db.QueryRow("SELECT submitter_key FROM listener_reports").Scan(&key); err != nil || key == "account-real-one" || len(key) != 64 {
		t.Fatal("submitter key not hashed", key, err)
	}
}

func TestSegmentRatingAndAutomaticReportRollbackTogether(t *testing.T) {
	f, _, publication := ratingFixture(t, false)
	ctx := context.Background()
	// A test-only failure after the rating/revision writes proves the shared
	// transaction rolls all three records back when report insertion fails.
	if _, err := f.db.db.Exec(`CREATE TRIGGER fixture_report_failure BEFORE INSERT ON listener_reports WHEN json_extract(NEW.data,'$.description')='force-failure' BEGIN SELECT RAISE(ABORT,'fixture report failure'); END`); err != nil {
		t.Fatal(err)
	}
	input := domain.SegmentRatingInput{Rating: "down", Reasons: []string{"audio_problem"}, Note: "force-failure"}
	if _, _, err := f.db.SaveSegmentRating(ctx, "private-real-one", "account-real-one", false, publication, input, f.window.From, nil); err == nil {
		t.Fatal("failed report did not abort rating")
	}
	for _, table := range []string{"segment_ratings", "segment_rating_revisions", "listener_reports", "listener_report_revisions"} {
		var count int
		if err := f.db.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatal(table, count, err)
		}
	}
	input.Note = "Audio sounded broken"
	_, reports, err := f.db.SaveSegmentRating(ctx, "private-real-one", "account-real-one", false, publication, input, f.window.From, nil)
	if err != nil || len(reports) != 1 || reports[0].Category != "audio" || reports[0].Data.Description != input.Note {
		t.Fatal(reports, err)
	}
}

func TestSegmentRatingSupportsUnmappedLegacyPublicationWithoutMigration(t *testing.T) {
	f, segment, publication := ratingFixture(t, true)
	ctx := context.Background()
	value, _, err := f.db.SaveSegmentRating(ctx, "private-real-one", "account-real-one", false, publication, domain.SegmentRatingInput{Rating: "up"}, f.window.From, nil)
	if err != nil || value.PublicationID != publication || value.StationID != "station-a" || value.SegmentID != segment.ID {
		t.Fatal("accessible legacy publication failed", value, err)
	}
	for _, table := range []string{"station_segment_coverage", "listener_history"} {
		var count int
		if err := f.db.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatal("rating inferred mapping/history", table, count, err)
		}
	}
	if _, _, err := f.db.SaveSegmentRating(ctx, "private-real-one", "account-real-two", false, publication, domain.SegmentRatingInput{Rating: "down"}, f.window.From, nil); !errors.Is(err, ErrRatingInvalid) {
		t.Fatal("forged principal account accepted", err)
	}
	channel := f.channels["station-a"]
	hidden := f.window.From
	channel.DeletedAt = &hidden
	// The SQL fixture stores relational settings version 1.
	if _, err := f.db.SaveChannel(ctx, channel, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.db.SaveSegmentRating(ctx, "private-real-one", "account-real-one", false, publication, domain.SegmentRatingInput{Rating: "up"}, f.window.From, nil); !errors.Is(err, ErrNotFound) {
		t.Fatal("hidden legacy publication accepted", err)
	}
}

func TestListenerReportConcurrentReceiptAndTriageRevisionHistory(t *testing.T) {
	f, segment, publication := ratingFixture(t, false)
	ctx := context.Background()
	input := domain.ListenerReportInput{RequestID: "one-report", Kind: "problem", Category: "content", StationID: "station-a", SegmentID: segment.ID, PublicationID: publication, ListenerReportData: domain.ListenerReportData{Description: "A listener's own words"}}
	var work sync.WaitGroup
	for range 8 {
		work.Add(1)
		go func() {
			defer work.Done()
			value, _, err := f.db.SubmitListenerReport(ctx, "account-real-one", "private-real-one", false, input, f.window.From)
			if err != nil || value.Revision != 1 {
				t.Error(value, err)
			}
		}()
	}
	work.Wait()
	page, err := f.db.ListenerReports(ctx, ReportFilter{})
	if err != nil || len(page.Reports) != 1 {
		t.Fatal(page, err)
	}
	value := page.Reports[0]
	for i, status := range []string{"triaged", "planned", "fixed", "wont_fix", "new"} {
		value, err = f.db.TriageListenerReport(ctx, value.ID, value.Revision, status, "administrator", fmt.Sprintf("note-%d", i), f.window.From.Add(time.Minute))
		if err != nil || value.Revision != i+2 {
			t.Fatal(value, err)
		}
	}
	revs, err := f.db.ListenerReportRevisions(ctx, value.ID)
	if err != nil || len(revs) != 6 || revs[0].ActorID != "" || revs[5].Note != "note-4" {
		t.Fatal(revs, err)
	}
	if _, err := f.db.TriageListenerReport(ctx, value.ID, 1, "fixed", "administrator", "", f.window.From); !errors.Is(err, ErrReportChanged) {
		t.Fatal("stale triage overwrote report", err)
	}
	changed := input
	changed.StationID = "another-station"
	if _, _, err := f.db.SubmitListenerReport(ctx, "account-real-one", "private-real-one", false, changed, f.window.From); !errors.Is(err, ErrReportRequestChanged) {
		t.Fatal("payload identity reuse across station", err)
	}
}
