package store_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestRecentAutomaticFormatsAreStationScopedOrderedAndBounded(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if _, err := db.Import(ctx, []domain.Article{article("https://example.com/formats", "Format history evidence")}, now); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal("missing history evidence", err)
	}
	story := stories[0]
	for _, fixture := range []struct {
		id, station, format, origin, author, mode string
		minute                                    int
	}{
		{"first", "a", domain.FormatCritique, "", "", "new", 0},
		{"legacy", "a", "", "", "", "new", 1},
		{"explainer", "a", domain.FormatExplainer, domain.OriginReported, "", "update", 2},
		{"quick", "a", domain.FormatQuickTake, "", "", "new", 3},
		{"other-station", "b", domain.FormatCritique, "", "", "new", 4},
		{"frame", "a", domain.FormatCritique, domain.OriginFrame, "", "new", 5},
		{"creator", "a", domain.FormatCritique, domain.OriginCreator, "creator", "authored", 6},
		{"reported-draft", "a", domain.FormatCritique, domain.OriginReported, "creator", "authored", 7},
	} {
		at := now.Add(time.Duration(fixture.minute) * time.Minute)
		segment := domain.Segment{ID: fixture.id, CacheKey: fixture.id, StoryID: story.ID, StoryVersion: story.Version, ChannelID: fixture.station, Format: fixture.format, Origin: fixture.origin, AuthorKind: fixture.author, Mode: fixture.mode, CreatedAt: at}
		show := domain.Show{ID: "show-" + fixture.id, ChannelID: fixture.station, CreatedAt: at, Items: []domain.ShowItem{{SegmentID: segment.ID}}}
		if err = db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.RecentAutomaticFormats(ctx, "a", 3)
	want := []string{domain.FormatQuickTake, domain.FormatExplainer, domain.FormatDiscussion}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("recent formats = %v, want %v: %v", got, want, err)
	}
	for _, station := range []string{"missing", "a"} {
		limit := 3
		if station == "a" {
			limit = 0
		}
		if got, err = db.RecentAutomaticFormats(ctx, station, limit); err != nil || len(got) != 0 {
			t.Fatalf("empty format history = %v: %v", got, err)
		}
	}
}
