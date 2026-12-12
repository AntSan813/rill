package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type agentFixture struct {
	db      *store.Store
	channel domain.Channel
	source  domain.AgentSource
	token   string
	at      time.Time
	path    string
}

func agentStationFixture(t *testing.T, requireAccount bool) agentFixture {
	t.Helper()
	f := agentFixture{path: filepath.Join(t.TempDir(), "agent.sqlite"), at: time.Now().UTC().Truncate(time.Second)}
	var err error
	f.db, err = store.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	if requireAccount {
		if err = f.db.CreateAccount(context.Background(), auth.Account{Principal: auth.Principal{AccountID: "agent-owner-account", ListenerID: "alice", Handle: "alice", Role: "listener"}, CreatedAt: f.at, Active: true, BaseTier: plans.Creator}); err != nil {
			t.Fatal(err)
		}
	}
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "agent-pilot", "alice", "private"
	channel.PublicationMode, channel.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	channel.SourceIDs, channel.TopicIDs = []string{}, []string{}
	f.channel, err = f.db.CreateChannel(context.Background(), channel)
	if err != nil {
		t.Fatal(err)
	}
	f.source, f.channel, err = f.db.SaveAgentSource(context.Background(), channel.ID, "alice", false, requireAccount, domain.AgentSourceRequest{Revision: 0, SettingsVersion: 1, ProjectID: "finalfm", Harness: "codex", Enabled: true}, f.at)
	if err != nil {
		t.Fatal(err)
	}
	f.source, f.token, err = f.db.RotateAgentCredential(context.Background(), channel.ID, "alice", false, f.source.Revision, false, f.at)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func privateAgentReport(at time.Time, event, development, summary string) domain.AgentReport {
	return domain.AgentReport{EventID: event, SourceEventID: "source-" + event, SessionID: "session-1", WorkItemID: "invitation", WorkItemTitle: "Invitation accounts", DevelopmentID: development, Material: true, EventTime: at, Actor: "Codex", Kind: "implementation_claim", Status: "agent_reported_complete", Summary: summary, Excerpt: "The agent supplied a selected implementation claim. Deployment is untested.", Evidence: []domain.AgentEvidence{{Kind: "agent_claim", Locator: "session:session-1/event:" + event + "/record:5"}}}
}

func ingestAgent(t *testing.T, f agentFixture, request string, reports ...domain.AgentReport) domain.AgentBatchReceipt {
	t.Helper()
	batch := domain.AgentBatch{RequestID: request, ProjectID: "finalfm", Harness: "codex", CollectedAt: f.at, Reports: append([]domain.AgentReport{}, reports...)}
	body, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := f.db.IngestAgentBatch(context.Background(), f.channel.ID, f.token, batch, domain.SHA256(body), f.at)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestAgentFirstEvidencePromotionCurrentEqualityAndReversals(t *testing.T) {
	f := agentStationFixture(t, false)
	ctx := context.Background()
	r := privateAgentReport(f.at, "evidence", "planned", "The invitation flow is implemented.")
	r.Material = false
	first := ingestAgent(t, f, "first-evidence", r)
	stories, _ := f.db.Stories(ctx)
	if first.Events[0].Status != "evidence_only" || len(stories) != 0 || first.Events[0].Development != 0 {
		t.Fatal("nonmaterial input manufactured initial coverage", first, stories)
	}
	r.EventID, r.SourceEventID, r.Material = "accepted", "source-accepted", true
	accepted := ingestAgent(t, f, "accepted-material", r)
	if accepted.Events[0].Development != 1 || accepted.Events[0].Status != "accepted" {
		t.Fatal("first nonmaterial declaration consumed material identity", accepted)
	}
	before, _ := f.db.Story(ctx, accepted.Events[0].StoryID)
	baseline, _ := f.db.PipelineRevision(ctx)
	r.EventID, r.SourceEventID, r.DevelopmentID, r.EventTime = "repeated", "source-repeated", "different-label", f.at.Add(time.Minute)
	r.Summary = "  THE invitation flow   is implemented. "
	f.at = f.at.Add(time.Minute)
	repeated := ingestAgent(t, f, "repeated-material", r)
	after, _ := f.db.Story(ctx, before.ID)
	revision, _ := f.db.PipelineRevision(ctx)
	if repeated.Events[0].Status != "evidence_only" || before.Version != after.Version || before.Development() != after.Development() || !before.LatestPublishedAt.Equal(after.LatestPublishedAt) || baseline != revision {
		t.Fatal("duplicate substantive state refreshed story or pipeline", repeated, before, after)
	}
	r.EventID, r.SourceEventID, r.DevelopmentID, r.Summary, r.Status = "blocker", "source-blocker", "failure", "The invitation recovery path is blocked.", "blocked"
	r.Kind = "blocker"
	blocked := ingestAgent(t, f, "material-blocker", r)
	if blocked.Events[0].Development != 2 {
		t.Fatal("new blocker did not advance development", blocked)
	}
	r = privateAgentReport(f.at, "reversal", "restored", before.Summary)
	reverted := ingestAgent(t, f, "material-reversal", r)
	if reverted.Events[0].Development != 3 {
		t.Fatal("intentional reversal incorrectly treated as forever duplicate", reverted)
	}
	r.EventID, r.SourceEventID, r.DevelopmentID, r.Summary = "old-label", "source-old-label", "failure", "A differently phrased replay of the earlier blocker."
	replayed := ingestAgent(t, f, "old-development-replay", r)
	final, _ := f.db.Story(ctx, before.ID)
	if replayed.Events[0].Status != "evidence_only" || final.Development() != 3 || final.Summary != before.Summary {
		t.Fatal("old development label regressed current state", replayed, final)
	}
}

func TestAgentReceiptsAtomicConflictsAndSourceGapPersistence(t *testing.T) {
	f := agentStationFixture(t, false)
	ctx := context.Background()
	r := privateAgentReport(f.at, "event-1", "dev-1", "The agent reports invitation implementation.")
	batch := domain.AgentBatch{RequestID: "batch-1", ProjectID: "finalfm", Harness: "codex", CollectedAt: f.at, Reports: []domain.AgentReport{r}}
	raw, _ := json.Marshal(batch)
	first, err := f.db.IngestAgentBatch(ctx, f.channel.ID, f.token, batch, domain.SHA256(raw), f.at)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := f.db.IngestAgentBatch(ctx, f.channel.ID, f.token, batch, domain.SHA256(raw), f.at.Add(3*time.Hour))
	if err != nil || domain.JSONHash(retry) != domain.JSONHash(first) {
		t.Fatal("exact batch retry changed receipt", retry, err)
	}
	source, _ := f.db.AgentSource(ctx, f.channel.ID, "alice", false)
	if !source.LastReceivedAt.Equal(f.at) || source.Health(f.at.Add(3*time.Hour)) != "collection_gap" {
		t.Fatal("receipt retry erased offline gap", source)
	}
	if _, err = f.db.IngestAgentBatch(ctx, f.channel.ID, f.token, batch, "different-body", f.at); !errors.Is(err, store.ErrAgentRequestChanged) {
		t.Fatal("changed exact batch accepted", err)
	}
	bad := r
	bad.Excerpt = "Changed immutable evidence."
	newEvent := privateAgentReport(f.at, "event-2", "dev-2", "A separate material claim.")
	batch.RequestID, batch.Reports = "atomic-conflict", []domain.AgentReport{newEvent, bad}
	raw, _ = json.Marshal(batch)
	if _, err = f.db.IngestAgentBatch(ctx, f.channel.ID, f.token, batch, domain.SHA256(raw), f.at); !errors.Is(err, store.ErrAgentEventChanged) {
		t.Fatal("event provenance changed without conflict", err)
	}
	if _, err = f.db.AgentReport(ctx, f.channel.ID, newEvent.EventID, "alice", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("partial batch escaped rollback", err)
	}
	batch.RequestID, batch.Reports, batch.CollectedAt = "old-scan-heartbeat", []domain.AgentReport{}, f.at
	raw, _ = json.Marshal(batch)
	if _, err = f.db.IngestAgentBatch(ctx, f.channel.ID, f.token, batch, domain.SHA256(raw), f.at.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	source, _ = f.db.AgentSource(ctx, f.channel.ID, "alice", false)
	if source.Health(f.at.Add(3*time.Hour)) != "collection_gap" {
		t.Fatal("new request carrying old scan hid gap", source)
	}
	if err = f.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	read, err := reopened.AgentReport(ctx, f.channel.ID, r.EventID, "alice", false)
	if err != nil || read.PayloadHash != first.Events[0].PayloadHash {
		t.Fatal("event identity lost on restart", read, err)
	}
}

func TestAgentPrivateIdentityCredentialRevocationAndPublicationReuse(t *testing.T) {
	f := agentStationFixture(t, false)
	ctx := context.Background()
	ingestAgent(t, f, "private-material", privateAgentReport(f.at, "private-event", "private-dev", "The agent reports the account flow implemented."))
	all, _ := f.db.Stories(ctx)
	foreign := f.channel
	foreign.ID = "another-station"
	if _, err := f.db.CreateChannel(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if values, err := f.db.ScopeStories(ctx, foreign, all); err != nil || len(values) != 0 {
		t.Fatal("same-owner other station admitted private work", values, err)
	}
	shared := f.channel
	shared.Visibility = "community"
	if _, err := f.db.SaveChannel(ctx, shared, shared.SettingsVersion); !errors.Is(err, store.ErrAgentPrivate) {
		t.Fatal("private station was widened", err)
	}
	p := &editorial.Producer{Store: f.db, Channel: f.channel, Text: providers.Preview{}, Memory: editorial.LocalMemory{Reader: f.db}, Now: func() time.Time { return f.at }}
	pool, err := p.ListeningPool(ctx, "alice", false, f.at)
	if err != nil || len(pool) != 1 {
		t.Fatal(pool, err)
	}
	prepared, err := p.PrepareListening(ctx, pool[0].CoverageID, "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	regular := domain.Article{URL: "https://fixture.example/regular-story", Publisher: "Fictional source", Title: "Unrelated catalog report", Excerpt: "Unrelated public fixture.", PublishedAt: f.at}
	if _, err = f.db.Import(ctx, []domain.Article{regular}, f.at); err != nil {
		t.Fatal(err)
	}
	all, _ = f.db.Stories(ctx)
	regularID := ""
	for _, story := range all {
		if domain.SharedReporting(story) {
			regularID = story.ID
		}
	}
	falseManifest := domain.Show{ID: "mismatched-private-manifest", ChannelID: foreign.ID, CreatedAt: f.at, Items: []domain.ShowItem{{StoryID: regularID, SegmentID: prepared.Segment.ID}}}
	if err = f.db.Publish(ctx, falseManifest, nil); !errors.Is(err, store.ErrAgentPrivate) {
		t.Fatal("optional manifest story ID concealed private pinned segment", err)
	}
	f.source, _, err = f.db.RotateAgentCredential(ctx, f.channel.ID, "alice", false, f.source.Revision, true, f.at)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.AgentProductionCheck(ctx, f.channel.ID, f.at); err == nil {
		t.Fatal("revoked source allowed missing production")
	}
	pool, err = p.ListeningPool(ctx, "alice", false, f.at)
	if err != nil || len(pool) != 1 || !pool[0].ScriptReady || pool[0].PublicationID != prepared.Candidate.PublicationID {
		t.Fatal("private cached read pool vanished after revoke", pool, err)
	}
	read, err := p.PrepareListening(ctx, pool[0].CoverageID, "alice", false)
	if err != nil || read.Segment.ID != prepared.Segment.ID {
		t.Fatal("cached exact preparation failed after revoke", read, err)
	}
	if _, err = f.db.IngestAgentBatch(ctx, f.channel.ID, f.token, domain.AgentBatch{RequestID: "revoked", ProjectID: "finalfm", Harness: "codex", CollectedAt: f.at, Reports: []domain.AgentReport{}}, "hash", f.at); !errors.Is(err, store.ErrAgentCredential) {
		t.Fatal("revoked token ingested", err)
	}
	if _, err = f.db.AgentReport(ctx, f.channel.ID, "private-event", "bob", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("private report read by foreign owner", err)
	}
}

func TestAgentOwnerCapabilityGatesReceiptsAndNewPublication(t *testing.T) {
	f := agentStationFixture(t, true)
	ctx := context.Background()
	accepted := ingestAgent(t, f, "owned-batch", privateAgentReport(f.at, "owned-event", "owned-dev", "The agent reports one owned development."))
	p := &editorial.Producer{Store: f.db, Channel: f.channel, Text: providers.Preview{}, Memory: editorial.LocalMemory{Reader: f.db}, Now: func() time.Time { return f.at }}
	account, err := f.db.Account(ctx, "agent-owner-account")
	if err != nil {
		t.Fatal(err)
	}
	account.Active = false
	if err = f.db.RevokeAccount(ctx, account.AccountID, f.at); err != nil {
		t.Fatal(err)
	}
	batch := domain.AgentBatch{RequestID: "owned-batch", ProjectID: "finalfm", Harness: "codex", CollectedAt: f.at, Reports: []domain.AgentReport{privateAgentReport(f.at, "owned-event", "owned-dev", "The agent reports one owned development.")}}
	if _, err = f.db.IngestAgentBatch(ctx, f.channel.ID, f.token, batch, accepted.RequestPayloadHash, f.at); err == nil {
		t.Fatal("suspended owner received machine retry")
	}
	if _, err = f.db.IngestAgentBatch(ctx, f.channel.ID, "wrong-token", batch, accepted.RequestPayloadHash, f.at); !errors.Is(err, store.ErrAgentCredential) {
		t.Fatal("wrong token disclosed owner capability", err)
	}
	pool, err := p.ListeningPool(ctx, "alice", false, f.at)
	if err != nil || len(pool) != 1 {
		t.Fatal("read scoping depended on payer capability", pool, err)
	}
	if _, err = p.PrepareListening(ctx, pool[0].CoverageID, "alice", false); err == nil {
		t.Fatal("suspended owner wrote new preview script")
	}
	show := domain.Show{ID: "unsafe-owned-show", ChannelID: f.channel.ID, CreatedAt: f.at, Items: []domain.ShowItem{{SegmentID: "unsafe-owned-segment", StoryID: accepted.Events[0].StoryID}}}
	segment := domain.Segment{ID: "unsafe-owned-segment", StoryID: accepted.Events[0].StoryID, StoryVersion: 1, CacheKey: "unsafe-owned-cache"}
	if err = f.db.Publish(ctx, show, []domain.Segment{segment}); err == nil {
		t.Fatal("suspended owner passed atomic worker publication")
	}
	if _, err = f.db.Segment(ctx, segment.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("blocked publication persisted partial segment", err)
	}
	if blocked, ok := usage.Blocked(f.db.AgentProductionCheck(ctx, f.channel.ID, f.at)); !ok || blocked.Code != "payer_unavailable" {
		t.Fatal("account block lacks safe type")
	}
}

func TestAgentPublicationUsesCommitClockAfterOwnerGrantExpires(t *testing.T) {
	f := agentStationFixture(t, false)
	ctx := context.Background()
	started := time.Now().UTC().Add(-3 * time.Minute)
	owner := auth.Account{Principal: auth.Principal{AccountID: "expiring-agent-owner", ListenerID: "alice", Handle: "expiring-agent", Role: "listener"}, CreatedAt: started, Active: true, BaseTier: plans.Free}
	admin := auth.Account{Principal: auth.Principal{AccountID: "grant-operator", ListenerID: "grant-operator", Handle: "grant-operator", Role: "admin"}, CreatedAt: started, Active: true, BaseTier: plans.Studio}
	for _, account := range []auth.Account{owner, admin} {
		if err := f.db.CreateAccount(ctx, account); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.ChangeAccountGrant(ctx, admin.AccountID, owner.AccountID, "assign", 0, plans.Creator, time.Minute, "short-agent-grant", started); err != nil {
		t.Fatal(err)
	}
	var err error
	f.source, f.channel, err = f.db.SaveAgentSource(ctx, f.channel.ID, "alice", false, true, domain.AgentSourceRequest{Revision: f.source.Revision, SettingsVersion: f.channel.SettingsVersion, ProjectID: "finalfm", Harness: "codex", Enabled: true}, started)
	if err != nil {
		t.Fatal(err)
	}
	f.at = started
	receipt := ingestAgent(t, f, "grant-was-active", privateAgentReport(started, "grant-event", "grant-development", "The agent reports a grant-time development."))
	p := &editorial.Producer{Store: f.db, Channel: f.channel, Text: providers.Preview{}, Memory: nil, Now: func() time.Time { return started }}
	pool, err := p.ListeningPool(ctx, "alice", false, started)
	if err != nil || len(pool) != 1 {
		t.Fatal(pool, err)
	}
	// The captured job clock admits its preview work, but the transaction must
	// recheck the real current grant before making its new publication visible.
	if _, err = p.PrepareListening(ctx, pool[0].CoverageID, "alice", false); err == nil {
		t.Fatal("captured pre-expiry clock authorized a post-expiry publication")
	}
	segments, err := f.db.StorySegments(ctx, receipt.Events[0].StoryID)
	if err != nil || len(segments) != 0 {
		t.Fatal("expired grant persisted a partial transcript", segments, err)
	}
	if blocked, ok := usage.Blocked(f.db.AgentProductionCheck(ctx, f.channel.ID, time.Now().UTC())); !ok || blocked.Code != "plan_required" {
		t.Fatal("expired grant did not block new acquisition/production")
	}
}
