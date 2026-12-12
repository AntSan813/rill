package store

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/insights"
)

func TestPlayEndRejectsContradictoryMeasurementsBeforeStorage(t *testing.T) {
	f := seedInsightListening(t)
	for _, tc := range []struct {
		name string
		end  PlayEnd
	}{
		{"astra_six_hour_position_one_ms_duration", PlayEnd{Reason: "completed", PositionMS: insights.PlayClockMaxMS, DurationMS: 1, AudibleMS: insights.PlayClockMaxMS, CoveredMask: insights.PlayCoveredMaskMax}},
		{"beyond_position_tolerance", PlayEnd{Reason: "stopped", PositionMS: 10000 + insights.PlayPositionToleranceMS + 1, DurationMS: 10000}},
		{"mask_overflow", PlayEnd{Reason: "paused", DurationMS: 100000, CoveredMask: insights.PlayCoveredMaskMax + 1}},
		{"negative_mask", PlayEnd{Reason: "paused", DurationMS: 100000, CoveredMask: -1}},
		{"audible_clock_overflow", PlayEnd{Reason: "completed", DurationMS: 10000, AudibleMS: insights.PlayClockMaxMS + 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := telemetryPlay()
			p.PlayID, p.End = tc.name, &tc.end
			if err := p.Validate(); !errors.Is(err, ErrInvalidPlay) {
				t.Fatalf("contradictory end accepted: %+v (%v)", tc.end, err)
			}
			if err := f.db.RecordPlay(context.Background(), "listener", p, false, "", f.window.From); !errors.Is(err, ErrInvalidPlay) {
				t.Fatal("storage accepted contradictory end", err)
			}
		})
	}
	var count int
	if err := f.db.db.QueryRow(`SELECT COUNT(*) FROM listener_plays`).Scan(&count); err != nil || count != 0 {
		t.Fatal("invalid measurements reached storage", count, err)
	}
}

func TestPlayEndAllowsToleranceUnknownDurationAndReplayAudibleTime(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  PlayEnd
	}{
		{"inclusive_position_tolerance", PlayEnd{Reason: "stopped", PositionMS: 10000 + insights.PlayPositionToleranceMS, DurationMS: 10000, CoveredMask: insights.PlayCoveredMaskMax}},
		{"unknown_duration", PlayEnd{Reason: "stopped", PositionMS: insights.PlayClockMaxMS, CoveredMask: insights.PlayCoveredMaskMax}},
		{"current_band_at_start", PlayEnd{Reason: "paused", DurationMS: 10000, CoveredMask: 1}},
		{"current_band_at_boundary", PlayEnd{Reason: "skipped", PositionMS: 500, DurationMS: 10000, CoveredMask: 2}},
		{"sparse_coverage", PlayEnd{Reason: "error", PositionMS: 5000, DurationMS: 10000, CoveredMask: 1 | 1<<10}},
		{"completed_cumulative_coverage", PlayEnd{Reason: "completed", PositionMS: 5000, DurationMS: 10000, CoveredMask: insights.PlayCoveredMaskMax}},
		{"replay_audible_exceeds_duration", PlayEnd{Reason: "completed", PositionMS: 10000, DurationMS: 10000, AudibleMS: insights.PlayClockMaxMS}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := telemetryPlay()
			p.End = &tc.end
			if err := p.Validate(); err != nil {
				t.Fatalf("valid end rejected: %+v (%v)", tc.end, err)
			}
		})
	}
}

// Coverage is cumulative across seeks; final position cannot bound heard bands.
func TestPlayEndBackwardSeekRetainsCumulativeCoverageAndMetricDenominators(t *testing.T) {
	for _, reason := range []string{"completed", "skipped", "paused", "stopped", "station_changed", "error", "unknown"} {
		t.Run(reason, func(t *testing.T) {
			f := seedInsightListening(t)
			ctx := context.Background()
			p := telemetryPlay()
			start := f.window.From
			if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-one", start); err != nil {
				t.Fatal(err)
			}
			p.End = &PlayEnd{Reason: reason, PositionMS: 10000, DurationMS: 100000, AudibleMS: 50000, CoveredMask: 1023}
			for range 2 {
				if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-one", start.Add(time.Minute)); err != nil {
					t.Fatal("backward seek lost end receipt", err)
				}
			}
			var position, audible, mask int64
			var ended, storedReason string
			if err := f.db.db.QueryRow(`SELECT ended_at,end_reason,end_position_ms,audible_ms,covered_mask FROM listener_plays`).Scan(&ended, &storedReason, &position, &audible, &mask); err != nil {
				t.Fatal(err)
			}
			if ended != start.Add(time.Minute).Format(sqlTimeLayout) || storedReason != reason || position != 10000 || audible != 50000 || mask != 1023 {
				t.Fatalf("lost cumulative seek data: %q %q %d %d %d", ended, storedReason, position, audible, mask)
			}
			metrics, err := f.db.InsightMetrics(ctx, []string{"play_completion"}, f.window, false, f.window.To)
			if err != nil || len(metrics) != 1 {
				t.Fatal("completion metric", metrics, err)
			}
			wantCompleted := float64(0)
			if reason == "completed" {
				wantCompleted = 1
			}
			if metrics[0].Numerator != wantCompleted || metrics[0].Denominator != 1 {
				t.Fatalf("lost ended-play denominator: %+v", metrics[0])
			}
			bands, err := f.db.InsightBreakdown(ctx, "listening_coverage", "band", f.window)
			if err != nil || len(bands) != insights.PlayCoverageBands {
				t.Fatal("lost coverage denominators", bands, err)
			}
			for _, band := range bands {
				wantHeard := float64(0)
				index, err := strconv.Atoi(band.Key)
				if err != nil {
					t.Fatal(err)
				}
				if index < 10 {
					wantHeard = 1
				}
				if band.Numerator != wantHeard || band.Denominator != 1 {
					t.Fatalf("wrong coverage after backward seek: %+v", band)
				}
			}
		})
	}
}
