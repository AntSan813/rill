package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

type forbiddenPreviewText struct{}

func (forbiddenPreviewText) Info() providers.Info {
	return providers.Info{Name: "forbidden", Mode: "generated"}
}
func (forbiddenPreviewText) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	panic("inspecting a lineup must not write dialogue")
}

type forbiddenPreviewMemory struct{}

func (forbiddenPreviewMemory) Recall(context.Context, providers.MemoryQuery) ([]domain.Memory, error) {
	panic("inspecting a lineup must not call memory providers")
}

func TestPreviewIsReadOnlyAndUsesTheProductionSelection(t *testing.T) {
	db, p := setup(t)
	ctx := context.Background()
	a, b, c, d := source("eligible", "A robotics experiment improves navigation"), source("old", "A historic processor receives a report"), source("off-topic", "An unrelated sports event opens"), source("future", "A scheduled model report arrives")
	b.PublishedAt = now.Add(-15 * 24 * time.Hour)
	c.Labels = []string{"Sports"}
	d.PublishedAt = now.Add(time.Minute)
	importAll(t, db, a, b, c, d)
	text, memory := p.Text, p.Memory
	p.Text, p.Memory = forbiddenPreviewText{}, forbiddenPreviewMemory{}
	preview, err := p.Preview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if preview.TotalStories != 4 || preview.EligibleStories != 1 || preview.Excluded.TooOld != 1 || preview.Excluded.OutsideTopics != 1 || preview.Excluded.FutureDated != 1 || len(preview.Items) != 1 {
		t.Fatalf("wrong eligibility: %+v", preview)
	}
	if _, err := db.LatestShow(ctx, p.Channel.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("inspection published a show")
	}
	p.Text, p.Memory = text, memory
	show, err := prepareTestShow(p, ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if show.Items[0].StoryID != preview.Items[0].StoryID || domain.JSONHash(show.Items[0].Selection) != domain.JSONHash(preview.Items[0].Selection) {
		t.Fatal("preview and production made different decisions")
	}
	score := show.Items[0].Selection.Score
	if math.Abs(score.Total-(score.Importance+score.Relevance+score.Freshness+score.Coverage+score.Mode+score.SourcePreference-score.DiversityPenalty)) > 1e-12 {
		t.Fatal("explanation does not account for actual score")
	}
}

func TestSourcePreferenceChangesOrderAndPreservesRecapRecordingIdentity(t *testing.T) {
	db, p := setup(t)
	ctx := context.Background()
	a, b := source("one", "A campus robot maps its environment"), source("two", "New compiler experiment measures energy")
	a.Publisher = "Preferred Newsroom"
	b.Publisher = "Other Newsroom"
	importAll(t, db, a, b)
	if _, err := prepareTestShow(p, ctx, 2); err != nil {
		t.Fatal(err)
	}
	previous, err := prepareTestShow(p, ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	segments := map[string]string{}
	for _, item := range previous.Items {
		segments[item.StoryID] = item.SegmentID
	}
	channel := p.SnapshotChannel()
	policy := channel.CurationSettings()
	policy.Diversity = "priority"
	policy.Sources = []domain.SourcePreference{{Publisher: a.Publisher, Weight: 1.5}, {Publisher: b.Publisher, Weight: 0.5}}
	channel.Curation = &policy
	p.SetChannel(channel)
	preview, err := p.Preview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Items[0].Title != a.Title || preview.Items[0].Selection.Score.SourcePreference <= 0 {
		t.Fatal("source preferences did not affect the actual order")
	}
	show, err := prepareTestShow(p, ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range show.Items {
		if item.SegmentID != segments[item.StoryID] {
			t.Fatal("source weighting rewrote an unchanged conversation")
		}
	}
	if show.ID == previous.ID {
		t.Fatal("changed preferences retained an obsolete edition")
	}
	oldAge := show.Items[0].Selection.AgeHours
	p.Now = func() time.Time { return now.Add(time.Hour) }
	later, err := prepareTestShow(p, ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if later.ID != show.ID || !later.CreatedAt.Equal(show.CreatedAt) || later.Items[0].Selection.AgeHours != oldAge {
		t.Fatal("changing time-dependent explanations replaced a cached manifest")
	}
	// A snapshot owns its source slice; draft mutations cannot race with the producer.
	draft := p.SnapshotChannel()
	draft.Curation.Sources[0].Weight = 0.5
	if p.SnapshotChannel().Curation.Sources[0].Weight != 1.5 {
		t.Fatal("source draft mutated saved producer settings")
	}
}

func TestQueueReusesSubstantiveStoriesWithoutSpokenAnnouncements(t *testing.T) {
	db, p := setup(t)
	ctx := context.Background()
	writer := &generated{}
	p.Text = writer
	importAll(t, db, source("a", "University robotics study maps navigation"), source("b", "Protein folding experiment publishes observations"), source("c", "Compiler energy measurement reaches a milestone"))
	show, err := prepareTestShow(p, ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	initialCalls := writer.calls
	ids := map[string]string{}
	for _, item := range show.Items {
		ids[item.StoryID] = item.SegmentID
	}
	recap, err := prepareTestShow(p, ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range recap.Items {
		if len(item.BridgeAfter) != 0 || item.Mode != "recap" || item.Breaking || item.SegmentID != ids[item.StoryID] {
			t.Fatal("quiet-period queue should replay a complete saved conversation without adding speech")
		}
	}
	if writer.calls != initialCalls {
		t.Fatal("a quiet loop generated fresh filler/review requests")
	}
}
