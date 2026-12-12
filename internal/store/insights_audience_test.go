package store

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/insights"
)

func TestInsightSharedAudienceSQLMatchesIndividualMetrics(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	// Non-round audible amounts exercise the shared minutes-to-hours conversion.
	if _, err := f.db.db.Exec(`INSERT INTO listener_activity(listener_id,session_id,segment_id,day,listened_ms) VALUES('private-real-one','session','segment-b',?,12345)`, f.window.From.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	ids := []string{"listeners", "listened_segments", "skip_rate", "spend_usd", "cost_per_listened_hour"}
	same := func(got, want insights.Snapshot) {
		t.Helper()
		if math.Abs(got.Numerator-want.Numerator) > 1e-9 || math.Abs(got.Denominator-want.Denominator) > 1e-9 || got.Unknown != want.Unknown || got.Count != want.Count || got.Reason != want.Reason || got.SmallSample != want.SmallSample || (got.Value == nil) != (want.Value == nil) {
			t.Fatalf("shared %+v individual %+v", got, want)
		}
		if got.Value != nil && math.Abs(*got.Value-*want.Value) > 1e-9 {
			t.Fatal("value mismatch", *got.Value, *want.Value)
		}
	}
	for _, station := range []string{"", "station-a", "station-b"} {
		for _, partial := range []bool{false, true} {
			q := f.window
			q.Station = station
			if partial {
				q.From = q.From.Add(12 * time.Hour)
				q.To = q.To.Add(-6 * time.Hour)
			}
			for _, compare := range []bool{false, true} {
				got, err := f.db.InsightMetrics(ctx, ids, q, compare, f.window.To)
				if err != nil {
					t.Fatal(err)
				}
				for i, id := range ids {
					single, err := f.db.InsightMetrics(ctx, []string{id}, q, compare, f.window.To)
					if err != nil {
						t.Fatal(id, err)
					}
					want := single[0]
					same(got[i].Snapshot, want.Snapshot)
					if compare {
						same(*got[i].Previous, *want.Previous)
					}
					if len(got[i].Series) != len(want.Series) {
						t.Fatal("series length", id)
					}
					for j, p := range want.Series {
						if got[i].Series[j].Day != p.Day {
							t.Fatal("series day", id)
						}
						same(got[i].Series[j].Snapshot, p.Snapshot)
					}
				}
			}
		}
	}
}
