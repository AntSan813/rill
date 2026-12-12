package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
	"github.com/AntSan813/rill/internal/usage"
)

func insightPastLive(t *testing.T, db *Store, m insights.Metric, w insights.Query) insights.Snapshot {
	t.Helper()
	r, err := db.insightReader(context.Background(), w)
	if err != nil {
		t.Fatal(err)
	}
	v, err := r.live(context.Background(), m, w)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func insightLaterHeartbeat(t *testing.T, f insightListeningFixture, now time.Time) {
	t.Helper()
	ctx := context.Background()
	station := "station-a"
	input := ListeningHeartbeat{AuthenticatedAccountID: "account-real-one", StationID: &station, Segments: []ListeningSegment{{SegmentID: "segment-a"}}}
	if _, err := f.db.RecordListening(ctx, "private-real-one", "later-session", input, now); err != nil {
		t.Fatal(err)
	}
	input.ListenedMS = 60000
	input.Segments[0].ListenedMS = 60000
	input.Skips = []ListeningSkip{{SegmentID: "segment-a", PositionMS: 100, DurationMS: 1000}}
	input.Waits = []ListeningWait{{SegmentID: "segment-a", Kind: "start", MS: 2500}}
	if _, err := f.db.RecordListening(ctx, "private-real-one", "later-session", input, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
}

func insightReserveUsage(t *testing.T, f insightListeningFixture, at time.Time) usage.Event {
	t.Helper()
	ctx := context.Background()
	// A system-owned fixture station permits normal admission without creating
	// account grants; no provider is contacted by reservation or settlement.
	channel := domain.Channel{ID: "settlement-station", Name: "Settlement station", OwnerID: "system", Visibility: "public"}
	if _, err := f.db.EnsureChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}
	policy, err := f.db.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Stopped = false
	budget := usage.MicroUSD(10000000)
	policy.Limits = &usage.ProductionLimits{PeriodStart: at.Add(-time.Hour), PeriodEnd: at.Add(10 * 24 * time.Hour), BudgetMicroUSD: &budget, ConcurrentAttempts: 2, ConcurrentJobs: 2, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: &budget, ConcurrentAttempts: 2, ConcurrentJobs: 2}}}
	if _, err := f.db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	pricing, err := f.db.PricingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pricing.Rates = []usage.Rate{{Provider: "fixture", Model: "offline", Namespace: "fixture", InputPerMillion: "1", OutputPerMillion: "3", Source: "test fixture"}}
	if _, err := f.db.SavePricing(ctx, pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	event, err := f.db.ReserveAttempt(ctx, usage.Operation{Provider: "fixture", Model: "offline", Namespace: "fixture", StationID: channel.ID, ResourceID: "story", Stage: "dialogue", RequestTokens: &usage.Tokens{Input: 100, Output: 300}}, 1, at, false, usage.Running{})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func insightExactCompletion(t *testing.T, f insightListeningFixture, at time.Time) domain.ExactCompletion {
	t.Helper()
	ctx := context.Background()
	coverage := domain.AutomaticCoverage("station-a", "story", "new", nil, at)
	coverage.SegmentID = "segment-a"
	coverage.PublicationID = "exact-insight-publication"
	coverage.AssociatedAt = at
	raw, err := json.Marshal(coverage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.db.ExecContext(ctx, `INSERT INTO station_segment_coverage(station_id,segment_id,publication_id,associated_at,data) VALUES(?,?,?,?,?)`, coverage.StationID, coverage.SegmentID, coverage.PublicationID, at.Format(sqlTimeLayout), string(raw)); err != nil {
		t.Fatal(err)
	}
	request := domain.ExactCompletion{CompletionID: "exact-insight-completion", StationID: coverage.StationID, SegmentID: coverage.SegmentID, PublicationID: coverage.PublicationID, Coverage: coverage.Coverage, AuthenticatedAccountID: "account-real-one"}
	result, err := f.db.CompletePublication(ctx, "private-real-one", "administrator", true, request, at)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestInsightListeningRollupMetricsRetainPastDaysAfterLaterWrites(t *testing.T) {
	for _, id := range []string{"listening_minutes", "completions", "provider_attempts"} {
		t.Run(id, func(t *testing.T) {
			m, _ := insights.Lookup(id)
			if m.Series != "rollup" {
				t.Fatal("immutable event total should use rollups", m)
			}
			f := seedInsightListening(t)
			ctx := context.Background()
			w := f.window
			w.To = w.From.AddDate(0, 0, 1)
			now := w.To.AddDate(0, 0, 5)
			completion := insightExactCompletion(t, f, w.From.Add(time.Hour))
			event := insightReserveUsage(t, f, w.From.Add(2*time.Hour))
			before := insightPastLive(t, f.db, m, w)
			if err := f.db.InsightRollupDay(ctx, w.From.Format(time.DateOnly), now); err != nil {
				t.Fatal(err)
			}
			// New audible activity is attributed to the receipt date. Its 48-hour
			// cumulative ceiling cannot reach a day older than the recomputation tail.
			insightLaterHeartbeat(t, f, now)
			retry, err := f.db.CompletePublication(ctx, "private-real-one", "administrator", true, completion, now)
			if err != nil || retry != completion {
				t.Fatal("exact retry changed the original receipt", retry, completion, err)
			}
			// A later transport observation is a new event and cannot move the earlier
			// attempt. Settling the old reservation preserves the attempt count.
			later := usage.Event{Operation: usage.Operation{Provider: "fixture", Model: "offline", Namespace: "fixture", StationID: "station-a", Stage: "speech"}, At: now, Outcome: "response", Tokens: &usage.Tokens{Input: 20, Output: 30}}
			if err := f.db.RecordUsage(ctx, later); err != nil {
				t.Fatal(err)
			}
			event.At = now
			event.Outcome = "response"
			event.ProviderReportedUSD = insightFloat(.25)
			event.Tokens = &usage.Tokens{Input: 10, Output: 20}
			if err := f.db.RecordUsage(ctx, event); err != nil {
				t.Fatal(err)
			}
			after := insightPastLive(t, f.db, m, w)
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("supported later mutation changed past LIVE aggregate: before=%+v after=%+v", before, after)
			}
			values, err := f.db.InsightMetrics(ctx, []string{id}, w, false, now)
			if err != nil || len(values[0].Series) != 1 || !reflect.DeepEqual(values[0].Series[0].Snapshot, before) {
				t.Fatal("saved series differs from unchanged live day", values, err)
			}
		})
	}
}

func TestInsightLiveListeningSeriesEqualsLiveDayAfterLaterWrites(t *testing.T) {
	for _, id := range []string{"listeners", "listened_segments", "skip_rate", "first_audio_wait"} {
		t.Run(id, func(t *testing.T) {
			f := seedInsightListening(t)
			ctx := context.Background()
			m, _ := insights.Lookup(id)
			if m.Series != "live" {
				t.Fatal("nonadditive metric must remain live", m)
			}
			now := f.window.To.AddDate(0, 0, 5)
			for at := f.window.From; at.Before(f.window.To); at = at.AddDate(0, 0, 1) {
				if err := f.db.InsightRollupDay(ctx, at.Format(time.DateOnly), now); err != nil {
					t.Fatal(err)
				}
			}
			insightLaterHeartbeat(t, f, now)
			if id == "first_audio_wait" {
				station := "station-a"
				for i := 0; i < 22; i++ {
					input := ListeningHeartbeat{AuthenticatedAccountID: "account-real-one", StationID: &station, Segments: []ListeningSegment{{SegmentID: "segment-a"}}}
					session := fmt.Sprint("wait-ties-", i)
					if _, err := f.db.RecordListening(ctx, "private-real-one", session, input, now); err != nil {
						t.Fatal(err)
					}
					input.Waits = []ListeningWait{{SegmentID: "segment-a", Kind: "start", MS: int64(i%3) * 1000}}
					if _, err := f.db.RecordListening(ctx, "private-real-one", session, input, now.Add(time.Minute)); err != nil {
						t.Fatal(err)
					}
				}
			}
			// A later observation of the same account/segment remains distinct per
			// session while the existing tuple already spans two activity dates.
			w := f.window
			w.To = now.Add(time.Hour)
			values, err := f.db.InsightMetrics(ctx, []string{id}, w, true, now.Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			for _, point := range values[0].Series {
				from, to, err := insightDayWindow(point.Day, "UTC")
				if err != nil {
					t.Fatal(err)
				}
				daily := w
				daily.From = maxTime(from, w.From)
				daily.To = minTime(to, w.To)
				want := insightPastLive(t, f.db, m, daily)
				if !reflect.DeepEqual(point.Snapshot, want) {
					t.Fatalf("day %s series=%+v live=%+v", point.Day, point.Snapshot, want)
				}
			}
			if id == "first_audio_wait" {
				var current *insights.Snapshot
				for _, point := range values[0].Series {
					if point.Day == now.Format(time.DateOnly) {
						v := point.Snapshot
						current = &v
					}
				}
				if current == nil || current.Count != 23 || current.Median == nil || current.P90 == nil || *current.Median != 1000 || *current.P90 != 2000 {
					t.Fatal("tied nearest-rank daily percentiles", current)
				}
			}
			var rows int
			if err := f.db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM insight_rollups WHERE metric_id=?", id).Scan(&rows); err != nil || rows != 0 {
				t.Fatal("live metric was persisted", rows, err)
			}
		})
	}
}

func TestInsightLateUsageSettlementKeepsMutableSpendSeriesLive(t *testing.T) {
	for _, id := range []string{"spend_usd", "cost_per_listened_hour"} {
		t.Run(id, func(t *testing.T) {
			f := seedInsightListening(t)
			ctx := context.Background()
			w := f.window
			w.To = w.From.AddDate(0, 0, 1)
			m, _ := insights.Lookup(id)
			if m.Series != "live" {
				t.Fatal("arbitrarily late settlement requires live series", m)
			}
			now := w.To.AddDate(0, 0, 5)
			event := insightReserveUsage(t, f, w.From.Add(2*time.Hour))
			before := insightPastLive(t, f.db, m, w)
			if err := f.db.InsightRollupDay(ctx, w.From.Format(time.DateOnly), now); err != nil {
				t.Fatal(err)
			}
			// Admission pins At, but settlement is intentionally accepted even after
			// the original policy period and the rollup recomputation tail have ended.
			event.At = now
			event.Outcome = "response"
			event.ProviderReportedUSD = insightFloat(.25)
			event.Tokens = &usage.Tokens{Input: 10, Output: 20}
			if err := f.db.RecordUsage(ctx, event); err != nil {
				t.Fatal(err)
			}
			after := insightPastLive(t, f.db, m, w)
			if reflect.DeepEqual(before, after) || after.Numerator != before.Numerator+.25 || after.Unknown != before.Unknown-1 || after.Count != before.Count {
				t.Fatalf("late settlement should update original attempt amount: before=%+v after=%+v", before, after)
			}
			var persistedAt string
			if err := f.db.db.QueryRowContext(ctx, "SELECT at FROM usage_events WHERE id=?", event.ID).Scan(&persistedAt); err != nil || persistedAt != w.From.Add(2*time.Hour).Format(sqlTimeLayout) {
				t.Fatal("settlement moved event clock", persistedAt, err)
			}
			values, err := f.db.InsightMetrics(ctx, []string{id}, w, true, now)
			if err != nil || len(values[0].Series) != 1 || !reflect.DeepEqual(values[0].Series[0].Snapshot, after) || !reflect.DeepEqual(values[0].Snapshot, after) {
				t.Fatal("late settlement left stale spend series", values, after, err)
			}
			// Finalized observations remain idempotent after settlement; another late
			// recorder retry cannot change the known amount or insert another attempt.
			event.ProviderReportedUSD = insightFloat(99)
			if err := f.db.RecordUsage(ctx, event); err != nil {
				t.Fatal(err)
			}
			if retry := insightPastLive(t, f.db, m, w); !reflect.DeepEqual(after, retry) {
				t.Fatal("settled retry changed cost", after, retry)
			}
			var rows int
			if err := f.db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM insight_rollups WHERE metric_id=?", id).Scan(&rows); err != nil || rows != 0 {
				t.Fatal("mutable spend persisted as rollup", rows, err)
			}
		})
	}
}
