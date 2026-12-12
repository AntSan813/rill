package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestCreatorPublishRollbackKeepsPredecessorCurrent(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "atomic.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "station", "alice", "community"
	channel.PublicationMode, channel.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	channel, err = db.CreateChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	content := domain.CreatorContent{Title: "An atomic creator publication", Context: "First immutable context", Turns: []domain.Turn{{HostID: "mara", Kind: "commentary", Text: "The first published explanation."}, {HostID: "jules", Kind: "question", Text: "What should the listener consider?"}}}
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "draft", StationID: channel.ID, Content: content}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	first, err := db.PublishCreatorDraft(ctx, channel.ID, draft.ID, "alice", "alice-on-air", false, CreatorPublishRequest{Revision: 1, SettingsVersion: 1, RequestID: "first", ChangeKind: "style"}, now)
	if err != nil {
		t.Fatal(err)
	}
	content.Context = "Replacement context must roll back with its script"
	draft, err = db.SaveCreatorDraft(ctx, channel.ID, draft.ID, "alice", false, 1, content, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	// Fail after story, transcript, supersession, publication and show inserts,
	// proving the whole publication boundary rolls back, not just validation.
	if _, err := db.db.ExecContext(ctx, `CREATE TRIGGER creator_fixture_failure BEFORE INSERT ON show_segments BEGIN SELECT RAISE(ABORT,'fixture late publication failure'); END;`); err != nil {
		t.Fatal(err)
	}
	request := CreatorPublishRequest{Revision: 2, SettingsVersion: 1, RequestID: "replacement", ChangeKind: "style"}
	if _, err := db.PublishCreatorDraft(ctx, channel.ID, draft.ID, "alice", "alice-on-air", false, request, now.Add(2*time.Minute)); err == nil {
		t.Fatal("fixture failure did not abort publication")
	}
	pubs, err := db.StationPublications(ctx, channel.ID)
	if err != nil || len(pubs) != 1 || pubs[0].ID != first.Publication.ID || !pubs[0].SupersededAt.IsZero() {
		t.Fatal("failed replacement superseded current publication", pubs, err)
	}
	story, err := db.Story(ctx, first.Segment.StoryID)
	if err != nil || story.Version != 1 || story.Summary != first.Publication.StorySnapshot.Summary {
		t.Fatal("failed replacement mutated story", story, err)
	}
	newID := domain.Hash("creator-segment-v1", domain.Hash("creator-publication-v1", channel.ID, draft.ID, "2"))
	if _, err := db.Segment(ctx, newID); !errors.Is(err, ErrNotFound) {
		t.Fatal("failed replacement left transcript", err)
	}
	var attempts int
	if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM creator_publish_operations WHERE request_id='replacement'").Scan(&attempts); err != nil || attempts != 0 {
		t.Fatal("failed replacement left completed operation", attempts, err)
	}
	if _, err := db.db.ExecContext(ctx, "DROP TRIGGER creator_fixture_failure"); err != nil {
		t.Fatal(err)
	}
	retry, err := db.PublishCreatorDraft(ctx, channel.ID, draft.ID, "alice", "alice-on-air", false, request, now.Add(3*time.Minute))
	if err != nil || retry.Segment.ID != newID {
		t.Fatal("rolled back operation could not be retried", retry, err)
	}
}
