package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

var now = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

func setup(t *testing.T) (*store.Store, *editorial.Producer) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	channel, err := db.EnsureChannel(context.Background(), domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	p := &editorial.Producer{Store: db, Text: providers.Preview{}, Memory: editorial.LocalMemory{Reader: db}, Channel: channel, Now: func() time.Time { return now }}
	return db, p
}
func source(path, title string) domain.Article {
	return domain.Article{URL: "https://example.com/" + path, Publisher: "Example News", Title: title, Excerpt: "This is fictional evidence for a behavioral test.", PublishedAt: now.Add(-time.Hour), Labels: []string{"AI", "Research"}}
}
func importAll(t *testing.T, db *store.Store, values ...domain.Article) {
	t.Helper()
	if _, err := db.Import(context.Background(), values, now); err != nil {
		t.Fatal(err)
	}
}

func TestBreakingUpdateRecapAndCache(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	a := source("main", "Atlas releases a new language model")
	b := source("other", "A university studies robot navigation")
	importAll(t, db, a, b)
	stories, _ := db.Stories(ctx)
	var id string
	for _, s := range stories {
		if s.Title == a.Title {
			id = s.ID
		}
	}
	if _, err := db.SetEditorial(ctx, id, 1, true); err != nil {
		t.Fatal(err)
	}
	show, err := prepareTestShow(p, ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if show.Items[0].StoryID != id || !show.Items[0].Breaking || show.Items[0].Mode != "new" {
		t.Fatalf("breaking news wasn't first: %+v", show)
	}
	original, _ := db.Segment(ctx, show.Items[0].SegmentID)
	if len(show.Items[0].BridgeAfter) != 0 || len(show.Items[1].BridgeAfter) != 0 {
		t.Fatal("continuous stories should not add separate announcement recordings")
	}
	p.Now = func() time.Time { return now.Add(time.Minute) }
	recap, err := prepareTestShow(p, ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range recap.Items {
		if item.Mode != "recap" || item.Breaking {
			t.Fatal("old news was announced as breaking")
		}
		seg, _ := db.Segment(ctx, item.SegmentID)
		if strings.Contains(strings.ToLower(seg.Turns[0].Text), "recap") || seg.Mode == "recap" {
			t.Fatal("a replay wrote empty recap commentary instead of reusing the substantive segment")
		}
		for _, originalItem := range show.Items {
			if originalItem.StoryID == item.StoryID && originalItem.SegmentID != item.SegmentID {
				t.Fatal("unchanged story was rewritten")
			}
		}
	}
	p.Now = func() time.Time { return now.Add(2 * time.Minute) }
	again, err := prepareTestShow(p, ctx, 2)
	if err != nil || again.ID != recap.ID || !again.CreatedAt.Equal(recap.CreatedAt) {
		t.Fatal("unchanged show was regenerated")
	}
	// Choosing a cached longer rundown after a short one must change channel playout.
	p.Now = func() time.Time { return now.Add(150 * time.Second) }
	if _, err = prepareTestShow(p, ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = prepareTestShow(p, ctx, 2); err != nil {
		t.Fatal(err)
	}
	active, err := db.LatestShow(ctx, p.Channel.ID)
	if err != nil || active.ID != recap.ID {
		t.Fatal("cached rundown did not become the channel's current show")
	}
	a.Excerpt = "A corrected report describes a revised model license."
	importAll(t, db, a)
	p.Now = func() time.Time { return now.Add(3 * time.Minute) }
	update, err := prepareTestShow(p, ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if update.Items[0].StoryID != id || update.Items[0].Mode != "update" || !update.Items[0].Breaking {
		t.Fatalf("changed evidence did not lead: %+v", update)
	}
	old, _ := db.Segment(ctx, original.ID)
	if old.Sources[0].Excerpt == a.Excerpt {
		t.Fatal("correction rewrote historical recording evidence")
	}
	// Merely changing an editorial flag cannot make the same evidence new again.
	db.SetEditorial(ctx, id, 1, false)
	p.Now = func() time.Time { return now.Add(4 * time.Minute) }
	after, _ := prepareTestShow(p, ctx, 2)
	for _, item := range after.Items {
		if item.Breaking || item.Mode != "recap" {
			t.Fatal("editorial flag invented news")
		}
	}
}

type generated struct {
	reject      bool
	badCitation bool
	refuse      bool
	calls       int
	failAt      int
	rejectAt    int
}

func (g *generated) Info() providers.Info {
	return providers.Info{Name: "fixture", Model: "test-model", Mode: "generated"}
}
func (g *generated) GenerateJSON(ctx context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	g.calls++
	if g.refuse || g.failAt == g.calls {
		return nil, providers.ErrRefusal
	}
	if r.Task == "editorial_review" {
		rejected := g.reject || g.rejectAt > 0 && (g.calls == g.rejectAt || g.calls == g.rejectAt+2)
		return json.Marshal(map[string]any{"approved": !rejected, "issues": []string{}})
	}
	brief := fixtureWritingBrief(r.Input)
	r.Input = brief
	raw, err := (providers.Preview{}).GenerateJSON(ctx, r)
	if err != nil {
		return nil, err
	}
	if g.badCitation {
		var d providers.Dialogue
		json.Unmarshal(raw, &d)
		d.Turns[0].SourceIDs = []string{"invented-source"}
		return json.Marshal(d)
	}
	if len(brief.Story.Sources) == 0 {
		return nil, errors.New("missing evidence")
	}
	return raw, nil
}

func fixtureWritingBrief(input any) providers.Brief {
	if brief, ok := input.(providers.Brief); ok {
		return brief
	}
	var revision struct {
		Brief providers.Brief `json:"brief"`
	}
	raw, _ := json.Marshal(input)
	_ = json.Unmarshal(raw, &revision)
	return revision.Brief
}

func TestFailedGroundingRefusalAndReviewPublishNothing(t *testing.T) {
	for _, name := range []string{"citation", "refusal", "review"} {
		t.Run(name, func(t *testing.T) {
			db, p := setup(t)
			importAll(t, db, source("a", "Atlas model release"), source("b", "Robotics navigation research"))
			g := &generated{badCitation: name == "citation", refuse: name == "refusal", reject: name == "review"}
			p.Text = g
			if _, err := prepareTestShow(p, context.Background(), 2); err == nil {
				t.Fatal("unsafe output was published")
			}
			if _, err := db.LatestShow(context.Background(), p.Channel.ID); err != store.ErrNotFound {
				t.Fatal("failed show became visible")
			}
			stories, _ := db.Stories(context.Background())
			for _, s := range stories {
				segments, _ := db.StorySegments(context.Background(), s.ID)
				if len(segments) != 0 {
					t.Fatal("partial generation leaked")
				}
			}
		})
	}
}

func TestFailedStoryReviewKeepsOtherScriptsAndReusesThem(t *testing.T) {
	for _, rejected := range []bool{false, true} {
		name := "provider_failure"
		if rejected {
			name = "rejected_review"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			db, p := setup(t)
			importAll(t, db, source("a", "Atlas model release"), source("b", "Robotics navigation research"), source("c", "Chip manufacturing expansion"))
			preview, err := p.Preview(ctx)
			if err != nil {
				t.Fatal(err)
			}
			writer := &generated{failAt: 4}
			if rejected {
				writer.failAt, writer.rejectAt = 0, 4
			}
			p.Text = writer
			partial, err := prepareTestShow(p, ctx, 3)
			calls := 6
			if rejected {
				calls = 8
			}
			if err == nil || len(partial.Items) != 2 || writer.calls != calls || partial.Items[0].StoryID != preview.Items[0].StoryID || partial.Items[1].StoryID != preview.Items[2].StoryID {
				t.Fatalf("failed review blocked approved stories: show=%+v calls=%d err=%v", partial, writer.calls, err)
			}
			first, err := db.Segment(ctx, partial.Items[0].SegmentID)
			if err != nil || first.Review != "model-reviewed" || partial.Items[1].Position != 1 {
				t.Fatal("partial edition lost its exact reviewed script/order", first, err)
			}
			failed, err := db.StorySegments(ctx, preview.Items[1].StoryID)
			if err != nil || len(failed) != 0 {
				t.Fatal("failed review exposed a script", failed, err)
			}
			if pending, err := db.NeedsPipelineEdition(ctx, p.Channel.ID); err != nil || !pending {
				t.Fatal("partial publication acknowledged the failed story", pending, err)
			}
			writer.failAt, writer.rejectAt = 0, 0
			complete, err := prepareTestShow(p, ctx, 3)
			if err != nil || len(complete.Items) != 3 || writer.calls != calls+2 {
				t.Fatalf("retry paid again for approved work: calls=%d show=%+v err=%v", writer.calls, complete, err)
			}
			if pending, err := db.NeedsPipelineEdition(ctx, p.Channel.ID); err != nil || pending {
				t.Fatal("successful retry left its original changes pending", pending, err)
			}
			retained, err := db.Segment(ctx, first.ID)
			if err != nil || domain.JSONHash(retained) != domain.JSONHash(first) {
				t.Fatal("retry rewrote a finished script", retained, err)
			}
		})
	}
}

type failedPublicationStore struct {
	*store.Store
	fail     bool
	retained []domain.Segment
}

func (s *failedPublicationStore) CacheReviewedSegment(ctx context.Context, segment domain.Segment) error {
	if err := s.Store.CacheReviewedSegment(ctx, segment); err != nil {
		return err
	}
	s.retained = append(s.retained, segment)
	return nil
}

func (s *failedPublicationStore) PublishPrepared(ctx context.Context, show domain.Show, segments []domain.Segment, version int, actor string, admin bool) error {
	if s.fail {
		return errors.New("fixture publication failure")
	}
	return s.Store.PublishPrepared(ctx, show, segments, version, actor, admin)
}

func (s *failedPublicationStore) Publish(ctx context.Context, show domain.Show, segments []domain.Segment) error {
	if s.fail {
		return errors.New("fixture publication failure")
	}
	return s.Store.Publish(ctx, show, segments)
}

func TestReviewedScriptsSurviveFailedEditionWithoutBecomingPublic(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	importAll(t, db, source("a", "Atlas model release"), source("b", "Robotics navigation research"), source("c", "Chip manufacturing expansion"))
	cache := &failedPublicationStore{Store: db, fail: true}
	p.Store = cache
	writer := &generated{failAt: 4}
	p.Text = writer
	if _, err := prepareTestShow(p, ctx, 3); err == nil || len(cache.retained) != 2 || writer.calls != 6 {
		t.Fatalf("failed edition discarded reviewed work: retained=%d calls=%d err=%v", len(cache.retained), writer.calls, err)
	}
	for _, segment := range cache.retained {
		stored, err := db.CachedSegment(ctx, segment.CacheKey)
		if err != nil || domain.JSONHash(stored) != domain.JSONHash(segment) {
			t.Fatal("reviewed script was not persisted exactly", stored, err)
		}
		if _, err := db.Segment(ctx, segment.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("private script became listener-readable", err)
		}
		if _, err := db.LastPublishedSegment(ctx, segment.StoryID, p.Channel.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("private script advanced station coverage", err)
		}
	}
	if coverage, err := db.StoryCoverage(ctx); err != nil || len(coverage) != 0 {
		t.Fatal("private scripts leaked into the library", coverage, err)
	}
	if _, err := db.LatestShow(ctx, p.Channel.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("failed edition replaced shared playout", err)
	}
	cache.fail, writer.failAt = false, 0
	show, err := prepareTestShow(p, ctx, 3)
	if err != nil || len(show.Items) != 3 || writer.calls != 8 {
		t.Fatalf("retry paid again for privately retained work: calls=%d err=%v", writer.calls, err)
	}
	for _, segment := range cache.retained {
		published, err := db.Segment(ctx, segment.ID)
		if err != nil || domain.JSONHash(published) != domain.JSONHash(segment) {
			t.Fatal("publication changed the retained script", published, err)
		}
	}
}

func TestApprovedGeneratedDialogueAndCastValidation(t *testing.T) {
	db, p := setup(t)
	importAll(t, db, source("a", "A sourced report"))
	g := &generated{}
	p.Text = g
	show, err := prepareTestShow(p, context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	segment, _ := db.Segment(context.Background(), show.Items[0].SegmentID)
	if g.calls != 2 || segment.Review != "model-reviewed" {
		t.Fatal("generated dialogue skipped review")
	}
	segment.Turns[0].HostID = "made-up-host"
	if err := editorial.ValidateDialogue(segment.Turns, p.Channel.Hosts, segment.Sources); err == nil {
		t.Fatal("unknown cast accepted")
	}
}

func TestMemoryRespectsEvidenceTimeAndExcludesSelf(t *testing.T) {
	db, _ := setup(t)
	query := source("query", "Atlas model released for researchers")
	related := source("related", "Another laboratory benchmarks language model reasoning")
	future := source("future", "A future report on language models")
	importAll(t, db, query, related)
	if _, err := db.Import(context.Background(), []domain.Article{future}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(context.Background())
	var main domain.Story
	for _, s := range stories {
		if s.Title == query.Title {
			main = s
		}
	}
	memories, err := (editorial.LocalMemory{Reader: db}).Recall(context.Background(), providers.MemoryQuery{Story: main, At: now, Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(memories) != 1 || memories[0].Title != related.Title || len(memories[0].Sources) == 0 {
		t.Fatalf("recall leaked later evidence: %+v", memories)
	}
}
