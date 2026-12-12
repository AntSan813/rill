package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

func TestReadinessPreparationIsInsertOnlyAndSurvivesPromotionAndReopen(t *testing.T) {
	db, station, path := briefStoreFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC)
	op, created, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{
		ID: "readiness-fixture", Kind: "station_recording", StationID: station.ID, ResourceID: "story",
		Background: true, Status: domain.WorkflowStatusPending, CreatedAt: now, Deadline: now.Add(time.Hour), Input: json.RawMessage(`{}`),
	})
	if err != nil || !created {
		t.Fatal(op, created, err)
	}
	first := ReadinessPreparation{OperationID: op.ID, StationID: station.ID, StoryID: "story", CoverageID: "coverage", Stage: domain.ReadinessListeningNow, Target: 3, StartedAt: now}
	if err := db.RecordReadinessPreparation(ctx, first); err != nil {
		t.Fatal(err)
	}
	if promoted, err := db.PromoteWorkflow(ctx, op.ID, now.Add(time.Minute)); err != nil || promoted.Background {
		t.Fatal(promoted, err)
	}
	retry := first
	retry.Stage, retry.Target, retry.StartedAt = domain.ReadinessQuiet, 1, now.Add(time.Hour)
	if err := db.RecordReadinessPreparation(ctx, retry); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.ReadinessPreparations(ctx, station.ID)
	if err != nil || len(got) != 1 || got[0] != first {
		t.Fatal("retry/promotion/startup rewrote original preparation", got, err)
	}
	last, err := reopened.LastReadinessPreparation(ctx, station.ID)
	if err != nil || !last.Equal(now) {
		t.Fatal(last, err)
	}
	if last, err := reopened.LastReadinessPreparation(ctx, "missing"); err != nil || !last.IsZero() {
		t.Fatal("missing preparation fabricated a fill time", last, err)
	}
	var sql string
	if err := reopened.db.QueryRow("SELECT sql FROM sqlite_master WHERE name='readiness_preparation_station_date'").Scan(&sql); err != nil {
		t.Fatal(err)
	}
	if sql != "CREATE INDEX readiness_preparation_station_date ON readiness_preparations(station_id,started_at)" {
		t.Fatal("unexpected expression index", sql)
	}
}

func TestReadinessPreemptionSerializesWithListenerPromotion(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC)
	for _, promotionFirst := range []bool{true, false} {
		id := fmt.Sprintf("promotion-first-%t", promotionFirst)
		if _, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: id, Kind: "station_preparation", StationID: station.ID, ResourceID: "story", Background: true, CreatedAt: at, Deadline: at.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if promotionFirst {
			if _, err := db.PromoteWorkflow(ctx, id, at); err != nil {
				t.Fatal(err)
			}
		}
		closed, err := db.PreemptBackgroundWorkflow(ctx, id, at)
		if err != nil || closed == promotionFirst {
			t.Fatal("preemption ignored prior listener intent", closed, err)
		}
		value, err := db.PromoteWorkflow(ctx, id, at)
		if err != nil {
			t.Fatal(err)
		}
		if promotionFirst {
			if value.Background || domain.WorkflowStatusClosed(value.Status) {
				t.Fatal("promoted work was canceled", value)
			}
		} else if value.Status != domain.WorkflowStatusCanceled || value.Code != "background_preempted" {
			t.Fatal("promotion rewrote a closed occurrence", value)
		}
	}
}

func readinessCompletionFixture(t *testing.T, db *Store, station string, now time.Time) []domain.StationCoverage {
	t.Helper()
	ctx := context.Background()
	if err := db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	story := domain.Story{ID: "readiness-story", Version: 1, DevelopmentVersion: 1, FirstSeen: now, UpdatedAt: now}
	raw, _ := json.Marshal(story)
	if _, err := db.db.Exec("INSERT INTO stories(id,data) VALUES(?,?)", story.ID, string(raw)); err != nil {
		t.Fatal(err)
	}
	values := []domain.StationCoverage{}
	for i := 1; i <= 3; i++ {
		segment := domain.Segment{ID: fmt.Sprintf("readiness-segment-%d", i), StoryID: story.ID, StoryVersion: 1, DevelopmentVersion: i, CacheKey: fmt.Sprintf("ready-cache-%d", i), CreatedAt: now}
		coverage := domain.AutomaticCoverage(station, story.ID, "new", nil, now)
		coverage.Coverage.Development = i
		coverage.CoverageID = coverage.Coverage.ID()
		show := domain.Show{ID: fmt.Sprintf("readiness-show-%d", i), ChannelID: station, CreatedAt: now, Items: []domain.ShowItem{{Position: 0, StoryID: story.ID, SegmentID: segment.ID, Coverage: &coverage}}}
		if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
			t.Fatal(err)
		}
		stored, err := db.StationCoverage(ctx, station, segment.ID)
		if err != nil {
			t.Fatal(err)
		}
		values = append(values, stored)
	}
	return values
}

func TestReadinessRegularHeardOverlapUsesAllRegularsAndExactStationFacts(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC)
	coverage := readinessCompletionFixture(t, db, station.ID, now)
	complete := func(listener string, i int) {
		t.Helper()
		value := coverage[i]
		_, err := db.CompletePublication(ctx, listener, listener, false, domain.ExactCompletion{CompletionID: fmt.Sprintf("%s-%d", listener, i), StationID: station.ID, PublicationID: value.PublicationID, SegmentID: value.SegmentID, Coverage: value.Coverage}, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, listener := range []string{"alice", "bob", "carol"} {
		complete(listener, 0)
	}
	complete("alice", 1)
	complete("bob", 1)
	// Legacy segment-only history must not grant an exact third coverage.
	if err := db.MarkHeard(ctx, "alice", coverage[2].SegmentID, now); err != nil {
		t.Fatal(err)
	}
	session := func(listener string) domain.ReadinessSession {
		return domain.ReadinessSession{ListenerID: listener, StartedAt: now.Add(-time.Hour), UpdatedAt: now, ListenedMS: 1}
	}
	cases := []struct {
		name     string
		sessions []domain.ReadinessSession
		want     []int
	}{
		{"none", nil, nil},
		{"one", []domain.ReadinessSession{session("alice")}, []int{0, 1}},
		{"several", []domain.ReadinessSession{session("alice"), session("bob"), session("carol")}, []int{0}},
		{"one-unheard-regular", []domain.ReadinessSession{session("alice"), session("newcomer")}, nil},
		{"silent-is-not-regular", []domain.ReadinessSession{session("alice"), {ListenerID: "newcomer", UpdatedAt: now}}, []int{0, 1}},
		{"old-is-not-regular", []domain.ReadinessSession{session("alice"), {ListenerID: "newcomer", UpdatedAt: now.Add(-domain.RegularsWindow - time.Second), ListenedMS: 10}}, []int{0, 1}},
		{"duplicate-sessions", []domain.ReadinessSession{session("alice"), session("alice")}, []int{0, 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := db.RegularsHeardCoverage(ctx, station.ID, tc.sessions, now)
			if err != nil || len(got) != len(tc.want) {
				t.Fatal(got, err)
			}
			for _, i := range tc.want {
				if !got[coverage[i].CoverageID] {
					t.Fatal("missing common exact coverage", i, got)
				}
			}
			other, err := db.RegularsHeardCoverage(ctx, "other-station", tc.sessions, now)
			if err != nil || len(other) != 0 {
				t.Fatal("coverage escaped its station", other, err)
			}
		})
	}
}

func TestReadinessRegularHeardOverlapCapsToMostRecentRegulars(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC)
	coverage := readinessCompletionFixture(t, db, station.ID, now)[0]
	var sessions []domain.ReadinessSession
	for i := 0; i < domain.RegularsLimit+1; i++ {
		listener := fmt.Sprintf("listener-%02d", i)
		sessions = append(sessions, domain.ReadinessSession{ListenerID: listener, StartedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Duration(i) * time.Minute), ListenedMS: 1})
		if i == domain.RegularsLimit {
			continue // The oldest extra listener has not heard this coverage.
		}
		_, err := db.CompletePublication(ctx, listener, listener, false, domain.ExactCompletion{CompletionID: "completion", StationID: station.ID, PublicationID: coverage.PublicationID, SegmentID: coverage.SegmentID, Coverage: coverage.Coverage}, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.RegularsHeardCoverage(ctx, station.ID, sessions, now)
	if err != nil || len(got) != 1 || !got[coverage.CoverageID] {
		t.Fatal("old twenty-first regular changed heard overlap", got, err)
	}
}

func TestReadinessRegularHeardOverlapIncludesSkipUnion(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC)
	coverage := readinessCompletionFixture(t, db, station.ID, at)
	other := domain.DefaultChannel()
	other.ID = "other-skip-station"
	other, err := db.EnsureChannel(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	// The very same immutable segment can belong to two stations. The skip's
	// session, rather than that shared show membership, identifies its station.
	otherCoverage := domain.AutomaticCoverage(other.ID, coverage[0].Coverage.StoryID, "new", nil, at)
	otherShow := domain.Show{ID: "other-skip-show", ChannelID: other.ID, CreatedAt: at, Items: []domain.ShowItem{{SegmentID: coverage[0].SegmentID, StoryID: coverage[0].Coverage.StoryID, Coverage: &otherCoverage}}}
	if err := db.Publish(ctx, otherShow, nil); err != nil {
		t.Fatal(err)
	}
	complete := func(listener string, i int) {
		t.Helper()
		value := coverage[i]
		_, err := db.CompletePublication(ctx, listener, listener, false, domain.ExactCompletion{CompletionID: listener, StationID: station.ID, PublicationID: value.PublicationID, SegmentID: value.SegmentID, Coverage: value.Coverage}, at)
		if err != nil {
			t.Fatal(err)
		}
	}
	skip := func(listener, stationID string, i int) {
		t.Helper()
		segment := coverage[i].SegmentID
		value := ListeningHeartbeat{StationID: &stationID, Ended: true, Segments: []ListeningSegment{{SegmentID: segment}}, Skips: []ListeningSkip{{SegmentID: segment}}}
		if _, err := db.RecordListening(ctx, listener, listener, value, at); err != nil {
			t.Fatal(err)
		}
	}
	complete("mixed-completed", 0)
	skip("mixed-skipped", station.ID, 0)
	skip("all-skipped-a", station.ID, 1)
	skip("all-skipped-b", station.ID, 1)
	skip("first-development", station.ID, 0)
	skip("second-development", station.ID, 1)
	skip("station-a-listener", station.ID, 0)
	skip("station-b-listener", other.ID, 0)
	for _, tc := range []struct {
		name      string
		station   string
		listeners []string
		want      map[string]bool
	}{
		{"mixed-completion-and-skip", station.ID, []string{"mixed-completed", "mixed-skipped"}, map[string]bool{coverage[0].CoverageID: true}},
		{"all-skipped", station.ID, []string{"all-skipped-a", "all-skipped-b"}, map[string]bool{coverage[1].CoverageID: true}},
		{"newcomer-keeps-coverage-eligible", station.ID, []string{"all-skipped-a", "newcomer"}, map[string]bool{}},
		{"different-exact-development", station.ID, []string{"first-development", "second-development"}, map[string]bool{}},
		{"other-station-skip-is-not-heard-here", station.ID, []string{"station-a-listener", "station-b-listener"}, map[string]bool{}},
		{"same-segment-does-not-cross-stations", other.ID, []string{"station-a-listener", "station-b-listener"}, map[string]bool{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessions := []domain.ReadinessSession{}
			for _, listener := range tc.listeners {
				sessions = append(sessions, domain.ReadinessSession{ListenerID: listener, StartedAt: at.Add(-time.Hour), UpdatedAt: at, ListenedMS: 1})
			}
			got, err := db.RegularsHeardCoverage(ctx, tc.station, sessions, at)
			if err != nil || len(got) != len(tc.want) {
				t.Fatalf("readiness disagrees with exact listener heard union: got=%+v want=%+v err=%v", got, tc.want, err)
			}
			for id := range tc.want {
				if !got[id] {
					t.Fatalf("missing shared skip/completion coverage: got=%+v want=%+v", got, tc.want)
				}
			}
		})
	}
}

func TestReadinessAheadSpendTracksBackgroundStationChargesAndUnknowns(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	ctx := context.Background()
	week := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	day := week.AddDate(0, 0, 6)
	insert := func(at time.Time, stationID, stage string, background bool, indexed *usage.MicroUSD, historical *float64) {
		t.Helper()
		event := map[string]any{"station_id": stationID, "stage": stage, "at": at}
		if background {
			event["background"] = true
		}
		if historical != nil {
			event["estimated_usd"] = historical
		}
		raw, _ := json.Marshal(event)
		if _, err := db.db.Exec("INSERT INTO usage_events(at,station_id,data,charged_microusd) VALUES(?,?,?,?)", at.Format(sqlTimeLayout), stationID, string(raw), indexed); err != nil {
			t.Fatal(err)
		}
	}
	charge := usage.MicroUSD(12_345)
	historical := .03
	insert(day.Add(time.Hour), station.ID, "speech", true, &charge, nil)
	insert(day.Add(-time.Hour), station.ID, "writer", true, nil, &historical)
	insert(day.Add(2*time.Hour), station.ID, "checker", true, nil, nil)
	insert(day.Add(-2*time.Hour), station.ID, "writer", true, nil, nil)
	insert(day, station.ID, "story_judge", true, &charge, nil)
	insert(day, station.ID, "speech", false, &charge, nil) // Old/missing marker is foreground.
	insert(day, "other", "speech", true, &charge, nil)
	insert(week.Add(-time.Second), station.ID, "speech", true, &charge, nil)
	insert(week.AddDate(0, 0, 7), station.ID, "speech", true, &charge, nil)
	got, err := db.ReadinessAheadSpend(ctx, station.ID, week, week.AddDate(0, 0, 7), day, day.AddDate(0, 0, 1))
	if err != nil || got.WeekMicroUSD != charge+30_000 || got.DayMicroUSD != charge || got.WeekUnknownCharges != 2 || got.DayUnknownCharges != 1 {
		t.Fatal(got, err)
	}
	// Reads do not backfill historical charges, preserving rollback rows.
	var historicalCharge sql.NullInt64
	if err := db.db.QueryRow("SELECT charged_microusd FROM usage_events WHERE at=?", day.Add(-time.Hour).Format(sqlTimeLayout)).Scan(&historicalCharge); err != nil || historicalCharge.Valid {
		t.Fatal("read changed a historical ledger row", historicalCharge, err)
	}
	rolled, err := db.ReadinessAheadSpend(ctx, station.ID, week.AddDate(0, 0, 7), week.AddDate(0, 0, 14), day.AddDate(0, 0, 1), day.AddDate(0, 0, 2))
	if err != nil || rolled.WeekMicroUSD != charge || rolled.DayMicroUSD != charge || rolled.WeekUnknownCharges != 0 || rolled.DayUnknownCharges != 0 {
		t.Fatal("day/week rollover retained prior charges", rolled, err)
	}
}

func TestReadinessWorkflowsIncludesAllOpenStationWorkAndFutureRetries(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC)
	insert := func(id, kind, stationID, status string, background bool, deadline time.Time) {
		t.Helper()
		op := domain.WorkflowOperation{ID: id, Kind: kind, StationID: stationID, ResourceID: id, Status: status, Background: background, CreatedAt: now, UpdatedAt: now, Deadline: deadline, RetryAt: now.Add(time.Hour), Input: json.RawMessage(`{}`)}
		raw, err := json.Marshal(op)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.Exec("INSERT INTO workflow_operations(id,kind,station_id,resource_id,status,created_at,data) VALUES(?,?,?,?,?,?,?)", id, kind, stationID, id, status, now.Format(sqlTimeLayout), string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 105; i++ {
		insert(fmt.Sprintf("open-%03d", i), "station_preparation", station.ID, domain.WorkflowStatusWaiting, true, now.Add(2*time.Hour))
	}
	insert("promoted", "station_preparation", station.ID, domain.WorkflowStatusRunning, false, now.Add(time.Hour))
	insert("different-station", "station_preparation", "other", domain.WorkflowStatusPending, true, now.Add(time.Hour))
	insert("different-kind", "creator_generation", station.ID, domain.WorkflowStatusPending, true, now.Add(time.Hour))
	insert("expired", "station_preparation", station.ID, domain.WorkflowStatusPending, true, now)
	for _, status := range domain.ClosedWorkflowStatuses() {
		insert("closed-"+status, "station_preparation", station.ID, status, true, now.Add(time.Hour))
	}
	got, err := db.ReadinessWorkflows(ctx, station.ID, now)
	if err != nil || len(got) != 106 {
		t.Fatal("station progress was truncated or included closed work", len(got), err)
	}
	var promoted, waiting int
	for _, value := range got {
		if !value.Background {
			promoted++
		}
		if value.Status == domain.WorkflowStatusWaiting && value.RetryAt.After(now) {
			waiting++
		}
	}
	if promoted != 1 || waiting != 105 {
		t.Fatal("promotion/future retry lost from open work", promoted, waiting)
	}
}
