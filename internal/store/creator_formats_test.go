package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/store"
)

func TestCreatorPublicationSingleSpeakerRetainsCastAndRejectsInvalidTurns(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*domain.CreatorContent)
		valid  bool
	}{
		{"solo", func(content *domain.CreatorContent) { content.Turns[1].HostID = "mara" }, true},
		{"unknown speaker", func(content *domain.CreatorContent) { content.Turns[1].HostID = "unknown" }, false},
		{"empty turn", func(content *domain.CreatorContent) { content.Turns[1].Text = "" }, false},
		{"unknown citation", func(content *domain.CreatorContent) { content.Turns[1].SourceIDs = []string{"unknown"} }, false},
		{"oversized script", func(content *domain.CreatorContent) {
			content.Turns[1].Text = strings.Repeat("word ", limits.ScriptWordCeiling+1)
		}, false},
		{"one turn", func(content *domain.CreatorContent) { content.Turns = content.Turns[:1] }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db := database(t)
			station := creatorStationFixture(t, db, "single-speaker")
			content := creatorContent()
			tc.change(&content)
			draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "authored", StationID: station.ID, Content: content}, "alice", false, now)
			if err != nil {
				t.Fatal(err)
			}
			result, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, store.CreatorPublishRequest{Revision: 1, SettingsVersion: station.SettingsVersion, RequestID: "single-speaker-publication", ChangeKind: "style"}, now)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, publication error=%v", tc.valid, err)
			}
			if tc.valid && (domain.JSONHash(result.Segment.Turns) != domain.JSONHash(content.Turns) || domain.JSONHash(result.Segment.Hosts) != domain.JSONHash(station.Hosts)) {
				t.Fatal("authored solo lost actual transcript or configured cast")
			}
			publications, readErr := db.StationPublications(ctx, station.ID)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if !tc.valid && len(publications) != 0 {
				t.Fatal("invalid turn published partial history")
			}
		})
	}
}
