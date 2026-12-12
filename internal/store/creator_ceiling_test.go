package store

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
)

func TestCreatorWordCeilingUsesSharedSafetyLimit(t *testing.T) {
	station := domain.DefaultChannel()
	policy := station.CurationSettings()
	policy.MaxSegmentSeconds = 60
	station.Curation = &policy
	for _, count := range []int{limits.ScriptWordCeiling, limits.ScriptWordCeiling + 1} {
		turns := []domain.Turn{}
		for remaining := count; remaining > 0; {
			n := min(250, remaining)
			turns = append(turns, domain.Turn{HostID: station.Hosts[0].ID, Text: strings.Repeat("word ", n), Kind: "commentary"})
			remaining -= n
		}
		draft := domain.CreatorDraft{Content: domain.CreatorContent{Title: "Authored explanation", Turns: turns}}
		err := creatorPublishable(draft, station)
		if (err == nil) != (count == limits.ScriptWordCeiling) {
			t.Fatalf("%d words: %v", count, err)
		}
	}
}

func TestCreatorStoredLongDraftIsReadableButCannotBeRepublished(t *testing.T) {
	for _, count := range []int{limits.MaxGeneratedScriptTurns + 1, limits.MaxScriptTurns} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			ctx := context.Background()
			db, err := Open(filepath.Join(t.TempDir(), "long-draft.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			channel := domain.DefaultChannel()
			channel.OwnerID, channel.Visibility, channel.PublicationMode, channel.SourceMode = "alice", "community", domain.PublicationManual, domain.SourcesOriginalOnly
			channel, err = db.CreateChannel(ctx, channel)
			if err != nil {
				t.Fatal(err)
			}
			draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "stored-draft", StationID: channel.ID}, "alice", false, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			draft.Content.Title = "An existing longer script"
			for i := range count {
				draft.Content.Turns = append(draft.Content.Turns, domain.Turn{HostID: channel.Hosts[i%2].ID, Kind: "commentary", Text: "An immutable supported explanation."})
			}
			raw, err := json.Marshal(draft)
			if err != nil {
				t.Fatal(err)
			}
			// Model a draft already stored by a newer binary, bypassing writes.
			if _, err := db.db.ExecContext(ctx, "UPDATE creator_drafts SET data=? WHERE id=?", raw, draft.ID); err != nil {
				t.Fatal(err)
			}
			read, err := db.CreatorDraft(ctx, channel.ID, draft.ID, "alice", false)
			if err != nil || domain.JSONHash(read.Content) != domain.JSONHash(draft.Content) {
				t.Fatal("stored long draft became unreadable", err)
			}
			_, err = db.PublishCreatorDraft(ctx, channel.ID, draft.ID, "alice", "alice-on-air", false, CreatorPublishRequest{Revision: draft.Revision, SettingsVersion: channel.SettingsVersion, RequestID: "republish", ChangeKind: "style"}, time.Now())
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d speaker turns", limits.MaxGeneratedScriptTurns)) {
				t.Fatal("new publication did not enforce rollback turn limit", err)
			}
			publications, err := db.StationPublications(ctx, channel.ID)
			if err != nil || len(publications) != 0 {
				t.Fatal("rejected publication persisted content", publications, err)
			}
		})
	}
}
