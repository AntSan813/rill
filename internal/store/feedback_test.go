package store_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestFeedbackAutomaticAnchorPinsExactAssociationAndGlobalProvenance(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := completionStation(t, db, "automatic-feedback")
	segment := completionSegment(t, db, "reported-feedback-segment", now.Add(-time.Minute))
	coverage := domain.AutomaticCoverage(station.ID, segment.StoryID, "new", nil, now.Add(-time.Hour))
	publishCoverage(t, db, station.ID, segment, &coverage, now, "feedback")
	receipt, err := db.SubmitFeedback(ctx, station.ID, "local:bob", "bob", false, domain.FeedbackInput{RequestID: "automatic-report", SegmentID: segment.ID, Category: "content"}, now)
	if err != nil {
		t.Fatal(err)
	}
	report, err := db.FeedbackReport(ctx, receipt.ID)
	if err != nil || report.PublicationID != domain.AutomaticPublicationID(station.ID, segment.ID) || report.Development != 87 || report.SegmentID != segment.ID || report.StationID != station.ID {
		t.Fatal("automatic anchor borrowed coverage development or lost exact identity", report, err)
	}
}

func TestFeedbackExactAnchorsConcurrentReceiptsAndWithdrawalRetry(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "feedback-station")
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "feedback-original", StationID: station.ID, Content: creatorContent()}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	publication, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "creator-handle", false, store.CreatorPublishRequest{Revision: 1, SettingsVersion: station.SettingsVersion, RequestID: "feedback-publish", ChangeKind: "style"}, now)
	if err != nil {
		t.Fatal(err)
	}
	input := domain.FeedbackInput{RequestID: "one-report", SegmentID: publication.Segment.ID, Category: "audio", Text: "  The second speaker was difficult to hear.  "}
	var wg sync.WaitGroup
	results := make(chan domain.FeedbackReceipt, 8)
	errorsCh := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := db.SubmitFeedback(ctx, station.ID, "account:bob", "bob", false, input, now.Add(time.Minute))
			results <- value
			errorsCh <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errorsCh)
	for err := range errorsCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	var receipt domain.FeedbackReceipt
	for value := range results {
		if receipt.ID != "" && value != receipt {
			t.Fatal("concurrent retry changed receipt", receipt, value)
		}
		receipt = value
	}
	reports, err := db.FeedbackReports(ctx, "open")
	if err != nil || len(reports) != 1 {
		t.Fatal("concurrent retry added reports", reports, err)
	}
	report := reports[0]
	if report.PublicationID != publication.Publication.ID || report.ScriptRevision != publication.Publication.ScriptRevision || report.Development != publication.Publication.Development || report.StoryVersion != publication.Segment.StoryVersion || report.Text != "The second speaker was difficult to hear." {
		t.Fatal("report lost exact anchor or user text", report)
	}
	changed := input
	changed.Text = "A different description"
	if _, err := db.SubmitFeedback(ctx, station.ID, "account:bob", "bob", false, changed, now); !errors.Is(err, store.ErrFeedbackRequestChanged) {
		t.Fatal("idempotency mismatch accepted", err)
	}
	if _, err := db.WithdrawPublication(ctx, station.ID, publication.Publication.ID, "alice", false, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	retry, err := db.SubmitFeedback(ctx, station.ID, "account:bob", "bob", false, input, now.Add(3*time.Minute))
	if err != nil || retry != receipt {
		t.Fatal("completed receipt retry rejected after withdrawal", retry, err)
	}
	newInput := input
	newInput.RequestID = "new-after-withdrawal"
	if _, err := db.SubmitFeedback(ctx, station.ID, "account:bob", "bob", false, newInput, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("new report bypassed withdrawal", err)
	}
	if _, err := db.SubmitFeedback(ctx, station.ID, "account:carol", "carol", false, input, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("another submitter received old private receipt", err)
	}
	resolved, err := db.TriageFeedback(ctx, receipt.ID, 1, "resolved", now.Add(4*time.Minute))
	if err != nil || resolved.Revision != 2 || resolved.ResolvedAt.IsZero() {
		t.Fatal("triage", resolved, err)
	}
	if _, err := db.TriageFeedback(ctx, receipt.ID, 1, "open", now); !errors.Is(err, store.ErrFeedbackChanged) {
		t.Fatal("stale triage overwrote resolution", err)
	}
	unchanged, err := db.TriageFeedback(ctx, receipt.ID, 2, "resolved", now.Add(5*time.Minute))
	if err != nil || unchanged.Revision != 2 || !unchanged.ResolvedAt.Equal(resolved.ResolvedAt) {
		t.Fatal("unchanged triage rewrote history", unchanged, err)
	}
	opened, err := db.TriageFeedback(ctx, receipt.ID, 2, "open", now.Add(6*time.Minute))
	if err != nil || opened.Revision != 3 || !opened.ResolvedAt.IsZero() {
		t.Fatal("reopen", opened, err)
	}
}
