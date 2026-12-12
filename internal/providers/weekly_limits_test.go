package providers

import (
	"context"
	"github.com/AntSan813/rill/internal/usage"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestWeeklyLimitChangeFencesTransportRetry(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(map[bool]string{false: "station", true: "Shared"}[shared], func(t *testing.T) {
			var calls atomic.Int32
			client, db, gate, ctx := controlledTransport(t, 2, 1, func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				return fixtureResponse(request, http.StatusServiceUnavailable, `{"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`), nil
			})
			policy, _ := db.ProductionPolicy(context.Background())
			station := usage.Scope(ctx).StationID
			policy.Weekly = &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 2_000_000, SharedMicroUSD: 2_000_000, Stations: []usage.WeeklyStationLimit{{StationID: station, AdminMicroUSD: 2_000_000}}}
			if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
				t.Fatal(err)
			}
			stage := "dialogue"
			code := "station_budget_exhausted"
			if shared {
				stage = "story_judge"
				code = "shared_budget_exhausted"
			}
			ctx = usage.WithScope(ctx, station, "weekly-retry", stage)
			client.retryWait = func(context.Context, time.Duration) error {
				if gate.Running().Attempts != 0 {
					t.Error("attempt slot held across retry wait")
				}
				policy, _ := db.ProductionPolicy(context.Background())
				if shared {
					policy.Weekly.SharedMicroUSD = 4
				} else {
					policy.Weekly.Stations[0].AdminMicroUSD = 4
				}
				_, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version)
				return err
			}
			job, release, err := gate.BeginJob(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			_, err = client.post(job, "/generate", map[string]any{"max_output_tokens": 300}, 1024)
			blocked, ok := usage.Blocked(err)
			if !ok || blocked.Code != code || calls.Load() != 1 {
				t.Fatalf("retry dispatched beyond weekly limit: calls=%d error=%v", calls.Load(), err)
			}
			events, err := db.UsageEvents(context.Background(), time.Time{}, station)
			if err != nil || len(events) != 1 || events[0].Attempt != 1 || events[0].Admission.ChargedMicroUSD == nil || *events[0].Admission.ChargedMicroUSD != 4 {
				t.Fatal("retry erased or added a charge", events, err)
			}
		})
	}
}
