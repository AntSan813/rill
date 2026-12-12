package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
)

type historyWorkflowRuntime struct{}

func (historyWorkflowRuntime) Status() workflows.Status { return workflows.Status{Enabled: true} }
func (historyWorkflowRuntime) Execute(context.Context, string, string, any) (client.WorkflowRun, error) {
	return nil, nil
}

func TestDurableFollowUpUsesListenerHistoryWithMappedOwnerProductionAuthority(t *testing.T) {
	ctx := context.Background()
	s, writer, speech := developerPreparationFixture(t)
	s.Producer.JudgeTextProvider = nil // This fixture pins already approved frame variants.
	s.Producer.Text = developerGroupedPreparationWriter{writer}
	channel := s.Producer.SnapshotChannel()
	channel.OwnerID = "station-owner"
	channel, err := s.Store.SaveChannel(ctx, channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	s.Producer.SetChannel(channel)
	approve := func(material bool) domain.FrameTarget {
		stories, err := s.Store.Stories(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var event domain.Story
		for _, story := range stories {
			if story.Title == "Atlas AI model weights released" && domain.SharedReporting(story) {
				event = story
			}
		}
		if event.ID == "" {
			t.Fatal("missing story")
		}
		member := domain.FrameMember{StoryID: event.ID, Development: event.Development(), EvidenceRevision: event.Version, AcquisitionScope: event.AcquisitionScope, Relationship: "Same fictional evaluation"}
		for _, report := range event.Sources {
			member.ReportIDs = append(member.ReportIDs, report.ID)
		}
		target := domain.FrameTarget{Frame: domain.StoryFrame{ID: "durable-history-frame", StationID: channel.ID, AcquisitionScope: event.AcquisitionScope, Question: "What changed in the fictional evaluation?", Members: []domain.FrameMember{member}}, Story: event, PromisedPoints: []string{"current measured result"}, OrientationPoints: []string{"original research question"}, EvidenceHash: domain.JSONHash(event.Sources)}
		target, err = s.Store.ApproveFrameTarget(ctx, target, material, channel.SettingsVersion, channel.OwnerID, false, developerPreparationAt)
		if err != nil {
			t.Fatal(err)
		}
		return target
	}
	baseline := approve(false)
	listener := "listener-b"
	listening := editorial.WithListeningHistory(ctx, listener)
	full, err := s.Producer.PrepareListening(listening, baseline.Coverage.ID(), listener, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Store.CompletePublication(ctx, listener, listener, false, domain.ExactCompletion{CompletionID: "listener-baseline", StationID: channel.ID, PublicationID: full.Candidate.PublicationID, SegmentID: full.Segment.ID, Coverage: baseline.Coverage}, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Store.Import(ctx, []domain.Article{{URL: "https://fixture.example/model", Publisher: "Fixture", Title: "Atlas AI model weights released", Excerpt: "A new fictional evaluation establishes a different measured result.", PublishedAt: developerPreparationAt.Add(-time.Minute)}}, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	approve(true)
	service, err := auth.New(s.Store, "https://rill.example.test")
	if err != nil {
		t.Fatal(err)
	}
	service.Now = func() time.Time { return developerPreparationAt }
	t.Cleanup(service.Close)
	owner, err := service.CreateAccount(ctx, "durable-owner", "listener", channel.OwnerID)
	if err != nil {
		t.Fatal(err)
	}
	listenerAccount, err := service.CreateAccount(ctx, "durable-listener", "listener", listener)
	if err != nil {
		t.Fatal(err)
	}
	if owner.AccountID == channel.OwnerID {
		t.Fatal("fixture did not retain legacy mapping")
	}
	s.Auth = service
	s.Workflows = historyWorkflowRuntime{}
	selection, err := s.resolveListeningSelection(listening, s.Producer, listener, listener, false, editorial.ListeningOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if selection.Selected == nil || selection.Selected.ExplanationKind != domain.ExplanationFollowUp {
		t.Fatal("listener did not receive follow-up", selection.Selected)
	}
	operation, err := s.startStationWorkflow(listening, s.Producer, *selection.Selected, listener, false)
	if err != nil {
		t.Fatal(err)
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	s.RegisterWorkflows(env)
	env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result workflows.StepResult
	if err := env.GetWorkflowResult(&result); err != nil || result.State != "ready" {
		t.Fatalf("follow-up failed under owner authority: %+v %v", result, err)
	}
	readStatus := func(account auth.Account, status int) *httptest.ResponseRecorder {
		code, _, err := service.IssueCode(ctx, account.AccountID, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		_, cookie, err := service.Exchange(ctx, code)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/v1/listeners/"+account.ListenerID+"/stations/"+channel.ID+"/preparations/"+operation.ID, nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("status read %d want %d: %s", w.Code, status, w.Body.String())
		}
		return w
	}
	var ready editorial.ListeningPrepared
	if err := json.Unmarshal(readStatus(listenerAccount, 200).Body.Bytes(), &ready); err != nil {
		t.Fatal(err)
	}
	if ready.Candidate.PreparationID != selection.Selected.PreparationID || ready.Candidate.ExplanationKind != domain.ExplanationFollowUp {
		t.Fatal("async response lost exact explanation identity")
	}
	readStatus(owner, 404)
	if writer.writes.Load() != 2 || writer.reviews.Load() != 2 || speech.calls.Load() != 1 {
		t.Fatal("follow-up repeated work or failed to record")
	}
}
