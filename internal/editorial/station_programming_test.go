package editorial_test

import (
	"context"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
)

func programmingPosition(value int) *int { return &value }

func TestProgrammingPreservesOwnerOrderWithinReadinessGroups(t *testing.T) {
	station := domain.DefaultChannel()
	station.PublicationMode = domain.PublicationManual
	policy := station.CurationSettings()
	policy.StoriesPerShow = 10
	station.Curation = &policy
	active := listeningCandidate(station.ID, "active", time.Hour, 100, true)
	arrival := listeningCandidate(station.ID, "arrival", 48*time.Hour, 1, false)
	breaking := listeningCandidate(station.ID, "known-breaking", time.Hour, 100, true)
	breaking.Breaking = true
	fresh := listeningCandidate(station.ID, "known-fresh", 2*time.Hour, 100, true)
	old := listeningCandidate(station.ID, "known-owner-first", 48*time.Hour, 1, true)
	ordinaryOld := listeningCandidate(station.ID, "known-default-first", 48*time.Hour, 100, true)
	// With arrival/freshness tiers removed, explicit owner order leads each
	// readiness group even when it differs from news age or the numerical score.
	old.ProgrammingPosition = programmingPosition(0)
	fresh.ProgrammingPosition = programmingPosition(1)
	breaking.ProgrammingPosition = programmingPosition(2)
	arrival.ProgrammingPosition = programmingPosition(3)
	options := editorial.ListeningOptions{ActivePublicationID: active.PublicationID, KnownCoverageIDs: []string{active.CoverageID, breaking.CoverageID, fresh.CoverageID, old.CoverageID, ordinaryOld.CoverageID}, BaselineComplete: boolPointer(true)}
	pool := []editorial.ListeningCandidate{active, ordinaryOld, old, fresh, breaking, arrival}
	pending := editorial.SelectListening(station, pool, options, now)
	if pending.Selected == nil || pending.Selected.CoverageID != old.CoverageID || len(pending.ProductionTargets) != 1 || pending.ProductionTargets[0].CoverageID != arrival.CoverageID || pending.IncomingCount == nil || *pending.IncomingCount != 1 {
		t.Fatal("pending arrival blocked a ready creator publication or lost its production priority", pending)
	}
	pool[len(pool)-1].ScriptReady, pool[len(pool)-1].AudioReady = true, true
	result := editorial.SelectListening(station, pool, options, now)
	// A newly ready arrival retains its incoming count, without an arrival tier
	// that could jump ahead of the owner's earlier programmed publications.
	if result.Selected == nil || result.Selected.CoverageID != old.CoverageID || result.IncomingCount == nil || *result.IncomingCount != 1 {
		t.Fatal("arrival displaced owner order or changed its count", result)
	}
	expected := []string{fresh.CoverageID, breaking.CoverageID, arrival.CoverageID, ordinaryOld.CoverageID}
	if len(result.Upcoming) != len(expected) {
		t.Fatal("owner order changed membership", result.Upcoming)
	}
	for i, id := range expected {
		if result.Upcoming[i].CoverageID != id {
			t.Fatal("owner order changed within the ready group", result.Upcoming)
		}
	}
	// Listener preparation cannot override a creator's running order.
	options.PreparedCoverageIDs = []string{ordinaryOld.CoverageID, old.CoverageID, fresh.CoverageID}
	if pinned := editorial.SelectListening(station, pool, options, now); domain.JSONHash(pinned) != domain.JSONHash(result) {
		t.Fatal("prepared listener order displaced creator programming", pinned, result)
	}
	options.PreparedCoverageIDs = nil
	// Without programming, the single score (including breaking points) orders
	// all ready stories; arrivals retain no independent precedence.
	for i := range pool {
		pool[i].ProgrammingPosition = nil
	}
	defaultResult := editorial.SelectListening(station, pool, options, now)
	if defaultResult.Selected.CoverageID != breaking.CoverageID || defaultResult.Upcoming[0].CoverageID != fresh.CoverageID || defaultResult.Upcoming[1].CoverageID != ordinaryOld.CoverageID || defaultResult.Upcoming[2].CoverageID != arrival.CoverageID || defaultResult.Upcoming[3].CoverageID != old.CoverageID {
		t.Fatal("programming changed the default ranking", defaultResult)
	}
	// Automatic stations ignore programming-only fields altogether.
	station.PublicationMode = domain.PublicationAutomatic
	for i := range pool {
		pool[i].ProgrammingExcluded = true
		pool[i].ProgrammingPosition = programmingPosition(len(pool) - i)
	}
	if automatic := editorial.SelectListening(station, pool, options, now); domain.JSONHash(automatic) != domain.JSONHash(defaultResult) {
		t.Fatal("manual overrides changed automatic selection", automatic, defaultResult)
	}
}

func TestProgrammingRemoveReaddDoesNotInventArrivalOrReplayCompletion(t *testing.T) {
	station := domain.DefaultChannel()
	station.PublicationMode = domain.PublicationManual
	removed := listeningCandidate(station.ID, "removed", time.Hour, 100, true)
	other := listeningCandidate(station.ID, "other", time.Hour, 1, true)
	removed.ProgrammingExcluded = true
	// The removed publication has not previously been present in this baseline.
	options := editorial.ListeningOptions{KnownCoverageIDs: []string{other.CoverageID}, BaselineComplete: boolPointer(true)}
	first := editorial.SelectListening(station, []editorial.ListeningCandidate{removed, other}, options, now)
	if first.Selected == nil || first.Selected.CoverageID != other.CoverageID || first.IncomingCount == nil || *first.IncomingCount != 0 || len(first.KnownCoverage) != 2 {
		t.Fatal("removed publication was selected/counted or absent from baseline", first)
	}
	removed.ProgrammingExcluded = false
	removed.ProgrammingPosition = programmingPosition(0)
	options.KnownCoverageIDs = first.KnownCoverage
	readded := editorial.SelectListening(station, []editorial.ListeningCandidate{removed, other}, options, now)
	if readded.Selected == nil || readded.Selected.CoverageID != removed.CoverageID || readded.IncomingCount == nil || *readded.IncomingCount != 0 {
		t.Fatal("re-enqueue manufactured arrival/freshness", readded)
	}
	options.Heard = map[string]bool{removed.CoverageID: true}
	options.CompletedCoverageIDs = []string{other.CoverageID}
	removed.PublicationID = domain.Hash("style-replacement", removed.PublicationID)
	if completed := editorial.SelectListening(station, []editorial.ListeningCandidate{removed, other}, options, now); completed.Selected != nil || completed.State != "caught_up" || len(completed.Upcoming) != 0 {
		t.Fatal("explicit membership replayed completed equivalent coverage", completed)
	}
	options.Heard = nil
	options.CompletedCoverageIDs = nil
	options.PassedCoverageIDs = []string{removed.CoverageID, other.CoverageID}
	if passed := editorial.SelectListening(station, []editorial.ListeningCandidate{removed, other}, options, now); passed.Selected != nil || passed.State != "passed_for_now" {
		t.Fatal("owner programming bypassed run-local skips", passed)
	}
}

func TestProgrammingRemovalKeepsActivePublicationPreparationAndExactCompletion(t *testing.T) {
	ctx := context.Background()
	db, producer := setup(t)
	station := domain.DefaultChannel()
	station.ID, station.OwnerID, station.Visibility = "finite-programming", "alice", "private"
	station.PublicationMode, station.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	station.SourceIDs, station.TopicIDs = []string{}, []string{}
	station, err := db.CreateChannel(ctx, station)
	if err != nil {
		t.Fatal(err)
	}
	producer.SetChannel(station)
	producer.Text, producer.Memory = nil, nil // Manual reads/controls must not need providers.
	publish := func(id string) store.CreatorPublishResult {
		t.Helper()
		content := domain.CreatorContent{Title: id + " owner explanation", Context: "The owner's authored context.", Turns: []domain.Turn{
			{HostID: "mara", Kind: "commentary", Text: "The owner wrote this discussion."},
			{HostID: "jules", Kind: "question", Text: "Which decision does it explain?"},
		}}
		draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: id, StationID: station.ID, Content: content}, "alice", false, now)
		if err != nil {
			t.Fatal(err)
		}
		pub, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, store.CreatorPublishRequest{RequestID: id + "-publish", Revision: 1, SettingsVersion: station.SettingsVersion, ChangeKind: "style"}, now)
		if err != nil {
			t.Fatal(err)
		}
		return pub
	}
	a, b := publish("active-a"), publish("next-b")
	aCoverage := a.Publication.Coverage()
	prepared, err := producer.PrepareListening(ctx, aCoverage.ID(), "alice", false)
	if err != nil || prepared.Candidate.PublicationID != a.Publication.ID || domain.JSONHash(prepared.Segment) != domain.JSONHash(a.Segment) {
		t.Fatal("active exact preparation", prepared, err)
	}
	program, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "remove-active", Action: "remove", PublicationID: a.Publication.ID}, now)
	if err != nil {
		t.Fatal(err)
	}
	program, err = db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "enqueue-next", ExpectedRevision: program.Revision, Action: "enqueue", PublicationID: b.Publication.ID}, now)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := producer.ListeningPool(ctx, "alice", false, now)
	if err != nil || len(pool) != 2 {
		t.Fatal("programming lost readable active history/baseline", pool, err)
	}
	options := editorial.ListeningOptions{ActivePublicationID: a.Publication.ID, ActiveCoverageID: aCoverage.ID()}
	next := editorial.SelectListening(station, pool, options, now)
	if next.Selected == nil || next.Selected.PublicationID != b.Publication.ID {
		t.Fatal("removed active was requeued or next was omitted", next)
	}
	// The active recording stays pinned; removing it never revokes an already
	// accepted exact cached preparation or its completion receipt.
	retained, err := producer.PrepareListening(ctx, aCoverage.ID(), "alice", false)
	if err != nil || retained.Candidate.PublicationID != prepared.Candidate.PublicationID || domain.JSONHash(retained.Segment) != domain.JSONHash(prepared.Segment) {
		t.Fatal("removal repinned/interrupted active transcript", retained, err)
	}
	completion, err := db.CompletePublication(ctx, "alice-listener", "alice", false, domain.ExactCompletion{CompletionID: "active-finished", StationID: station.ID, PublicationID: a.Publication.ID, SegmentID: a.Segment.ID, Coverage: aCoverage}, now)
	if err != nil || completion.PublicationID != a.Publication.ID || completion.Coverage != aCoverage {
		t.Fatal("removed active completion could not be recorded exactly", completion, err)
	}
	if _, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "requeue-completed", ExpectedRevision: program.Revision, Action: "enqueue", PublicationID: a.Publication.ID}, now); err != nil {
		t.Fatal(err)
	}
	pool, err = producer.ListeningPool(ctx, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	heard, err := db.HeardCoverage(ctx, "alice-listener", station.ID)
	if err != nil {
		t.Fatal(err)
	}
	if heardNext := editorial.SelectListening(station, pool, editorial.ListeningOptions{Heard: heard}, now); heardNext.Selected == nil || heardNext.Selected.PublicationID != b.Publication.ID {
		t.Fatal("re-enqueue bypassed durable completed coverage", heardNext)
	}
	facts, _ := db.CompletionFacts(ctx, "alice-listener")
	if len(facts) != 1 || facts[0].SegmentID != a.Segment.ID {
		t.Fatal("programming changed listener completion evidence", facts)
	}
}
