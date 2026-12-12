package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/testsuite"
)

func TestScriptPolicyCachedRecordingSurvivesUntilReplacementAudio(t *testing.T) {
	for _, scenario := range []string{"stopped", "budget_exhausted", "replacement", "rejected_replacement", "legacy_queue", "legacy_queue_stopped", "late_legacy_publication", "non_durable", "non_durable_rejected_replacement", "no_recording", "new_development", "heard", "source_deselected"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			s, h := setup(t, testSpeech{})
			f, _, _ := finitePreparationFixture(t, s, 20)
			f.finishReview()
			f.finishSpeech()
			importFinitePreparationReport(t, s)
			channel := s.Producer.SnapshotChannel()
			stories, err := s.Store.Stories(ctx)
			if err != nil || len(stories) != 1 {
				t.Fatal("missing rollout evidence", err)
			}
			story := stories[0]
			old := domain.Segment{ID: "old-policy-recording", CacheKey: "old-policy-recording", ChannelID: channel.ID, StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: story.Development(), Title: story.Title, Mode: "new", Format: domain.FormatDiscussion, Sources: story.Sources, Hosts: channel.Hosts, CreatedAt: now, Writer: "local-fixture", Review: "model-reviewed", Turns: []domain.Turn{
				{HostID: channel.Hosts[0].ID, Kind: "fact", Text: "A fictional evaluation was reported.", SourceIDs: []string{story.Sources[0].ID}},
				{HostID: channel.Hosts[1].ID, Kind: "commentary", Text: "Its practical implications remain uncertain.", SourceIDs: []string{}},
			}}
			coverage := domain.AutomaticCoverage(channel.ID, story.ID, "new", nil, story.LatestPublishedAt)
			coverage.SegmentID, coverage.PublicationID, coverage.AssociatedAt = old.ID, domain.AutomaticPublicationID(channel.ID, old.ID), now
			show := domain.Show{ID: domain.Hash("listening-show-v1", channel.ID, coverage.PublicationID), ChannelID: channel.ID, Hosts: channel.Hosts, CreatedAt: now, Items: []domain.ShowItem{{SegmentID: old.ID, StoryID: story.ID, Title: story.Title, Mode: "new", Coverage: &coverage}}}
			if scenario == "legacy_queue" || scenario == "legacy_queue_stopped" {
				show.ID, show.Items[0].Coverage = "old-shared-queue", nil
				err = s.Store.Publish(ctx, show, []domain.Segment{old})
			} else {
				err = s.Store.PublishPrepared(ctx, show, []domain.Segment{old}, channel.SettingsVersion, "alice", false)
			}
			if err != nil {
				t.Fatal(err)
			}
			var assetKey string
			if scenario != "no_recording" {
				asset, err := s.Audio.RenderSegment(usage.WithScope(ctx, channel.ID, story.ID, "story_audio"), old, old.Hosts)
				if err != nil {
					t.Fatal(err)
				}
				assetKey = asset.Key
			}
			if scenario == "stopped" || scenario == "budget_exhausted" || scenario == "legacy_queue_stopped" {
				policy, _ := s.Store.ProductionPolicy(ctx)
				policy.Stopped = scenario != "budget_exhausted"
				if scenario == "budget_exhausted" {
					policy.Limits.BudgetMicroUSD = testBudget(1)
				}
				if _, err := s.Store.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "rejected_replacement" {
				f.rejectReviews = 2
			}
			if scenario == "non_durable_rejected_replacement" {
				// Every attempted replacement would fail editorial review. Drain
				// between Plays so a transient shared job cannot hide repurchases.
				f.rejectReviews = 100
			}
			runtime := &fixtureWorkflows{connected: true}
			if scenario != "non_durable" && scenario != "non_durable_rejected_replacement" {
				s.Workflows = runtime
			}
			path := "/v1/listeners/alice/stations/ai-tech"
			read := func() editorial.ListeningSelection {
				return readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes())
			}
			switch scenario {
			case "new_development":
				sources, _ := stationCatalog(t, s)
				report := story.Sources[0]
				report.Excerpt = "The fictional university now retracts the original study and reports a different evaluation with changed results."
				report.PublishedAt = now
				importStationReports(t, s, sources[0], []domain.Article{report})
			case "source_deselected":
				channel.SourceIDs = []string{}
				channel, err = s.Store.SaveChannel(ctx, channel, channel.SettingsVersion)
				if err != nil {
					t.Fatal(err)
				}
				s.Producer.SetChannel(channel)
			case "heard":
				if _, err = s.Store.CompletePublication(ctx, "alice", "alice", false, domain.ExactCompletion{CompletionID: "old-policy-completed", StationID: channel.ID, PublicationID: coverage.PublicationID, SegmentID: old.ID, Coverage: coverage.Coverage}, now); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "no_recording" || scenario == "new_development" || scenario == "source_deselected" || scenario == "heard" {
				selection := read()
				if selection.State == "ready" || selection.Selected != nil && selection.Selected.AudioReady {
					t.Fatal("fallback invented readiness or bypassed eligibility", scenario, selection)
				}
				if (scenario == "source_deselected" || scenario == "heard") && selection.Selected != nil {
					t.Fatal("ineligible old coverage survived fallback", scenario, selection.Selected)
				}
				return
			}
			for i := 0; i < 3; i++ {
				selection := read()
				if selection.State != "ready" || selection.Selected == nil || !selection.Selected.AudioReady || !selection.Selected.ScriptReady || selection.Selected.SegmentID != old.ID || selection.PreparationDepth != 2 {
					t.Fatalf("rollout removed a playable cached station: %+v", selection)
				}
			}
			pending, _ := s.Store.ListPendingWorkflows(ctx, "station_preparation", 20)
			if len(pending) != 0 || len(runtime.starts) != 0 || f.dialogue.Load() != 0 || f.review.Load() != 0 || f.speech.Load() != 1 {
				t.Fatal("selection started rollout work", pending)
			}
			prepared := finitePreparedResult(t, request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": coverage.CoverageID}, 200))
			if prepared.Segment.ID != old.ID || prepared.Audio == nil || prepared.Audio.Key != assetKey {
				t.Fatal("Play did not retain exact cached audio", prepared)
			}
			if scenario == "stopped" || scenario == "budget_exhausted" || scenario == "legacy_queue_stopped" {
				pending, _ = s.Store.ListPendingWorkflows(ctx, "station_preparation", 20)
				if len(pending) != 0 || len(runtime.starts) != 0 || f.dialogue.Load() != 0 || f.review.Load() != 0 || f.speech.Load() != 1 {
					t.Fatal("blocked fallback spent or queued replacement work", pending)
				}
				return
			}
			if scenario == "non_durable" || scenario == "non_durable_rejected_replacement" {
				waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				for i := 0; i < 3; i++ {
					if err := s.Audio.Wait(waitCtx); err != nil {
						t.Fatal("cached Play started a stuck replacement", err)
					}
					prepared = finitePreparedResult(t, request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": coverage.CoverageID}, 200))
				}
				if err := s.Audio.Wait(waitCtx); err != nil {
					t.Fatal(err)
				}
				pending, err = s.Store.ListPendingWorkflows(ctx, "station_preparation", 20)
				if err != nil || len(pending) != 0 || f.dialogue.Load() != 0 || f.review.Load() != 0 || f.speech.Load() != 1 {
					t.Fatalf("cached Play without Temporal purchased replacement work: writer=%d review=%d speech=%d pending=%d error=%v", f.dialogue.Load(), f.review.Load(), f.speech.Load(), len(pending), err)
				}
				if prepared.Segment.ID != old.ID || prepared.Audio == nil || prepared.Audio.Key != assetKey {
					t.Fatal("repeated Play changed the retained cached recording", prepared)
				}
				return
			}
			pending, err = s.Store.ListPendingWorkflows(ctx, "station_preparation", 20)
			if err != nil || len(pending) != 1 {
				t.Fatal("explicit Play did not request one replacement", pending, err)
			}
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			checkedPublication := false
			s.RegisterWorkflows(recoveryWorkflowRegistry{TestWorkflowEnvironment: env, afterPrepare: func(result workflows.StepResult) {
				if result.State == "published" {
					checkedPublication = true
					selection := read()
					if selection.State != "ready" || selection.Selected == nil || selection.Selected.SegmentID != old.ID || !selection.Selected.AudioReady {
						t.Fatal("replacement script hid cached audio before speech finished", selection)
					}
				}
			}})
			env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: pending[0].ID, Deadline: pending[0].Deadline})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if scenario == "late_legacy_publication" {
				late := show
				late.ID, late.CreatedAt = "late-old-policy-publication", now.Add(time.Minute)
				if err := s.Store.PublishPrepared(ctx, late, nil, channel.SettingsVersion, "alice", false); err != nil {
					t.Fatal(err)
				}
			}
			selection := read()
			if selection.State != "ready" || selection.Selected == nil || !selection.Selected.AudioReady || selection.Selected.CoverageID != coverage.CoverageID || !selection.Selected.FirstEligibleAt.Equal(coverage.FirstEligibleAt) {
				t.Fatal("replacement changed eligibility, age or readiness", selection)
			}
			if scenario == "rejected_replacement" {
				if selection.Selected.SegmentID != old.ID || f.speech.Load() != 1 {
					t.Fatal("rejected replacement removed fallback", selection)
				}
			} else if !checkedPublication || selection.Selected.SegmentID == old.ID || f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 2 {
				t.Fatal("ready replacement was not adopted exactly once", selection, f.dialogue.Load(), f.review.Load(), f.speech.Load())
			}
			oldAfter, _ := s.Store.Segment(ctx, old.ID)
			if domain.JSONHash(oldAfter) != domain.JSONHash(old) {
				t.Fatal("rollout mutated historical script")
			}
			request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": coverage.CoverageID}, http.StatusOK)
		})
	}
}

func TestScriptPolicyDurableIdentityChangesForSeededNilCuration(t *testing.T) {
	for _, status := range []string{"ready", "rejected"} {
		t.Run(status, func(t *testing.T) {
			ctx := context.Background()
			s, h := setup(t, testSpeech{})
			f, _, _ := finitePreparationFixture(t, s, 20)
			f.finishReview()
			f.finishSpeech()
			importFinitePreparationReport(t, s)
			s.Workflows = &fixtureWorkflows{}
			channel := s.Producer.SnapshotChannel()
			if channel.Curation != nil {
				t.Fatal("identity regression requires unchanged nil curation")
			}
			path := "/v1/listeners/alice/stations/ai-tech"
			selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
			stories, _ := s.Store.Stories(ctx)
			identity := domain.Hash("station-preparation-v1", channel.ID, selected.CoverageID, domain.JSONHash(channel), s.Producer.Text.Info().Fingerprint(), s.Audio.Speech.Info().Fingerprint())
			for _, role := range []domain.AIRole{domain.RoleWriter, domain.RoleReviewer, domain.RoleGrouping} {
				identity = domain.Hash(identity, s.Producer.RoleFingerprint(ctx, role))
			}
			legacyID := domain.Hash("station-workflow-v1", identity, "1")
			if stories[0].Version != 1 {
				t.Fatal("fixture report unexpectedly revised")
			}
			_, _, err := s.Store.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: legacyID, Kind: "station_preparation", StationID: channel.ID, ResourceID: selected.StoryID, SettingsVersion: channel.SettingsVersion, Input: json.RawMessage(`{}`), CreatedAt: time.Now().UTC(), Deadline: time.Now().UTC().Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			code := ""
			if status == "rejected" {
				code = "editorial_review_rejected"
			}
			if err = s.Store.SetWorkflowState(ctx, legacyID, status, "finished", code, nil, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			operation, err := s.StartBackgroundWorkflowForTest(ctx, channel.ID, "alice")
			if err != nil || operation.ID == legacyID || operation.Generation != 1 || operation.Status == status {
				t.Fatal("writing policy reused a completed or terminal old preparation identity", operation.ID, legacyID, operation.Status, err)
			}
			again, err := s.StartBackgroundWorkflowForTest(ctx, channel.ID, "alice")
			if err != nil || again.ID != operation.ID {
				t.Fatal("unchanged new policy did not join its operation", err)
			}
			operation, err = s.Store.PromoteWorkflow(ctx, operation.ID, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			if result := runStationWorkflow(t, s, operation); result.State != "ready" || result.Code != "" || f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
				t.Fatal("new policy did not complete fresh preparation", result)
			}
		})
	}
}
