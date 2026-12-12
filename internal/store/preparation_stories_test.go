package store

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestPreparationStoriesUsesExactWindowsAndFreshFrameMembers(t *testing.T) {
	db, _, _ := briefStoreFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	first, published := now.Add(-48*time.Hour), now.Add(-24*time.Hour)
	rows := []domain.Story{
		{ID: "fresh", FirstSeen: now.Add(-time.Hour), LatestPublishedAt: now.Add(-time.Hour)},
		{ID: "old", FirstSeen: first.Add(-time.Hour), LatestPublishedAt: published.Add(-2 * time.Hour)},
		{ID: "judge-boundary", FirstSeen: first, LatestPublishedAt: published.Add(-time.Hour)},
		{ID: "judge-before", FirstSeen: first.Add(-time.Nanosecond), LatestPublishedAt: now.Add(-2 * time.Hour)},
		{ID: "judge-after", FirstSeen: first.Add(time.Nanosecond), LatestPublishedAt: now.Add(-3 * time.Hour)},
		{ID: "fresh-boundary", FirstSeen: now.Add(-4 * time.Hour), LatestPublishedAt: published},
		{ID: "fresh-before", FirstSeen: now.Add(-5 * time.Hour), LatestPublishedAt: published.Add(-time.Nanosecond)},
		{ID: "fresh-after", FirstSeen: now.Add(-6 * time.Hour), LatestPublishedAt: published.Add(time.Nanosecond)},
		{ID: "member", FirstSeen: first.Add(-3 * time.Hour), LatestPublishedAt: published.Add(-3 * time.Hour)},
		{ID: "merged", FirstSeen: now.Add(-time.Hour), LatestPublishedAt: now, MergedIntoStoryID: "fresh"},
		{ID: "legacy-offset", FirstSeen: first.In(time.FixedZone("plus14", 14*60*60)), LatestPublishedAt: published.In(time.FixedZone("minus12", -12*60*60))},
		{ID: "missing-timestamps"},
	}
	for _, story := range rows {
		raw, err := json.Marshal(story)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.Exec("INSERT INTO stories(id,data) VALUES(?,?)", story.ID, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name                 string
		firstSeen, published time.Time
		members, want        []string
	}{
		{"all", time.Time{}, time.Time{}, nil, []string{"fresh", "judge-before", "judge-after", "fresh-after", "fresh-boundary", "legacy-offset", "fresh-before", "judge-boundary", "old", "member", "missing-timestamps"}},
		{"unbounded ignores member list", time.Time{}, time.Time{}, []string{"member"}, []string{"fresh", "judge-before", "judge-after", "fresh-after", "fresh-boundary", "legacy-offset", "fresh-before", "judge-boundary", "old", "member", "missing-timestamps"}},
		{"judge inclusive", first, time.Time{}, nil, []string{"fresh", "judge-after", "fresh-after", "fresh-boundary", "legacy-offset", "fresh-before", "judge-boundary"}},
		{"fresh exclusive", time.Time{}, published, nil, []string{"fresh", "judge-before", "judge-after", "fresh-after"}},
		{"fresh frame members", time.Time{}, published, []string{"member", "member", "merged", "missing"}, []string{"fresh", "judge-before", "judge-after", "fresh-after", "member"}},
		{"members do not bypass judge cutoff", first, published, []string{"member", "judge-boundary", "merged"}, []string{"fresh", "judge-after", "fresh-after", "judge-boundary"}},
		{"offset cutoff instants", first.In(time.FixedZone("minus7", -7*60*60)), published.In(time.FixedZone("plus9", 9*60*60)), nil, []string{"fresh", "judge-after", "fresh-after"}},
		{"empty window", now.Add(time.Hour), now.Add(time.Hour), []string{"member"}, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := db.PreparationStories(ctx, tc.firstSeen, tc.published, tc.members)
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]string, 0, len(got))
			for _, story := range got {
				ids = append(ids, story.ID)
			}
			if !slices.Equal(ids, tc.want) {
				t.Fatal("unexpected preparation stories/order", ids, tc.want)
			}
		})
	}
}

func TestPreparationStoriesFiltersStaleBodiesBeforeDecoding(t *testing.T) {
	db, _, _ := briefStoreFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	// A stale row with a deliberately invalid body field proves the narrowed
	// SQL read never decodes it; an unrestricted Stories read must reject it.
	stale := `{"id":"stale","first_seen":"2026-10-01T12:00:00Z","latest_published_at":"2026-10-01T12:00:00Z","labels":42}`
	if _, err := db.db.Exec("INSERT INTO stories(id,data) VALUES('stale',?)", stale); err != nil {
		t.Fatal(err)
	}
	fresh, _ := json.Marshal(domain.Story{ID: "fresh", FirstSeen: now, LatestPublishedAt: now})
	if _, err := db.db.Exec("INSERT INTO stories(id,data) VALUES('fresh',?)", string(fresh)); err != nil {
		t.Fatal(err)
	}
	for _, window := range []struct{ first, published time.Time }{{now.Add(-48 * time.Hour), time.Time{}}, {time.Time{}, now.Add(-24 * time.Hour)}} {
		got, err := db.PreparationStories(ctx, window.first, window.published, nil)
		if err != nil || len(got) != 1 || got[0].ID != "fresh" {
			t.Fatal("stale body was decoded before window filtering", got, err)
		}
	}
	if _, err := db.Stories(ctx); err == nil {
		t.Fatal("fixture did not require body decoding")
	}
}
