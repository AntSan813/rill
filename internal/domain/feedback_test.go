package domain

import (
	"strings"
	"testing"
	"time"
)

func TestOwnerWindowAndFirstTreatmentIntroductionExcludeRevisions(t *testing.T) {
	now := time.Date(2026, 10, 4, 21, 12, 0, 0, time.FixedZone("west", -7*3600))
	from, to := OwnerWindow(now)
	if !from.Equal(time.Date(2026, 9, 6, 0, 0, 0, 0, time.UTC)) || !to.Equal(now.UTC()) {
		t.Fatal("window is not 30 UTC calendar dates", from, to)
	}
	old := CoverageKey{StationID: "one", StoryID: "older", Development: 1}
	newTreatment := old
	newTreatment.TreatmentEpoch = 1
	correction := newTreatment
	correction.CorrectionEpoch = 1
	values := []TreatmentIntroduction{
		{Coverage: old, PublishedAt: from.Add(-time.Hour), Verified: true},
		{Coverage: old, PublishedAt: from.Add(time.Hour), Verified: true},
		{Coverage: newTreatment, PublishedAt: from, Verified: true},
		{Coverage: correction, PublishedAt: to, Verified: true},
		{Coverage: CoverageKey{StationID: "one", StoryID: "fresh", Development: 1}, PublishedAt: to.Add(time.Nanosecond), Verified: true},
	}
	if count, complete := IntroducedTreatments(values, from, to); count != 1 || !complete {
		t.Fatal("style/correction counted as new treatment or boundary wrong", count, complete)
	}
	values = append(values, TreatmentIntroduction{Verified: false})
	if count, complete := IntroducedTreatments(values, from, to); count != 1 || complete {
		t.Fatal("unmapped automatic lineage appeared complete", count, complete)
	}
}

func TestFeedbackNormalizesOptionalTextAndRejectsUnboundedOrUnknownInput(t *testing.T) {
	input := FeedbackInput{RequestID: "report_123", SegmentID: "exact-publication", Category: "content", Text: "  My own description. \n"}
	value, err := NormalizeFeedback(input)
	if err != nil || value.Text != "My own description." {
		t.Fatal(value, err)
	}
	for _, invalid := range []FeedbackInput{
		{RequestID: "report_123", SegmentID: "exact-publication", Category: "breaking"},
		{RequestID: "whitespace key", SegmentID: "exact-publication", Category: "other"},
		{RequestID: "valid", Category: "other"},
		{RequestID: "valid", SegmentID: "exact-publication", Category: "other", Text: strings.Repeat("é", 2001)},
	} {
		if _, err := NormalizeFeedback(invalid); err == nil {
			t.Fatal("accepted invalid report", invalid)
		}
	}
}
