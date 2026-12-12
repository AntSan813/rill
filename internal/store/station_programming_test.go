package store_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func programmingPublication(t *testing.T, db *store.Store, station domain.Channel, id string) store.CreatorPublishResult {
	t.Helper()
	content := creatorContent()
	content.Title = id + " authored discussion"
	draft, err := db.CreateCreatorDraft(context.Background(), domain.CreatorDraft{ID: id, StationID: station.ID, Content: content}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	value, err := db.PublishCreatorDraft(context.Background(), station.ID, draft.ID, "alice", "alice-on-air", false, store.CreatorPublishRequest{RequestID: id + "-publish", Revision: draft.Revision, SettingsVersion: station.SettingsVersion, ChangeKind: "style"}, now)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestStationProgrammingRevisionReceiptsOwnershipAndHistory(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "programmed-station")
	other := creatorStationFixture(t, db, "other-programmed-station")
	a := programmingPublication(t, db, station, "program-a")
	b := programmingPublication(t, db, station, "program-b")
	foreign := programmingPublication(t, db, other, "foreign-program")
	initial, err := db.StationProgramming(ctx, station.ID, "alice", false)
	if err != nil || initial.Revision != 0 || len(initial.Entries) != 0 {
		t.Fatal("default programming changed automatic membership", initial, err)
	}
	if _, err := db.StationProgramming(ctx, station.ID, "bob", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("another account read owner programming", err)
	}
	enqueue := domain.StationProgrammingRequest{RequestID: "enqueue-a", Action: "enqueue", PublicationID: a.Publication.ID}
	first, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, enqueue, now)
	if err != nil || first.Revision != 1 || len(first.Entries) != 1 || !first.Entries[0].Included || first.Entries[0].Position != 0 {
		t.Fatal("enqueue", first, err)
	}
	aID := first.Entries[0].ID
	noOp, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "enqueue-a-again", ExpectedRevision: 1, Action: "enqueue", PublicationID: a.Publication.ID}, now.Add(time.Minute))
	if err != nil || noOp.Revision != 1 || len(noOp.Entries) != 1 {
		t.Fatal("fresh enqueue duplicated/reordered existing membership", noOp, err)
	}
	second, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "enqueue-b", ExpectedRevision: 1, Action: "enqueue", PublicationID: b.Publication.ID}, now)
	if err != nil || second.Revision != 2 || len(second.Entries) != 2 {
		t.Fatal("enqueue successor", second, err)
	}
	bID := second.Entries[1].ID
	reordered, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "order-b-a", ExpectedRevision: 2, Action: "reorder", EntryIDs: []string{bID, aID}}, now)
	if err != nil || reordered.Revision != 3 || reordered.Entries[0].ID != bID || reordered.Entries[1].ID != aID {
		t.Fatal("reorder changed entry identity/membership", reordered, err)
	}
	for _, ids := range [][]string{{aID}, {aID, aID}, {aID, domain.StationProgrammingEntryID(other.ID, foreign.Publication.ID)}} {
		if _, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "invalid-order", ExpectedRevision: 3, Action: "reorder", EntryIDs: ids}, now); !errors.Is(err, store.ErrStationProgrammingInvalid) {
			t.Fatal("partial/duplicate/foreign order accepted", ids, err)
		}
	}
	removed, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "remove-a", ExpectedRevision: 3, Action: "remove", PublicationID: a.Publication.ID}, now)
	if err != nil || removed.Revision != 4 || removed.Entries[0].ID != bID || removed.Entries[0].Position != 0 || removed.Entries[1].ID != aID || removed.Entries[1].Included || removed.Entries[1].Position != -1 {
		t.Fatal("removal did not preserve exact tombstone", removed, err)
	}
	retry, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, enqueue, now.Add(time.Hour))
	if err != nil || domain.JSONHash(retry) != domain.JSONHash(first) {
		t.Fatal("retry did not return its exact operation receipt", retry, err)
	}
	current, _ := db.StationProgramming(ctx, station.ID, "alice", false)
	if domain.JSONHash(current) != domain.JSONHash(removed) {
		t.Fatal("retry reverted later removal", current)
	}
	changed := enqueue
	changed.Action = "remove"
	if _, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, changed, now); !errors.Is(err, store.ErrStationProgrammingOperationChanged) {
		t.Fatal("request id accepted a changed operation", err)
	}
	readded, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "reenqueue-a", ExpectedRevision: 4, Action: "enqueue", PublicationID: a.Publication.ID}, now)
	if err != nil || readded.Revision != 5 || readded.Entries[1].ID != aID || !readded.Entries[1].Included || readded.Entries[1].Position != 1 {
		t.Fatal("re-enqueue lost stable entry identity", readded, err)
	}
	if _, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "stale-owner", ExpectedRevision: 4, Action: "remove", PublicationID: b.Publication.ID}, now); !errors.Is(err, store.ErrStationProgrammingChanged) {
		t.Fatal("stale owner revision accepted", err)
	}
	for _, actor := range []string{"alice", "bob"} {
		if _, err := db.ApplyStationProgramming(ctx, station.ID, actor, false, domain.StationProgrammingRequest{RequestID: "foreign-" + actor, ExpectedRevision: 5, Action: "enqueue", PublicationID: foreign.Publication.ID}, now); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("cross-station/account enqueue accepted", actor, err)
		}
	}
	pub, err := db.Publication(ctx, station.ID, a.Publication.ID)
	if err != nil || domain.JSONHash(pub) != domain.JSONHash(a.Publication) {
		t.Fatal("programming changed publication, age or availability", pub, err)
	}
	segment, err := db.Segment(ctx, a.Segment.ID)
	if err != nil || domain.JSONHash(segment) != domain.JSONHash(a.Segment) {
		t.Fatal("programming changed the transcript/cast", segment, err)
	}
	coverage, err := db.CoveragePublication(ctx, station.ID, a.Publication.ID)
	if err != nil || coverage.Coverage != a.Publication.Coverage() {
		t.Fatal("programming removed exact historical coverage", coverage, err)
	}
	if _, _, err := db.PublishedStationSegment(ctx, station.ID, a.Segment.ID); err != nil {
		t.Fatal("removed publication lost history/library membership", err)
	}
	if _, err := db.LatestShow(ctx, station.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("programming activated/replaced station playout", err)
	}
}

func TestStationProgrammingConcurrentRetriesAndRevisionConflict(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "concurrent-programming")
	a := programmingPublication(t, db, station, "concurrent-program-a")
	b := programmingPublication(t, db, station, "concurrent-program-b")
	c := programmingPublication(t, db, station, "concurrent-program-c")
	request := domain.StationProgrammingRequest{RequestID: "one-enqueue", Action: "enqueue", PublicationID: a.Publication.ID}
	type outcome struct {
		value domain.StationProgramming
		err   error
	}
	results := make(chan outcome, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, request, now)
			results <- outcome{value, err}
		}()
	}
	wg.Wait()
	close(results)
	for result := range results {
		if result.err != nil || result.value.Revision != 1 || len(result.value.Entries) != 1 {
			t.Fatal("concurrent retry duplicated/failed operation", result)
		}
	}
	conflicts := make(chan error, 2)
	for i, pub := range []domain.Publication{b.Publication, c.Publication} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, domain.StationProgrammingRequest{RequestID: []string{"second-b", "second-c"}[i], ExpectedRevision: 1, Action: "enqueue", PublicationID: pub.ID}, now)
			conflicts <- err
		}()
	}
	wg.Wait()
	close(conflicts)
	saved, rejected := 0, 0
	for err := range conflicts {
		if err == nil {
			saved++
		} else if errors.Is(err, store.ErrStationProgrammingChanged) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	current, _ := db.StationProgramming(ctx, station.ID, "alice", false)
	if saved != 1 || rejected != 1 || current.Revision != 2 || len(current.Entries) != 2 {
		t.Fatal("concurrent writes lost the revision guard", saved, rejected, current)
	}
}

func TestStationProgrammingCannotAdmitUnavailablePublicationsOrAutomaticStations(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "programming-availability")
	pub := programmingPublication(t, db, station, "availability-a")
	if _, err := db.WithdrawPublication(ctx, station.ID, pub.Publication.ID, "alice", false, now); err != nil {
		t.Fatal(err)
	}
	request := domain.StationProgrammingRequest{RequestID: "withdrawn-enqueue", Action: "enqueue", PublicationID: pub.Publication.ID}
	if _, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, request, now); !errors.Is(err, store.ErrStationProgrammingInvalid) {
		t.Fatal("enqueue bypassed withdrawal", err)
	}
	request.Action, request.RequestID = "remove", "withdrawn-remove"
	if _, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, request, now); err != nil {
		t.Fatal("historical exact tombstone could not be retained", err)
	}
	old := programmingPublication(t, db, station, "availability-old")
	request.Action, request.RequestID, request.PublicationID, request.ExpectedRevision = "enqueue", "expired-enqueue", old.Publication.ID, 1
	if _, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, request, now.Add(30*24*time.Hour)); !errors.Is(err, store.ErrStationProgrammingInvalid) {
		t.Fatal("enqueue bypassed age eligibility", err)
	}
	request.RequestID = "future-enqueue"
	if _, err := db.ApplyStationProgramming(ctx, station.ID, "alice", false, request, now.Add(-time.Hour)); !errors.Is(err, store.ErrStationProgrammingInvalid) {
		t.Fatal("enqueue bypassed future-date eligibility", err)
	}
	automatic := domain.DefaultChannel()
	automatic.ID, automatic.OwnerID, automatic.Visibility = "automatic-programming", "alice", "private"
	if _, err := db.CreateChannel(ctx, automatic); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ApplyStationProgramming(ctx, automatic.ID, "alice", false, domain.StationProgrammingRequest{RequestID: "automatic-order", Action: "reorder"}, now); !errors.Is(err, store.ErrStationProgrammingInvalid) {
		t.Fatal("manual overrides admitted on automatic station", err)
	}
}
