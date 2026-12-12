package editorial_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestRundownBalancesComparableTopicsAndPublishers(t *testing.T) {
	for _, dimension := range []string{"topics", "publishers"} {
		t.Run(dimension, func(t *testing.T) {
			db, p := setup(t)
			values := []domain.Article{
				source("lead", "Robotics research reaches a milestone"),
				source("similar-a", "Protein dynamics studied at university"),
				source("similar-b", "Compiler energy experiment published"),
				source("alternative-a", "Parliament debates automated system oversight"),
				source("alternative-b", "An assistant application launches today"),
			}
			if dimension == "topics" {
				values[3].Labels = []string{"AI", "Policy"}
				values[4].Labels = []string{"AI", "Products"}
			} else {
				values[3].Publisher = "Independent Journal"
				values[4].Publisher = "Another Newsroom"
			}
			importAll(t, db, values...)
			stories, err := db.Stories(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			for _, story := range stories {
				if story.Title == values[0].Title {
					if _, err := db.SetEditorial(context.Background(), story.ID, 0.65, false); err != nil {
						t.Fatal(err)
					}
				}
			}
			show, err := prepareTestShow(p, context.Background(), 3)
			if err != nil {
				t.Fatal(err)
			}
			if len(show.Items) != 3 || show.Items[0].Title != values[0].Title {
				t.Fatalf("lead story lost: %+v", show.Items)
			}
			selected := map[string]bool{}
			for _, item := range show.Items {
				selected[item.Title] = true
			}
			if !selected[values[3].Title] || !selected[values[4].Title] {
				t.Fatalf("comparable %s did not get variety: %+v", dimension, show.Items)
			}
		})
	}
}

func TestSignificantReportingCanOutweighDiversity(t *testing.T) {
	db, p := setup(t)
	values := []domain.Article{
		source("important-a", "Robotics research reaches a milestone"),
		source("important-b", "Protein dynamics studied at university"),
		source("important-c", "Compiler energy experiment published"),
		source("minor-a", "Parliament debates automated system oversight"),
		source("minor-b", "An assistant application launches today"),
	}
	values[3].Labels, values[3].Publisher = []string{"AI", "Policy"}, "Independent Journal"
	values[4].Labels, values[4].Publisher = []string{"AI", "Products"}, "Another Newsroom"
	importAll(t, db, values...)
	stories, err := db.Stories(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	important := map[string]bool{}
	for _, value := range values[:3] {
		important[value.Title] = true
	}
	for _, story := range stories {
		importance := 0.0
		if important[story.Title] {
			importance = 1
		}
		if _, err := db.SetEditorial(context.Background(), story.ID, importance, false); err != nil {
			t.Fatal(err)
		}
	}
	show, err := prepareTestShow(p, context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range show.Items {
		if !important[item.Title] {
			t.Fatalf("a diversity quota displaced significant reporting: %+v", show.Items)
		}
	}
}

func TestNewCoverageAndUpdatesPrecedeUnchangedRecaps(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	a, b := source("update", "Atlas model evaluation changes"), source("recap", "A campus robot studies navigation")
	importAll(t, db, a, b)
	if _, err := prepareTestShow(p, ctx, 2); err != nil {
		t.Fatal(err)
	}
	a.Excerpt = "Revised fictional reporting corrects the evaluation result."
	c := source("unheard", "Historic semiconductor report remains unaired")
	c.PublishedAt = now.Add(-10 * 24 * time.Hour)
	importAll(t, db, a, c)
	stories, err := db.Stories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, story := range stories {
		importance := 0.0
		if story.Title == b.Title {
			importance = 1
		}
		if _, err := db.SetEditorial(ctx, story.ID, importance, false); err != nil {
			t.Fatal(err)
		}
	}
	show, err := prepareTestShow(p, ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i, mode := range []string{"update", "new", "recap"} {
		if show.Items[i].Mode != mode || show.Items[i].Breaking {
			t.Fatalf("unexpected coverage order: %+v", show.Items)
		}
	}
}

func TestSpecificChannelMatchesOutrankBroadTechnology(t *testing.T) {
	db, p := setup(t)
	p.Channel.Labels = []string{"AI", "Technology"}
	a, b := source("specific", "A language assistant expands access"), source("broad", "A general device receives an accessory")
	a.Labels, b.Labels = []string{" ai ", "Technology"}, []string{"Technology"}
	importAll(t, db, a, b)
	show, err := prepareTestShow(p, context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if show.Items[0].Title != a.Title || show.Items[1].Title != b.Title {
		t.Fatalf("channel relevance was lost: %+v", show.Items)
	}
}

func TestNewContentPolicyPreservesLegacyRecordingHistory(t *testing.T) {
	db, p := setup(t)
	var fixture struct {
		Show     domain.Show    `json:"show"`
		Segment  domain.Segment `json:"segment"`
		CacheKey string         `json:"cache_key"`
	}
	raw, err := os.ReadFile("testdata/legacy-recap.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	importAll(t, db, fixture.Segment.Sources...)
	fixture.Segment.CacheKey = fixture.CacheKey
	if err := db.Publish(context.Background(), fixture.Show, []domain.Segment{fixture.Segment}); err != nil {
		t.Fatal(err)
	}
	p.Now = func() time.Time { return now.Add(2 * time.Minute) }
	show, err := prepareTestShow(p, context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if show.ProducerFingerprint == fixture.Show.ProducerFingerprint {
		t.Fatal("old rundown policy still considered current")
	}
	if show.Items[0].SegmentID == fixture.Segment.ID {
		t.Fatal("new content policy retained the old recap-only conversation")
	}
	segment, err := db.Segment(context.Background(), fixture.Segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !segment.CreatedAt.Equal(fixture.Segment.CreatedAt) {
		t.Fatal("historical recording time changed")
	}
	if domain.JSONHash(segment.Turns) != domain.JSONHash(fixture.Segment.Turns) {
		t.Fatal("historical dialogue changed")
	}
}
