package api

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type readinessSpendingWriter struct {
	*developerPreparationWriter
	server *Server
}

func (p readinessSpendingWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	raw, err := p.developerPreparationWriter.GenerateJSON(ctx, request)
	if err == nil && request.Task == "dialogue" {
		err = p.server.Store.RecordUsage(ctx, usage.Event{Operation: usage.Operation{StationID: p.server.Producer.SnapshotChannel().ID, Provider: "fiction", Model: "fixture", Namespace: "readiness-fixture", Stage: "dialogue"}, At: p.server.now(), Outcome: "response", Tokens: &usage.Tokens{Input: domain.AheadStoryEstimate}})
	}
	return raw, err
}

func TestReadinessLoopRechecksSpendBetweenStories(t *testing.T) {
	for _, test := range []struct {
		name  string
		spend int64
		age   time.Duration
	}{
		{"share", 4_700_000, 24 * time.Hour}, {"daily_pace", 1_200_000, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, writer, speech := developerReadinessFixture(t, 6)
			readinessBudgetRecordSpend(t, s, s.now().Add(-test.age), test.spend)
			s.Producer.Text = readinessSpendingWriter{writer, s}
			s.prepareDeveloperStories(context.Background())
			if writer.writes.Load() != 1 || speech.calls.Load() != 1 {
				t.Fatal("one story's spend did not fence the next dispatch", writer.writes.Load(), speech.calls.Load())
			}
			state, err := s.readinessPolicyState(context.Background(), "ai-tech", s.now())
			if err != nil || state.CanFill || state.Budget.CanPrepare {
				t.Fatal("spent allowance still admits a story", state, err)
			}
		})
	}
}

func readinessBudgetSetClock(s *Server, now time.Time) {
	s.Now = func() time.Time { return now }
	s.Producer.Now = s.Now
}

func readinessBudgetSetZone(t *testing.T, s *Server, zone string) {
	t.Helper()
	ctx := context.Background()
	policy, err := s.Store.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Weekly.Timezone = zone
	// A requested timezone becomes effective at the next weekly boundary. Make
	// the fixture request in the prior fortnight, rather than bypassing that rule.
	if _, err := s.Store.SaveProductionPolicyAt(ctx, policy, policy.Version, developerPreparationAt.Add(-14*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	policy, err = s.Store.ProductionPolicy(ctx)
	if err != nil || policy.Weekly.ZoneAt(s.now()) != zone {
		t.Fatalf("weekly timezone = %+v, err=%v", policy.Weekly, err)
	}
}

func readinessBudgetRecordSpend(t *testing.T, s *Server, at time.Time, amount int64) {
	t.Helper()
	ctx := context.Background()
	pricing, err := s.Store.PricingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pricing.Rates = append(pricing.Rates, usage.Rate{Provider: "fiction", Model: "fixture", Namespace: "readiness-fixture", InputPerMillion: "1", OutputPerMillion: "0", CachedInputPerMillion: "0", Source: "local fake rate"})
	if _, err := s.Store.SavePricing(ctx, pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	event := usage.Event{Operation: usage.Operation{StationID: s.Producer.SnapshotChannel().ID, Provider: "fiction", Model: "fixture", Namespace: "readiness-fixture", Stage: "dialogue"}, At: at, Outcome: "response", Tokens: &usage.Tokens{Input: amount}}
	if err := s.Store.RecordUsage(usage.WithBackground(ctx), event); err != nil {
		t.Fatal(err)
	}
}

func readinessBudgetImportFresh(t *testing.T, s *Server, now time.Time, suffix string) {
	t.Helper()
	if _, err := s.Store.Import(context.Background(), []domain.Article{{URL: "https://fixture.example/readiness-time-" + suffix, Publisher: "Fixture", Title: "AI readiness time boundary " + suffix, Excerpt: "A distinct fictional AI research result with measured evidence.", PublishedAt: now}}, now); err != nil {
		t.Fatal(err)
	}
}

func TestReadinessLoopDailyPaceResumesAtLocalMidnight(t *testing.T) {
	s, writer, speech := developerReadinessFixture(t, 4)
	ctx := context.Background()
	readinessBudgetSetZone(t, s, "America/New_York")
	readinessBudgetRecordSpend(t, s, developerPreparationAt, 1_300_000)
	station := s.Producer.SnapshotChannel().ID
	state, err := s.readinessPolicyState(ctx, station, s.now())
	if err != nil {
		t.Fatal(err)
	}
	_, midnight := domain.ReadinessDayWindow(s.now(), state.Zone)
	if state.CanFill || state.Budget.CanPrepare || state.Budget.DailyPaceMicroUSD != 1_428_571 || state.NextFillAt == nil || !state.NextFillAt.Equal(midnight) {
		t.Fatalf("daily allowance did not stop the next estimate: %+v", state)
	}
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("daily pace dispatched paid preparation", writer.writes.Load(), speech.calls.Load())
	}
	// UTC midnight arrives four hours before New York's next calendar day.
	readinessBudgetSetClock(s, midnight.Add(-4*time.Hour))
	state, err = s.readinessPolicyState(ctx, station, s.now())
	if err != nil || state.CanFill || state.NextFillAt == nil || !state.NextFillAt.Equal(midnight) {
		t.Fatalf("UTC midnight reset a local-day limit: %+v, %v", state, err)
	}
	readinessBudgetSetClock(s, midnight)
	readinessBudgetImportFresh(t, s, s.now(), "daily-rollover")
	state, err = s.readinessPolicyState(ctx, station, s.now())
	if err != nil || !state.CanFill || !state.Budget.CanPrepare {
		t.Fatalf("local day did not restore the pace: %+v, %v", state, err)
	}
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 3 || speech.calls.Load() != 3 {
		t.Fatal("next local day did not fill the target", writer.writes.Load(), speech.calls.Load())
	}
}

func TestReadinessLoopWeeklyShareSurvivesDayRolloverAndResetsWeekly(t *testing.T) {
	s, writer, speech := developerReadinessFixture(t, 4)
	ctx := context.Background()
	readinessBudgetSetZone(t, s, "America/New_York")
	// Earlier days consume the weekly share without consuming today's pace.
	readinessBudgetRecordSpend(t, s, developerPreparationAt.Add(-24*time.Hour), 4_900_000)
	station := s.Producer.SnapshotChannel().ID
	state, err := s.readinessPolicyState(ctx, station, s.now())
	if err != nil || state.CanFill || state.Budget.CanPrepare || state.Budget.ShareMicroUSD != 5_000_000 {
		t.Fatalf("weekly allowance did not stop the next estimate: %+v, %v", state, err)
	}
	s.prepareDeveloperStories(ctx)
	_, midnight := domain.ReadinessDayWindow(s.now(), state.Zone)
	readinessBudgetSetClock(s, midnight)
	state, err = s.readinessPolicyState(ctx, station, s.now())
	if err != nil || state.CanFill || state.Budget.CanPrepare {
		t.Fatalf("day rollover erased the weekly share: %+v, %v", state, err)
	}
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("weekly share dispatched paid preparation", writer.writes.Load(), speech.calls.Load())
	}
	policy, err := s.Store.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, nextWeek := policy.Weekly.Window(s.now())
	readinessBudgetSetClock(s, nextWeek)
	readinessBudgetImportFresh(t, s, nextWeek, "weekly-rollover")
	state, err = s.readinessPolicyState(ctx, station, s.now())
	if err != nil || !state.CanFill || !state.Budget.CanPrepare {
		t.Fatalf("new week did not restore the share: %+v, %v", state, err)
	}
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 1 || speech.calls.Load() != 1 {
		t.Fatal("new week did not prepare the fresh quiet-stage target", writer.writes.Load(), speech.calls.Load())
	}
}

func TestReadinessLoopSleepingAndAlwaysReadyCutoffs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		preset domain.ReadinessPreset
		age    time.Duration
		target int
		writes int32
	}{
		{"when listening asleep after a week", domain.ReadinessWhenListening, 8 * 24 * time.Hour, 0, 0},
		{"always ready before thirty days", domain.ReadinessAlwaysReady, 29 * 24 * time.Hour, 5, 1},
		{"always ready stops at thirty days", domain.ReadinessAlwaysReady, 30 * 24 * time.Hour, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, writer, speech := developerReadinessFixture(t, 2)
			ctx := context.Background()
			station := s.Producer.SnapshotChannel().ID
			revision, err := s.Store.StationReadiness(ctx, station)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Store.SaveReadinessRevision(ctx, station, revision.Revision, domain.ReadinessSettings{Preset: tc.preset}, store.ReadinessRevision{SavedAt: developerPreparationAt, SavedBy: "fixture", Origin: "owner"}); err != nil {
				t.Fatal(err)
			}
			readinessBudgetSetClock(s, developerPreparationAt.Add(tc.age))
			readinessBudgetImportFresh(t, s, s.now(), fmt.Sprintf("sleep-%d", tc.age/time.Hour))
			state, err := s.readinessPolicyState(ctx, station, s.now())
			if err != nil || state.Target != tc.target || state.CanFill != (tc.target > 0) {
				t.Fatalf("wrong inactivity policy: %+v, %v", state, err)
			}
			if tc.target == 0 && state.Stage != domain.ReadinessAsleep {
				t.Fatalf("station did not sleep: %+v", state)
			}
			s.prepareDeveloperStories(ctx)
			if writer.writes.Load() != tc.writes || speech.calls.Load() != tc.writes {
				t.Fatalf("inactive station production: writes=%d speech=%d want=%d", writer.writes.Load(), speech.calls.Load(), tc.writes)
			}
		})
	}
}

func TestReadinessLoopProductionStopHaltsFill(t *testing.T) {
	s, writer, speech := developerReadinessFixture(t, 4)
	ctx := context.Background()
	policy, err := s.Store.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Stopped = true
	if _, err := s.Store.SaveProductionPolicyAt(ctx, policy, policy.Version, s.now()); err != nil {
		t.Fatal(err)
	}
	state, err := s.readinessPolicyState(ctx, s.Producer.SnapshotChannel().ID, s.now())
	if err != nil || !state.Stopped || state.CanFill || state.NextFillAt != nil {
		t.Fatalf("Production Stop did not halt readiness: %+v, %v", state, err)
	}
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("Production Stop dispatched paid preparation", writer.writes.Load(), speech.calls.Load())
	}
}
