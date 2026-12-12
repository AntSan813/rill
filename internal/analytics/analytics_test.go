package analytics_test

import (
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/analytics"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

var observed = time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)

func window(t *testing.T, days int) analytics.Window {
	t.Helper()
	w, err := analytics.NewWindow(days, observed)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestAnalyticsWindowsUseBoundedUTCDatePeriodsAndExplicitClock(t *testing.T) {
	for _, days := range []int{7, 30, 90} {
		w, err := analytics.NewWindow(days, observed.In(time.FixedZone("fixture", -7*3600)))
		if err != nil || w.TimeZone != "UTC" || w.Days != days || !w.AsOf.Equal(observed) || w.From.Hour() != 0 || len(analytics.AggregateAudience(w, nil).Daily) != days {
			t.Fatal("window", w, err)
		}
		if !w.Contains(w.From) || !w.Contains(w.To) || w.Contains(w.From.Add(-time.Nanosecond)) || w.Contains(w.To.Add(time.Nanosecond)) {
			t.Fatal("inclusive observation boundaries", w)
		}
	}
	for _, days := range []int{-1, 0, 1, 31, 365} {
		if _, err := analytics.NewWindow(days, observed); err == nil {
			t.Fatal("unbounded period", days)
		}
	}
}

func TestAnalyticsAudienceReconcilesPinnedCohortsAndReturningDates(t *testing.T) {
	w := window(t, 7)
	rows := []analytics.Activity{
		{ListenerID: "bob", AccountID: "account-bob", OwnerID: "owner", Day: "2026-10-04", ListenedMS: 60000},
		{ListenerID: "bob", AccountID: "account-bob", OwnerID: "owner", Day: "2026-10-05", ListenedMS: 30000},
		{ListenerID: "bob", AccountID: "account-bob", OwnerID: "owner", Day: "2026-10-05", ListenedMS: 15000},
		{ListenerID: "carol", AccountID: "account-carol", OwnerID: "owner", Day: "2026-10-05", ListenedMS: 15000},
		{ListenerID: "bob", AccountID: "account-bob", TestTraffic: true, Day: "2026-10-03", ListenedMS: 10000},
		{ListenerID: "owner", AccountID: "account-owner", OwnerID: "owner", Day: "2026-10-05", ListenedMS: 5000},
		{ListenerID: "owner", OwnerID: "owner", Day: "2026-10-04", ListenedMS: 2500},
		{ListenerID: "unclaimed", Day: "2026-10-05", ListenedMS: 7500},
		{ListenerID: "future", AccountID: "future", Day: "2026-10-06", ListenedMS: 99000},
		{ListenerID: "old", AccountID: "old", Day: "2026-09-28", ListenedMS: 99000},
		{ListenerID: "zero", AccountID: "zero", Day: "2026-10-05"},
	}
	value := analytics.AggregateAudience(w, rows)
	if value.Real.Listeners != 2 || value.Real.ReturningListeners != 1 || value.Real.ListenedMS != 120000 || value.Real.ListeningMinutes != 2 || value.SyntheticQA.Listeners != 1 || value.SyntheticQA.ListenedMS != 10000 || value.OwnerSelf.Listeners != 1 || value.OwnerSelf.ListenedMS != 7500 || value.UnknownListenedMS != 7500 || value.AttributionComplete {
		t.Fatal("classification/date aggregate", value)
	}
	if value.TotalMeasuredMS != value.Real.ListenedMS+value.SyntheticQA.ListenedMS+value.OwnerSelf.ListenedMS+value.UnknownListenedMS || len(value.Daily) != 7 || value.Daily[0].ListenedMS != 0 || value.Daily[6].Listeners != 2 {
		t.Fatal("zero fill/reconciliation", value)
	}
}

func publication(id, segment string, treatment, correction int, at time.Time) analytics.Publication {
	return analytics.Publication{StationID: "station", PublicationID: id, SegmentID: segment, Title: "Immutable fixture label", Coverage: domain.CoverageKey{StationID: "station", StoryID: "story", Development: 1, TreatmentEpoch: treatment, CorrectionEpoch: correction}, PublishedAt: at, Verified: true}
}

func TestAnalyticsPublicationIntroductionsKeepStyleCorrectionAndExactActivitySeparate(t *testing.T) {
	w := window(t, 30)
	pubs := []analytics.Publication{
		publication("original", "original-segment", 0, 0, observed.AddDate(0, 0, -40)),
		publication("style", "style-segment", 0, 0, observed.Add(-2*time.Hour)),
		publication("correction", "correction-segment", 0, 1, observed.Add(-time.Hour)),
		publication("new-treatment", "new-segment", 1, 0, observed.Add(-30*time.Minute)),
	}
	activity := []analytics.Activity{
		{StationID: "station", SegmentID: "style-segment", AccountID: "bob", Day: "2026-10-05", ListenedMS: 60000},
		{StationID: "station", SegmentID: "new-segment", AccountID: "bob", Day: "2026-10-05", ListenedMS: 15000},
		{StationID: "station", SegmentID: "new-segment", AccountID: "qa", TestTraffic: true, Day: "2026-10-05", ListenedMS: 99000},
	}
	completions := []analytics.Completion{
		{StationID: "station", PublicationID: "style", AccountID: "bob", CompletedAt: observed},
		{StationID: "other-station", PublicationID: "style", AccountID: "other", CompletedAt: observed},
		{StationID: "station", PublicationID: "style", AccountID: "qa", TestTraffic: true, CompletedAt: observed},
	}
	feedback := []analytics.Feedback{{StationID: "station", PublicationID: "style", Category: "audio", Status: "open", CreatedAt: observed}}
	value := analytics.AggregatePublications(w, pubs, false, activity, completions, feedback, 20)
	if !value.LineageComplete || value.PublishedTreatments == nil || *value.PublishedTreatments != 1 || len(value.Coverage) != 3 || value.Coverage[0].ListenedMS != 60000 || value.Coverage[0].CompletedOccurrences != 1 || value.Coverage[0].FeedbackReports != 1 || value.Coverage[0].Listeners != 1 || value.Publications[0].PublicationID != "style" {
		t.Fatal("lineage/performance mixed", value)
	}
	value = analytics.AggregatePublications(w, pubs, false, activity, completions, feedback, 1)
	if len(value.Coverage) != 1 || value.CoverageTotal != 3 || len(value.Publications) != 1 || value.PublicationsTotal != 3 {
		t.Fatal("bounded display changed aggregate totals", value)
	}
}

func TestAnalyticsLegacyOldPublicationThenCurrentStyleLeavesIntroductionMetricsUnknown(t *testing.T) {
	w := window(t, 30)
	// Legacy history cannot prove that current verified associations are first
	// introductions. Two old stories restyled now are not two new treatments.
	pubs := []analytics.Publication{publication("recent-style", "shared", 0, 0, observed.Add(-time.Hour)), publication("second-style", "second", 0, 0, observed.Add(-time.Hour))}
	pubs[1].Coverage.StoryID = "second-old-story"
	legacy := publication("old-legacy", "old", 0, 0, observed.AddDate(0, 0, -40))
	legacy.Verified = false
	pubs = append(pubs, legacy)
	activity := []analytics.Activity{{StationID: "station", SegmentID: "shared", AccountID: "real", Day: "2026-10-05", ListenedMS: 60000}}
	value := analytics.AggregatePublications(w, pubs, true, activity, nil, nil, 20)
	if value.LineageComplete || value.PublishedTreatments != nil || len(value.Publications) != 2 || value.Publications[0].ListenedMS != 60000 {
		t.Fatal("unknown lineage invented an introduction lower bound or hid exact activity", value)
	}
	publishers := analytics.AggregatePublishers(w, pubs, true, map[string]string{"station": "owner"})
	if publishers.LineageComplete || publishers.PublishedTreatments != nil || publishers.Publishers != nil || publishers.RepeatPublishers != nil || publishers.UnattributedStations != nil {
		t.Fatal("legacy style edits invented repeat publishers", publishers)
	}
}

func TestAnalyticsOnboardingUsesIndependentFirstEventsAndPinnedClassification(t *testing.T) {
	w := window(t, 7)
	real, qa := false, true
	value := analytics.AggregateOnboarding(w, []analytics.OnboardingEvent{
		{Flow: "listening", ListenerID: "one", AccountID: "one", StartedAt: observed.AddDate(0, 0, -40), CompletedAt: observed, StartedTest: &real, CompletedTest: &real},
		{Flow: "listening", ListenerID: "two", AccountID: "two", StartedAt: observed, CompletedAt: observed, StartedTest: &real, CompletedTest: &qa},
		{Flow: "creation", ListenerID: "local", StartedAt: observed, CompletedAt: observed},
		{Flow: "creation", ListenerID: "three", AccountID: "three", StartedAt: observed, StartedTest: &real},
	})
	if len(value) != 2 || value[0].Starts != 1 || value[0].Completions != 1 || value[0].SyntheticQACompletions != 1 || value[1].Starts != 1 || value[1].Completions != 0 || value[1].UnknownStarts != 1 || value[1].UnknownCompletions != 1 {
		t.Fatal("funnel inferred a denominator or restamped cohort", value)
	}
}

func TestAnalyticsUsageIncludesUnpricedQACanceledRetriesAndUnresolvedAttempts(t *testing.T) {
	w := window(t, 7)
	price := .25
	events := []usage.Event{
		{At: w.From, Attempt: 1, Outcome: "response", EstimatedUSD: &price, Tokens: &usage.Tokens{Input: 100}, Admission: &usage.Admission{State: "settled"}},
		{At: observed.Add(-time.Hour), Attempt: 2, Outcome: "canceled"},
		{At: observed, Attempt: 1, Outcome: "reserved", Admission: &usage.Admission{State: "reserved"}},
		{At: observed.Add(time.Nanosecond), Attempt: 1, Outcome: "response", EstimatedUSD: &price},
	}
	value, daily := analytics.AggregateUsage(w, events)
	if value.Total.Requests != 3 || value.Total.EstimatedUSD != price || value.Total.UnpricedRequests != 2 || value.Total.UnknownUsage != 2 || value.Total.Retries != 1 || value.Total.FailedRequests != 1 || value.Total.UnresolvedAttempts != 1 || len(daily) != 7 || daily[1].Requests != 0 {
		t.Fatal("all-attempt costs/boundaries", value, daily)
	}
	requests, known := 0, 0.0
	for _, day := range daily {
		requests += day.Requests
		known += day.EstimatedUSD
	}
	if requests != value.Total.Requests || known != value.Total.EstimatedUSD {
		t.Fatal("daily attempts fail to reconcile", value, daily)
	}
}
