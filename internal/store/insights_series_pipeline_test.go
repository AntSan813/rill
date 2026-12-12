package store

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

func insightTestJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func insightTestExec(t *testing.T, db *Store, query string, args ...any) {
	t.Helper()
	if _, err := db.db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
func insightTestTerminalOperation(t *testing.T, db *Store, w insights.Query, id, status, code string) domain.WorkflowOperation {
	t.Helper()
	ctx := context.Background()
	operation, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: id, Kind: "dialogue", StationID: "a", ResourceID: "s1", CreatedAt: w.From, Deadline: w.To, Input: insightTestJSON(t, map[string]any{})})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetWorkflowState(ctx, operation.ID, status, "review", code, nil, w.From.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	return operation
}
func insightTestAppendReportRevision(t *testing.T, db *Store, at time.Time) {
	t.Helper()
	insightTestExec(t, db, `INSERT INTO report_versions(report_id,version,data)SELECT report_id,2,json_set(data,'$.retrieved_at',?,'$.title','Later reporting')FROM report_versions WHERE report_id='r2' AND version=1`, at.Format(time.RFC3339Nano))
}

func TestInsightPipelineRollupDaysRemainStableAfterSupportedLaterChanges(t *testing.T) {
	type fixture struct {
		before func(*testing.T, *Store, insights.Query)
		later  func(*testing.T, *Store, insights.Query, time.Time)
	}
	cases := map[string]fixture{
		"reports_imported": {later: func(t *testing.T, db *Store, w insights.Query, at time.Time) {
			// A later evidence revision and a newly established story relationship do
			// not replace the report's first version or its original import clock.
			insightTestAppendReportRevision(t, db, at)
			insightTestExec(t, db, `INSERT INTO story_reports(report_id,story_id)VALUES('r2','s2')`)
		}},
		"segments_published": {later: func(t *testing.T, db *Store, w insights.Query, at time.Time) {
			if _, err := db.WithdrawPublication(context.Background(), "a", "pc", w.Actor, true, at); err != nil {
				t.Fatal(err)
			}
			insightTestExec(t, db, `UPDATE station_publications SET superseded_at=? WHERE id='pc'`, at.Format(sqlTimeLayout))
		}},
		"operations_failed": {before: func(t *testing.T, db *Store, w insights.Query) {
			insightTestTerminalOperation(t, db, w, "stable-failure", "failed", "provider_error")
		}, later: func(t *testing.T, db *Store, w insights.Query, at time.Time) {
			ctx := context.Background()
			if err := db.SetWorkflowState(ctx, "stable-failure", "done", "review", "", nil, at); !errors.Is(err, ErrWorkflowChanged) {
				t.Fatal("closed receipt mutated", err)
			}
			retry, _, err := db.RetryWorkflow(ctx, "stable-failure", at, at.Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			if err = db.SetWorkflowState(ctx, retry.ID, "failed", "review", "provider_error", nil, at.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
		}},
		"operations_rejected": {before: func(t *testing.T, db *Store, w insights.Query) {
			insightTestTerminalOperation(t, db, w, "stable-rejection", "rejected", "editorial_review_rejected")
		}, later: func(t *testing.T, db *Store, w insights.Query, at time.Time) {
			ctx := context.Background()
			if err := db.SetWorkflowState(ctx, "stable-rejection", "done", "review", "", nil, at); !errors.Is(err, ErrWorkflowChanged) {
				t.Fatal("closed editorial receipt mutated", err)
			}
			next := w
			next.From = at
			next.To = at.Add(time.Hour)
			insightTestTerminalOperation(t, db, next, "later-rejection", "rejected", "editorial_review_rejected")
		}},
		"capture_rate": {later: func(t *testing.T, db *Store, w insights.Query, at time.Time) {
			tx, err := db.db.BeginTx(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			report := domain.Article{ID: "r1", FullerEvidence: &domain.FullerEvidence{SourceID: "one", CheckedAt: at, Status: "acquired", PolicySHA256: "policy", AttemptCount: 2}}
			if err = recordFullerEvidenceAttempt(context.Background(), tx, report); err != nil {
				t.Fatal(err)
			}
			// Redelivery is an ignored immutable observation, not an update of its day.
			if err = recordFullerEvidenceAttempt(context.Background(), tx, report); err != nil {
				t.Fatal(err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}},
		"reports_filed": {later: func(t *testing.T, db *Store, w insights.Query, at time.Time) {
			if _, err := db.TriageFeedback(context.Background(), "f0", 1, "resolved", at); err != nil {
				t.Fatal(err)
			}
		}},
		"listener_reports_filed": {before: func(t *testing.T, db *Store, w insights.Query) {
			insightTestExec(t, db, `INSERT INTO listener_reports(id,kind,category,status,station_id,segment_id,submitter_key,request_id,payload_hash,created_at,revision,data)VALUES('new-report','problem','content','new','a','g1','opaque','request','hash',?,1,'{}')`, w.From.Format(sqlTimeLayout))
		}, later: func(t *testing.T, db *Store, w insights.Query, at time.Time) {
			if _, err := db.TriageListenerReport(context.Background(), "new-report", 1, "fixed", "admin", "", at); err != nil {
				t.Fatal(err)
			}
		}},
	}
	// Listening proofs include TestInsightPlayRollupsKeepStartCountsAfterLateEnds.
	for _, m := range insights.Catalog() {
		if m.Series == "rollup" && m.Source != "usage" && m.Source != "activity" && m.Source != "completions" && m.Source != "cost_activity" && m.Source != "plays" && m.Source != "plays_ended" && m.Source != "client_errors" {
			if _, ok := cases[m.ID]; !ok {
				t.Fatalf("missing pipeline rollup mutation proof for %s", m.ID)
			}
		}
	}
	for id, tc := range cases {
		t.Run(id, func(t *testing.T) {
			db, w := seedInsightPipeline(t)
			ctx := context.Background()
			m, _ := insights.Lookup(id)
			if m.Series != "rollup" {
				t.Fatalf("mutation proof assigned to non-rollup metric %s", id)
			}
			if tc.before != nil {
				tc.before(t, db, w)
			}
			reader, err := db.insightReader(ctx, w)
			if err != nil {
				t.Fatal(err)
			}
			before, err := reader.live(ctx, m, w)
			if err != nil {
				t.Fatal(err)
			}
			now := w.To.Add(5 * 24 * time.Hour)
			if err = db.InsightRollupDay(ctx, w.From.Format(time.DateOnly), now); err != nil {
				t.Fatal(err)
			}
			tc.later(t, db, w, now)
			after, err := reader.live(ctx, m, w)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("%s old live day changed after later supported mutation: before %+v; after %+v", id, before, after)
			}
			if err = db.RecomputeInsightRollups(ctx, now.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			values, err := db.InsightMetrics(ctx, []string{id}, w, false, now.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			if len(values[0].Series) != 1 || !reflect.DeepEqual(values[0].Series[0].Snapshot, before) || !reflect.DeepEqual(values[0].Snapshot, before) {
				t.Fatalf("%s saved past day disagrees: %+v; expected %+v", id, values, before)
			}
		})
	}
}

func TestInsightLivePipelineSeriesFollowLaterDataForEveryMetric(t *testing.T) {
	ctx := context.Background()
	ids := []string{"reports_matched", "stories_new", "stories_judged", "stories_accepted", "scripts_started", "scripts_passed", "time_to_publish", "source_fetch_errors"}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			db, w := seedInsightPipeline(t)
			m, _ := insights.Lookup(id)
			if m.Series != "live" {
				t.Fatalf("expected %s live", id)
			}
			later := w.To.Add(5 * 24 * time.Hour)
			// These old dialogue and fetch operations can finish after their creation
			// cohort's recomputation window. Their event-clock cohorts stay live.
			pending, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "later-terminal", Kind: "dialogue", StationID: "a", ResourceID: "s1", CreatedAt: w.From, Deadline: later.Add(time.Hour), Input: insightTestJSON(t, map[string]any{})})
			if err != nil {
				t.Fatal(err)
			}
			fetch, err := db.BeginFetch(ctx, domain.Source{ID: "one", Name: "One"}, nil, w.From.Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			if err = db.InsightRollupDay(ctx, w.From.Format(time.DateOnly), later); err != nil {
				t.Fatal(err)
			}
			before, err := db.InsightMetrics(ctx, []string{id}, w, false, later)
			if err != nil {
				t.Fatal(err)
			}
			insightTestExec(t, db, `INSERT INTO story_reports(report_id,story_id)VALUES('r2','s2')`)
			if err = db.SetWorkflowState(ctx, pending.ID, "done", "review", "", nil, later); err != nil {
				t.Fatal(err)
			}
			// Same-station preparation results may publish a completed old dialogue.
			prep, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "later-published", Kind: "station_preparation", StationID: "a", ResourceID: "s1", CreatedAt: later, Deadline: later.Add(time.Hour), Input: insightTestJSON(t, map[string]any{})})
			if err != nil {
				t.Fatal(err)
			}
			if err = db.SetWorkflowState(ctx, prep.ID, "ready", "recording", "", insightTestJSON(t, map[string]string{"composition_id": pending.ID, "segment_id": "g1"}), later.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			fetch.Status = "error"
			if err = db.FinishFetch(ctx, fetch, nil, later); err != nil {
				t.Fatal(err)
			}
			insightTestAppendReportRevision(t, db, later)
			insightTestExec(t, db, `INSERT INTO story_judgments(cache_key,station_id,story_id,state,data)VALUES('later-judgment','a','s1','succeeded',?)`, string(insightTestJSON(t, domain.StoryJudgment{At: later, Fit: true, Weight: "deep", Kind: "update", Model: "later"})))
			// Material frame approval moves an existing frame's first_seen clock.
			if id == "stories_new" {
				insightTestMaterialFrameClock(t, db, w, later)
			}
			if err = db.RecomputeInsightRollups(ctx, later.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			got, err := db.InsightMetrics(ctx, []string{id}, w, false, later.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			reader, err := db.insightReader(ctx, w)
			if err != nil {
				t.Fatal(err)
			}
			live, err := reader.live(ctx, m, w)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got[0].Snapshot, live) {
				t.Fatal("live total mismatch", got, live)
			}
			for _, point := range got[0].Series {
				q := w
				from, to, err := insightDayWindow(point.Day, got[0].TimeZone)
				if err != nil {
					t.Fatal(err)
				}
				q.From = maxTime(w.From, from)
				q.To = minTime(w.To, to)
				daily, err := reader.live(ctx, m, q)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(point.Snapshot, daily) {
					t.Fatalf("%s daily series %+v; live %+v", id, point, daily)
				}
			}
			var saved int
			if err = db.db.QueryRow(`SELECT COUNT(*) FROM insight_rollups WHERE metric_id=?`, id).Scan(&saved); err != nil || saved != 0 {
				t.Fatal("live metric persisted", id, saved, err)
			}
			if (id == "reports_matched" || id == "scripts_passed" || id == "source_fetch_errors") && reflect.DeepEqual(before[0].Snapshot, got[0].Snapshot) {
				t.Fatal("later cohort mutation did not exercise changed history", id, got)
			}
		})
	}
}

func insightTestMaterialFrameClock(t *testing.T, db *Store, w insights.Query, later time.Time) {
	t.Helper()
	ctx := context.Background()
	report, err := one[domain.Article](db.db.QueryRow(`SELECT data FROM report_versions WHERE report_id='r1' AND version=1`))
	if err != nil {
		t.Fatal(err)
	}
	story, err := db.Story(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	story.Sources = []domain.Article{report}
	story.Version = 1
	story.DevelopmentVersion = 1
	insightTestExec(t, db, `UPDATE stories SET data=? WHERE id='s1'`, string(insightTestJSON(t, story)))
	insightTestExec(t, db, `UPDATE sources SET data=json_set(data,'$.enabled',json('true')) WHERE id='one'`)
	target := domain.FrameTarget{Frame: domain.StoryFrame{ID: "insight-frame", StationID: "a", Question: "What changed?", Members: []domain.FrameMember{{StoryID: "s1", Development: 1, EvidenceRevision: 1, ReportIDs: []string{"r1"}, Relationship: "Direct evidence"}}}, PromisedPoints: []string{"The initial finding"}, OrientationPoints: []string{"The reporting context"}, Story: domain.Story{Sources: []domain.Article{report}, LatestPublishedAt: w.From}, EvidenceHash: "initial-evidence"}
	channel, err := db.Channel(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	first, err := db.ApproveFrameTarget(ctx, target, true, channel.SettingsVersion, w.Actor, true, w.From.Add(time.Hour))
	if err != nil {
		t.Fatal("initial frame", err, channel.SettingsVersion, story, report)
	}
	m, _ := insights.Lookup("stories_new")
	reader, err := db.insightReader(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	before, err := reader.live(ctx, m, w)
	if err != nil {
		t.Fatal(err)
	}
	next := first
	next.EvidenceHash = "later-material-evidence"
	next.Story.LatestPublishedAt = later
	next.PromisedPoints = []string{"A later material finding"}
	if _, err = db.ApproveFrameTarget(ctx, next, true, channel.SettingsVersion, w.Actor, true, later); err != nil {
		t.Fatal("material frame", err)
	}
	after, err := reader.live(ctx, m, w)
	if err != nil {
		t.Fatal(err)
	}
	if before.Numerator-after.Numerator != 1 {
		t.Fatal("material frame did not move first_seen out of old window", before, after)
	}
}
