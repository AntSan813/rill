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

func creatorStationFixture(t *testing.T, db *store.Store, id string) domain.Channel {
	t.Helper()
	station := domain.DefaultChannel()
	station.ID, station.OwnerID, station.Visibility = id, "alice", "community"
	station.PublicationMode, station.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	station.SourceIDs, station.TopicIDs = []string{}, []string{}
	station, err := db.CreateChannel(context.Background(), station)
	if err != nil {
		t.Fatal(err)
	}
	return station
}

func creatorContent() domain.CreatorContent {
	return domain.CreatorContent{Title: "Atlas language model research changes deployment choices", Context: "PRIVATE AUTHOR CONTEXT with the author's own explanation.", References: []domain.Reference{}, Turns: []domain.Turn{
		{HostID: "mara", Text: "Here is my perspective on these deployment choices.", Kind: "commentary", SourceIDs: []string{}},
		{HostID: "jules", Text: "Which tradeoffs matter most for this audience?", Kind: "question", SourceIDs: []string{}},
	}}
}

func TestCreatorDraftOwnershipAtomicPublishRetryAndImmutableHistory(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "original-station")
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "first-draft", StationID: station.ID, Content: creatorContent()}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreatorDraft(ctx, station.ID, draft.ID, "bob", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("another owner read draft", err)
	}
	content := draft.Content
	content.Context = "newer owner context"
	saved, err := db.SaveCreatorDraft(ctx, station.ID, draft.ID, "alice", false, 1, content, now.Add(time.Minute))
	if err != nil || saved.Revision != 2 {
		t.Fatal("save", saved, err)
	}
	if _, err := db.SaveCreatorDraft(ctx, station.ID, draft.ID, "alice", false, 1, draft.Content, now); !errors.Is(err, store.ErrDraftChanged) {
		t.Fatal("stale save accepted", err)
	}
	request := store.CreatorPublishRequest{Revision: saved.Revision, SettingsVersion: station.SettingsVersion, RequestID: "publish-first", ChangeKind: "style"}
	bad := request
	bad.SettingsVersion++
	if _, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, bad, now); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale cast published", err)
	}
	if pubs, _ := db.StationPublications(ctx, station.ID); len(pubs) != 0 {
		t.Fatal("failed publication left a partial publication")
	}
	if stories, _ := db.Stories(ctx); len(stories) != 0 {
		t.Fatal("failed publication left a synthetic story")
	}
	first, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, request, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.LatestShow(ctx, station.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("publication replaced station playback", err)
	}
	if first.Publication.Origin != domain.OriginCreator || len(first.Publication.StorySnapshot.Sources) != 0 || first.Segment.ScriptRevision != saved.Revision || first.Segment.Review != "creator-authored-unreviewed" {
		t.Fatal("original fabricated evidence/review", first)
	}
	if _, _, err := db.PublishedStationSegment(ctx, station.ID, first.Segment.ID); err != nil {
		t.Fatal("atomic publication has no historical show association", err)
	}
	if err := db.MarkHeard(ctx, "bob", first.Segment.ID, now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	content.Turns = append([]domain.Turn{}, content.Turns...)
	content.Turns[0].Text = "A different wording keeps the same explanation."
	saved, err = db.SaveCreatorDraft(ctx, station.ID, draft.ID, "alice", false, saved.Revision, content, now.Add(4*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	secondRequest := store.CreatorPublishRequest{Revision: saved.Revision, SettingsVersion: station.SettingsVersion, RequestID: "publish-second", ChangeKind: "style"}
	second, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, secondRequest, now.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if first.Publication.Coverage() != second.Publication.Coverage() || !first.Publication.FirstEligibleAt.Equal(second.Publication.FirstEligibleAt) || first.Segment.ID == second.Segment.ID {
		t.Fatal("style conflated media and coverage")
	}
	old, _ := db.Segment(ctx, first.Segment.ID)
	if domain.JSONHash(old) != domain.JSONHash(first.Segment) {
		t.Fatal("published transcript/cast changed")
	}
	history, _ := db.History(ctx, "bob")
	if len(history) != 1 || history[0].SegmentID != first.Segment.ID {
		t.Fatal("exact old completion evidence changed", history)
	}
	retried, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, request, now.Add(6*time.Minute))
	if err != nil || retried.Publication.ID != first.Publication.ID || retried.Publication.SupersededAt.IsZero() {
		t.Fatal("completed operation rejected by later draft or unsuperseded itself", retried, err)
	}
	changedPayload := request
	changedPayload.Audience = "private"
	if _, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, changedPayload, now); !errors.Is(err, store.ErrPublishOperationChanged) {
		t.Fatal("idempotency key payload mismatch accepted", err)
	}
	pubs, _ := db.StationPublications(ctx, station.ID)
	current := 0
	for _, pub := range pubs {
		if pub.SupersededAt.IsZero() {
			current++
		}
	}
	if len(pubs) != 2 || current != 1 {
		t.Fatal("one current publication invariant failed", pubs)
	}
}

func TestCreatorConcurrentPublicationAndOriginalExclusion(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "concurrent-station")
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "concurrent-draft", StationID: station.ID, Content: creatorContent()}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	request := store.CreatorPublishRequest{Revision: 1, SettingsVersion: 1, RequestID: "one-operation", ChangeKind: "style"}
	var wg sync.WaitGroup
	results := make(chan store.CreatorPublishResult, 8)
	errors := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, request, now)
			results <- result
			errors <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal("concurrent retry failed", err)
		}
	}
	id := ""
	for result := range results {
		if id == "" {
			id = result.Publication.ID
		}
		if result.Publication.ID != id {
			t.Fatal("retry minted another publication")
		}
	}
	pubs, _ := db.StationPublications(ctx, station.ID)
	if len(pubs) != 1 {
		t.Fatal("concurrent retries produced multiple rows")
	}
	report := article("https://wire.example/real-report", creatorContent().Title)
	report.PublishedAt = now
	if _, err := db.Import(ctx, []domain.Article{report}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	authored, err := db.Story(ctx, draft.StoryID)
	if err != nil || len(authored.Sources) != 0 || authored.Summary != creatorContent().Context || authored.Version != 1 {
		t.Fatal("RSS mutated the private authored story", authored, err)
	}
	all, _ := db.Stories(ctx)
	if len(all) != 2 {
		t.Fatal("same-title RSS merged into an authored story", all)
	}
	legacy := domain.DefaultChannel() // Deliberately nil=>all legacy source scope.
	scoped, err := db.ScopeStories(ctx, legacy, all)
	if err != nil || len(scoped) != 1 || !domain.SharedReporting(scoped[0]) {
		t.Fatal("unrestricted shared station admitted private original", scoped, err)
	}
	empty, err := db.ScopeStories(ctx, station, all)
	if err != nil || len(empty) != 0 {
		t.Fatal("original-only empty scope inherited shared news", empty, err)
	}
}
