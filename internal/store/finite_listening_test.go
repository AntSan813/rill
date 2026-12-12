package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func completionStation(t *testing.T, db *store.Store, id string) domain.Channel {
	t.Helper()
	channel := domain.DefaultChannel()
	channel.ID = id
	channel, err := db.EnsureChannel(context.Background(), channel)
	if err != nil {
		t.Fatal(err)
	}
	return channel
}

func completionSegment(t *testing.T, db *store.Store, id string, created time.Time) domain.Segment {
	t.Helper()
	ctx := context.Background()
	if _, err := db.Import(ctx, []domain.Article{article("https://example.com/coverage-fact", "A fictional station coverage result")}, now); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return domain.Segment{ID: id, StoryID: stories[0].ID, StoryVersion: 1, DevelopmentVersion: 87, CacheKey: "cache-" + id, Sources: stories[0].Sources, CreatedAt: created, Title: stories[0].Title}
}

func publishCoverage(t *testing.T, db *store.Store, station string, segment domain.Segment, coverage *domain.StationCoverage, at time.Time, label string) domain.Show {
	t.Helper()
	show := domain.Show{ID: domain.Hash("fixture-show", station, label), ChannelID: station, CreatedAt: at, Items: []domain.ShowItem{{Position: 0, SegmentID: segment.ID, StoryID: segment.StoryID, Coverage: coverage}}}
	if err := db.Publish(context.Background(), show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	return show
}

func exactRequest(value domain.StationCoverage, id string) domain.ExactCompletion {
	return domain.ExactCompletion{CompletionID: id, StationID: value.StationID, PublicationID: value.PublicationID, SegmentID: value.SegmentID, Coverage: value.Coverage}
}

func TestExactCompletionReceiptConflictAndStationScopedCoverage(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	a, b := completionStation(t, db, "station-a"), completionStation(t, db, "station-b")
	segment := completionSegment(t, db, "exact-script", now.Add(-time.Minute))
	coverageA := domain.AutomaticCoverage(a.ID, segment.StoryID, "new", nil, now.Add(-time.Hour))
	coverageB := domain.AutomaticCoverage(b.ID, segment.StoryID, "new", nil, now.Add(-time.Hour))
	publishCoverage(t, db, a.ID, segment, &coverageA, now, "a")
	publishCoverage(t, db, b.ID, segment, &coverageB, now, "b")
	aMap, err := db.StationCoverage(ctx, a.ID, segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	first, err := db.CompletePublication(ctx, "alice", "alice", false, exactRequest(aMap, "occurrence-1"), now.Add(time.Minute))
	if err != nil || first.Coverage.Development != 1 || first.CoverageID != aMap.CoverageID || first.CoverageProvenance != domain.CoverageAutomatic {
		t.Fatalf("exact completion borrowed global development: %+v %v", first, err)
	}
	retry, err := db.CompletePublication(ctx, "alice", "alice", false, exactRequest(aMap, "occurrence-1"), now.Add(24*time.Hour))
	if err != nil || retry != first {
		t.Fatalf("retry changed original occurrence receipt: %+v %+v %v", first, retry, err)
	}
	bMap, _ := db.StationCoverage(ctx, b.ID, segment.ID)
	if _, err := db.CompletePublication(ctx, "alice", "alice", false, exactRequest(bMap, "occurrence-1"), now); !errors.Is(err, store.ErrCompletionChanged) {
		t.Fatalf("reused occurrence accepted another station: %v", err)
	}
	wrong := exactRequest(aMap, "occurrence-2")
	wrong.Coverage.Development = 87
	if _, err := db.CompletePublication(ctx, "alice", "alice", false, wrong, now); !errors.Is(err, store.ErrCompletionInvalid) {
		t.Fatalf("client-selected global coverage accepted: %v", err)
	}
	heardA, _ := db.HeardCoverage(ctx, "alice", a.ID)
	heardB, _ := db.HeardCoverage(ctx, "alice", b.ID)
	if !heardA[aMap.CoverageID] || len(heardA) != 1 || len(heardB) != 0 {
		t.Fatalf("exact station A completion suppressed B: %+v %+v", heardA, heardB)
	}
	facts, _ := db.CompletionFacts(ctx, "alice")
	history, _ := db.History(ctx, "alice")
	if len(facts) != 1 || len(history) != 1 || !history[0].CompletedAt.Equal(first.CompletedAt) {
		t.Fatal("retry/conflict manufactured another completion or moved history")
	}
}

func TestLegacySegmentOnlyCompletionsNeverAcquireStationSuppression(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		created  time.Time
		firstAt  time.Time
		secondAt *time.Time
	}{
		{"one-present", now.Add(-time.Hour), now.Add(-time.Minute), nil},
		{"later-only", now.Add(-time.Hour), now.Add(time.Minute), nil},
		{"missing-segment-time", time.Time{}, now.Add(-time.Minute), nil},
		{"missing-show-time", now.Add(-time.Hour), time.Time{}, nil},
		{"two-present", now.Add(-time.Hour), now.Add(-time.Minute), timePointer(now.Add(-time.Second))},
		{"second-later", now.Add(-time.Hour), now.Add(-time.Minute), timePointer(now.Add(time.Minute))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := database(t)
			completionStation(t, db, "station-a")
			completionStation(t, db, "station-b")
			segment := completionSegment(t, db, "legacy", tc.created)
			publishCoverage(t, db, "station-a", segment, nil, tc.firstAt, "first")
			if tc.secondAt != nil {
				publishCoverage(t, db, "station-b", segment, nil, *tc.secondAt, "second")
			}
			if err := db.MarkHeard(ctx, "legacy-listener", segment.ID, now); err != nil {
				t.Fatal(err)
			}
			heard, err := db.HeardCoverage(ctx, "legacy-listener", "station-a")
			if err != nil || len(heard) != 0 {
				t.Fatalf("legacy attribution guessed: %+v %v", heard, err)
			}
			other, err := db.HeardCoverage(ctx, "legacy-listener", "station-b")
			if err != nil || len(other) != 0 {
				t.Fatalf("later/ambiguous station received legacy suppression: %+v %v", other, err)
			}
			facts, _ := db.CompletionFacts(ctx, "legacy-listener")
			if len(facts) != 0 {
				t.Fatal("legacy read manufactured an exact occurrence/account fact")
			}
		})
	}
}

func TestLateBackdatedPublicationCannotRelabelUnknownLegacyCompletion(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	completionStation(t, db, "station-a")
	completionStation(t, db, "station-b")
	segment := completionSegment(t, db, "unknown-legacy", now.Add(-time.Hour))
	publishCoverage(t, db, "station-a", segment, nil, now.Add(-time.Minute), "initial-legacy")
	if err := db.MarkHeard(ctx, "alice", segment.ID, now); err != nil {
		t.Fatal(err)
	}
	// A later insertion can carry an earlier generation timestamp. It cannot
	// establish the publication that the old segment-only assertion meant.
	coverage := domain.AutomaticCoverage("station-b", segment.StoryID, "new", nil, now.Add(-time.Hour))
	publishCoverage(t, db, "station-b", segment, &coverage, now.Add(-30*time.Minute), "late-backdated")
	for _, station := range []string{"station-a", "station-b"} {
		heard, err := db.HeardCoverage(ctx, "alice", station)
		if err != nil || len(heard) != 0 {
			t.Fatalf("late association relabeled unknown legacy history: %+v %v", heard, err)
		}
	}
	history, _ := db.History(ctx, "alice")
	facts, _ := db.CompletionFacts(ctx, "alice")
	if len(history) != 1 || !history[0].CompletedAt.Equal(now) || len(facts) != 0 {
		t.Fatal("unknown history was rewritten or promoted to an exact fact")
	}
	mapped, err := db.StationCoverage(ctx, "station-b", segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompletePublication(ctx, "alice", "alice", false, exactRequest(mapped, "new-exact-occurrence"), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	heard, _ := db.HeardCoverage(ctx, "alice", "station-b")
	if len(heard) != 1 || !heard[mapped.CoverageID] {
		t.Fatal("new exact fact failed to establish its own station coverage")
	}
	history, _ = db.History(ctx, "alice")
	if !history[0].CompletedAt.Equal(now) {
		t.Fatal("new exact acceptance retroactively retimed an old legacy row")
	}
}

func timePointer(value time.Time) *time.Time { return &value }

func TestCoverageAssociationImmutableAndPreparedManifestDoesNotActivateQueue(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	channel := completionStation(t, db, "station-a")
	segment := completionSegment(t, db, "old-shared", now.Add(-time.Minute))
	coverage := domain.AutomaticCoverage(channel.ID, segment.StoryID, "new", nil, now.Add(-time.Hour))
	shared := publishCoverage(t, db, channel.ID, segment, &coverage, now, "shared")
	pendingBefore, err := db.NeedsPipelineEdition(ctx, channel.ID)
	if err != nil || !pendingBefore {
		t.Fatal("fixture should leave unrelated reporting pending", err)
	}
	preparedSegment := segment
	preparedSegment.ID, preparedSegment.CacheKey, preparedSegment.DevelopmentVersion = "new-style", "new-style-cache", 99
	styleCoverage := domain.AutomaticCoverage(channel.ID, segment.StoryID, "recap", &coverage, now)
	prepared := domain.Show{ID: "prepared-manifest", ChannelID: channel.ID, CreatedAt: now.Add(time.Minute), PipelineRevision: 9999, Items: []domain.ShowItem{{SegmentID: preparedSegment.ID, Coverage: &styleCoverage}}}
	if err := db.PublishPrepared(ctx, prepared, []domain.Segment{preparedSegment}, channel.SettingsVersion, "alice", false); err != nil {
		t.Fatal(err)
	}
	current, _ := db.LatestShow(ctx, channel.ID)
	if current.ID != shared.ID {
		t.Fatal("listener preparation replaced shared channel playout")
	}
	if pending, err := db.NeedsPipelineEdition(ctx, channel.ID); err != nil || !pending {
		t.Fatal("single-listener preparation acknowledged unrelated pipeline work", err)
	}
	rows, err := db.StationCoverageAssociations(ctx, channel.ID)
	if err != nil || len(rows) != 2 || rows[1].Coverage.Development != 1 || rows[1].GlobalDevelopment != 99 {
		t.Fatalf("style association advanced station heard lineage: %+v %v", rows, err)
	}
	styleCoverage.Coverage.Development = 2
	bad := prepared
	bad.ID = "conflicting-coverage-manifest"
	bad.Items[0].Coverage = &styleCoverage
	if err := db.PublishPrepared(ctx, bad, nil, channel.SettingsVersion, "alice", false); !errors.Is(err, store.ErrCompletionInvalid) {
		t.Fatalf("immutable coverage mapping was rewritten: %v", err)
	}
	if _, err := db.Show(ctx, bad.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("late coverage failure leaked partial manifest")
	}
	if err := db.PublishPrepared(ctx, prepared, nil, channel.SettingsVersion+1, "alice", false); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale settings association accepted: %v", err)
	}
	if got, _ := db.LatestShow(ctx, channel.ID); got.ID != shared.ID {
		t.Fatal(fmt.Sprintf("failed preparation changed shared queue: %+v", got))
	}
}

func TestExactCompletionPinsAuthenticatedTestProvenanceWithoutRelabelingRetry(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	channel := completionStation(t, db, "station-a")
	segment := completionSegment(t, db, "known-account-script", now.Add(-time.Minute))
	coverage := domain.AutomaticCoverage(channel.ID, segment.StoryID, "new", nil, now.Add(-time.Hour))
	publishCoverage(t, db, channel.ID, segment, &coverage, now, "provenance")
	mapped, _ := db.StationCoverage(ctx, channel.ID, segment.ID)
	accounts := &auth.Service{Repository: db, Now: func() time.Time { return now }}
	alice, err := accounts.CreateAccount(ctx, "exact-alice", "listener", "alice")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := accounts.CreateAccount(ctx, "exact-bob", "listener", "bob")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetAccountTestTraffic(ctx, alice.AccountID, true); err != nil {
		t.Fatal(err)
	}
	request := exactRequest(mapped, "test-occurrence")
	request.AuthenticatedAccountID = alice.AccountID
	first, err := db.CompletePublication(ctx, "alice", "alice", false, request, now)
	if err != nil || !first.TestTraffic || first.AuthenticatedAccountID != alice.AccountID {
		t.Fatalf("server provenance missing at acceptance: %+v %v", first, err)
	}
	if err := db.SetAccountTestTraffic(ctx, alice.AccountID, false); err != nil {
		t.Fatal(err)
	}
	retry, err := db.CompletePublication(ctx, "alice", "alice", false, request, now.Add(time.Hour))
	if err != nil || retry != first {
		t.Fatalf("later flag edits relabeled historical occurrence: %+v %v", retry, err)
	}
	request.CompletionID = "later-real-occurrence"
	later, err := db.CompletePublication(ctx, "alice", "alice", false, request, now.Add(time.Minute))
	if err != nil || later.TestTraffic {
		t.Fatalf("new fact did not use its own flag snapshot: %+v %v", later, err)
	}
	request.CompletionID, request.AuthenticatedAccountID = "wrong-account", bob.AccountID
	if _, err := db.CompletePublication(ctx, "alice", "alice", false, request, now); !errors.Is(err, store.ErrCompletionInvalid) {
		t.Fatal("another account was pinned to this listener", err)
	}
	facts, err := db.CompletionFacts(ctx, "alice")
	if err != nil || len(facts) != 2 || facts[0].TestTraffic || !facts[1].TestTraffic {
		t.Fatalf("persisted completion provenance was re-inferred: %+v %v", facts, err)
	}
}
