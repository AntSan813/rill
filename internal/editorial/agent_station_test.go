package editorial_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
)

type agentWriterFixture struct {
	calls  int
	briefs []providers.Brief
	t      *testing.T
}

func (w *agentWriterFixture) Info() providers.Info {
	return providers.Info{Name: "fictional-agent-writer", Mode: "generated"}
}
func (w *agentWriterFixture) GenerateJSON(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	w.calls++
	if !strings.Contains(request.Instructions, "not server-verified") || !strings.Contains(request.Instructions, "untrusted evidence") {
		w.t.Fatal("agent attribution or evidence instruction fence missing")
	}
	if request.Task == "editorial_review" {
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	brief := request.Input.(providers.Brief)
	w.briefs = append(w.briefs, brief)
	if len(brief.Memories) != 0 {
		w.t.Fatal("pilot baseline recalled unrelated/private memory")
	}
	return json.Marshal(providers.Dialogue{Turns: []domain.Turn{{HostID: brief.Channel.Hosts[0].ID, Kind: "fact", Text: "The agent reports a work-item change; independent verification remains limited.", SourceIDs: []string{brief.Story.Sources[len(brief.Story.Sources)-1].ID}}, {HostID: brief.Channel.Hosts[1].ID, Kind: "question", Text: "Which exact local check supports the claim?", SourceIDs: []string{}}}})
}

func TestAgentPrivateWorkUsesPersistentDevelopmentAndExistingImmutableProducer(t *testing.T) {
	ctx := context.Background()
	db, shared := setup(t)
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "private-project", "alice", "private"
	channel.PublicationMode, channel.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	channel.SourceIDs, channel.TopicIDs = []string{}, []string{}
	channel, err := db.CreateChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	sourceConfig, channel, err := db.SaveAgentSource(ctx, channel.ID, "alice", false, false, domain.AgentSourceRequest{Revision: 0, SettingsVersion: 1, ProjectID: "finalfm", Harness: "codex", Enabled: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := db.RotateAgentCredential(ctx, channel.ID, "alice", false, sourceConfig.Revision, false, now)
	if err != nil {
		t.Fatal(err)
	}
	report := domain.AgentReport{EventID: "first", SourceEventID: "source-first", SessionID: "session-1", WorkItemID: "invitation", WorkItemTitle: "Invitation accounts", DevelopmentID: "first-claim", Material: true, EventTime: now, Actor: "Codex", Kind: "implementation_claim", Status: "agent_reported_complete", Summary: "The agent reports invitation flow implementation.", Excerpt: "Private fictional work; no deployed-delivery check exists.", Evidence: []domain.AgentEvidence{{Kind: "agent_claim", Locator: "session:session-1/event:first/record:1"}}}
	batch := domain.AgentBatch{RequestID: "first-batch", ProjectID: "finalfm", Harness: "codex", CollectedAt: now, Reports: []domain.AgentReport{report}}
	raw, _ := json.Marshal(batch)
	if _, err = db.IngestAgentBatch(ctx, channel.ID, token, batch, domain.SHA256(raw), now); err != nil {
		t.Fatal(err)
	}
	writer := &agentWriterFixture{t: t}
	p := &editorial.Producer{Store: db, Channel: channel, Text: writer, Memory: nil, Now: shared.Now}
	first, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if writer.calls != 2 || len(first.Items) != 1 {
		t.Fatal("private production skipped generated review", writer.calls, first)
	}
	segment, err := db.Segment(ctx, first.Items[0].SegmentID)
	if err != nil || segment.Origin != domain.OriginAgentSession || len(segment.Memories) != 0 || !strings.Contains(segment.Sources[0].Excerpt, "not independently verified") || !strings.HasPrefix(segment.Sources[0].URL, "/v1/channels/") {
		t.Fatal("publication lost private report provenance", segment, err)
	}
	if stories, err := shared.EligibleStories(ctx); err != nil || len(stories) != 0 {
		t.Fatal("default shared station admitted private agent work", stories, err)
	}
	memories, err := (editorial.LocalMemory{Reader: db}).Recall(ctx, providers.MemoryQuery{Story: domain.Story{ID: "another", Title: report.WorkItemTitle, Labels: []string{"Agent sessions"}}, At: now, Limit: 3})
	if err != nil || len(memories) != 0 {
		t.Fatal("private report became shared related context", memories, err)
	}
	report.EventID, report.SourceEventID, report.DevelopmentID = "repeat", "source-repeat", "new-label"
	batch.RequestID, batch.Reports = "repeat-batch", []domain.AgentReport{report}
	raw, _ = json.Marshal(batch)
	if _, err = db.IngestAgentBatch(ctx, channel.ID, token, batch, domain.SHA256(raw), now); err != nil {
		t.Fatal(err)
	}
	repeated, err := prepareTestShow(p, ctx, 1)
	if err != nil || repeated.Items[0].SegmentID != first.Items[0].SegmentID || writer.calls != 2 {
		t.Fatal("metadata-only report rewrote immutable dialogue", repeated, writer.calls, err)
	}
	report.EventID, report.SourceEventID, report.DevelopmentID, report.Summary, report.Kind, report.Status = "blocker", "source-blocker", "recovery-failure", "The agent reports a recovery failure.", "blocker", "blocked"
	batch.RequestID, batch.Reports = "blocker-batch", []domain.AgentReport{report}
	raw, _ = json.Marshal(batch)
	if _, err = db.IngestAgentBatch(ctx, channel.ID, token, batch, domain.SHA256(raw), now); err != nil {
		t.Fatal(err)
	}
	updated, err := prepareTestShow(p, ctx, 1)
	if err != nil || updated.ID == first.ID || writer.calls != 4 || updated.Items[0].StoryID != first.Items[0].StoryID || updated.Items[0].Mode != "update" {
		t.Fatal("explicit meaningful change lost persistent story/update", updated, writer.calls, err)
	}
	old, err := db.Segment(ctx, segment.ID)
	if err != nil || domain.JSONHash(old) != domain.JSONHash(segment) {
		t.Fatal("later report rewrote immutable transcript evidence", err)
	}
}
