package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type readinessPoolStore struct {
	*store.Store
	stories          []domain.Story
	judgments        map[string]domain.StoryJudgment
	historyReads     []string
	scopedStories    int
	previous         map[string]domain.Segment
	coverage         map[string]domain.StationCoverage
	frames           []domain.FrameTarget
	removeSource     bool
	publicationReads int
}

func (s *readinessPoolStore) StationPublications(context.Context, string) ([]domain.Publication, error) {
	s.publicationReads++
	return nil, errors.New("authored fixture has no background judgment")
}

func (s *readinessPoolStore) Stories(context.Context) ([]domain.Story, error) { return s.stories, nil }
func (s *readinessPoolStore) PreparationStories(context.Context, time.Time, time.Time, []string) ([]domain.Story, error) {
	return s.stories, nil
}
func (s *readinessPoolStore) Story(_ context.Context, id string) (domain.Story, error) {
	for _, story := range s.stories {
		if story.ID == id {
			return story, nil
		}
	}
	return domain.Story{}, store.ErrNotFound
}
func (s *readinessPoolStore) ScopeStories(_ context.Context, _ domain.Channel, values []domain.Story) ([]domain.Story, error) {
	s.scopedStories += len(values)
	if s.removeSource {
		return nil, nil
	}
	return values, nil
}
func (s *readinessPoolStore) LastPublishedSegment(_ context.Context, story, _ string) (domain.Segment, error) {
	s.historyReads = append(s.historyReads, story)
	if previous, ok := s.previous[story]; ok {
		return previous, nil
	}
	return domain.Segment{}, store.ErrNotFound
}
func (s *readinessPoolStore) StationCoverage(_ context.Context, _, segment string) (domain.StationCoverage, error) {
	if coverage, ok := s.coverage[segment]; ok {
		return coverage, nil
	}
	return domain.StationCoverage{}, store.ErrNotFound
}
func (s *readinessPoolStore) FrameTargets(context.Context, string) ([]domain.FrameTarget, error) {
	return s.frames, nil
}
func (s *readinessPoolStore) StoryJudgment(_ context.Context, key string) (domain.StoryJudgment, error) {
	value, ok := s.judgments[key]
	if !ok {
		return value, store.ErrNotFound
	}
	return value, nil
}
func (s *readinessPoolStore) ClaimStoryJudgment(context.Context, domain.Channel, string, string, string, bool) (bool, error) {
	return true, nil
}
func (s *readinessPoolStore) SaveStoryJudgment(_ context.Context, _ domain.Channel, _, _ string, _ bool, value domain.StoryJudgment) error {
	s.judgments[value.CacheKey] = value
	return nil
}
func (s *readinessPoolStore) ReleaseUnchargedStoryJudgment(context.Context, string, string, string) error {
	return nil
}

type readinessPoolJudge struct{ calls int }

func (*readinessPoolJudge) Info() providers.Info {
	return providers.Info{Name: "readiness-fixture", Mode: "generated", Model: "local"}
}
func (p *readinessPoolJudge) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	p.calls++
	return json.RawMessage(`{"fit":true,"weight":"segment","kind":"news","reason":"A substantive local fixture."}`), nil
}

func readinessPoolFixture(t *testing.T) (*readinessPoolStore, *Producer, *readinessPoolJudge, time.Time) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "readiness.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	channel, err := db.EnsureChannel(context.Background(), domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	reader := &readinessPoolStore{Store: db, judgments: map[string]domain.StoryJudgment{}, previous: map[string]domain.Segment{}, coverage: map[string]domain.StationCoverage{}}
	judge := &readinessPoolJudge{}
	producer := &Producer{Store: reader, Text: providers.Preview{}, Channel: channel, Now: func() time.Time { return at }, JudgeTextProvider: func(context.Context) providers.TextProvider { return judge }}
	return reader, producer, judge, at
}

func readinessPoolStory(id string, at time.Time) domain.Story {
	return domain.Story{ID: id, Title: "AI report " + id, Summary: "A distinct reported development.", Importance: .5, Labels: []string{"AI"}, LatestPublishedAt: at, FirstSeen: at, Sources: []domain.Article{{ID: "report-" + id, Title: "AI report " + id, Excerpt: "A distinct reported development.", Publisher: "Fixture", PublishedAt: at}}}
}

func TestReadinessPoolBoundsHistoryReadsBeforeScoping(t *testing.T) {
	reader, producer, judge, at := readinessPoolFixture(t)
	for i := range 1500 {
		reader.stories = append(reader.stories, readinessPoolStory(fmt.Sprint(i), at.Add(-2*domain.FreshWindow)))
	}
	fresh := readinessPoolStory("fresh", at.Add(-time.Hour))
	reader.stories = append(reader.stories, fresh, readinessPoolStory("boundary", at.Add(-domain.FreshWindow)))
	key, _, _ := storyJudgmentIdentity(producer.SnapshotChannel(), fresh, judge.Info())
	reader.judgments[key] = domain.StoryJudgment{Fit: true, Weight: "segment"}
	started := time.Now()
	pool, err := producer.ReadinessPool(context.Background(), "", false, at, nil)
	elapsed := time.Since(started)
	if err != nil || len(pool) != 1 || pool[0].StoryID != fresh.ID {
		t.Fatal("fresh approved story was not the readiness pool", pool, err)
	}
	if len(reader.historyReads) != 1 || reader.historyReads[0] != fresh.ID || reader.scopedStories != 1 || judge.calls != 0 {
		t.Fatal("old stories reached per-story history, source scoping or provider dispatch", reader.historyReads, reader.scopedStories, judge.calls)
	}
	t.Logf("readiness projection with 1500 stale stories: %s", elapsed)
	if elapsed >= time.Second {
		t.Fatalf("readiness projection exceeded one second: %s", elapsed)
	}
}

func TestReadinessPoolDoesNotAutomaticallyVoiceAuthoredPublications(t *testing.T) {
	reader, producer, _, at := readinessPoolFixture(t)
	channel := producer.SnapshotChannel()
	channel.PublicationMode = domain.PublicationManual
	producer.SetChannel(channel)
	pool, err := producer.ReadinessPool(context.Background(), "", false, at, nil)
	if err != nil || len(pool) != 0 || reader.publicationReads != 0 {
		t.Fatal("manual publications entered unjudged preparation", pool, reader.publicationReads, err)
	}
	if _, err := producer.ListeningPool(context.Background(), "", false, at); err == nil || reader.publicationReads != 1 {
		t.Fatal("ordinary manual publication reads changed", reader.publicationReads, err)
	}
}

func TestReadinessPoolRequiresApprovalAndExactFreshCoverage(t *testing.T) {
	reader, producer, judge, at := readinessPoolFixture(t)
	for _, id := range []string{"approved", "unjudged", "skip-override", "unfit-override", "old-coverage"} {
		story := readinessPoolStory(id, at.Add(-time.Hour))
		if id == "skip-override" || id == "unfit-override" {
			story.EditorialOverride = true
		}
		reader.stories = append(reader.stories, story)
		if id == "unjudged" {
			continue
		}
		key, _, _ := storyJudgmentIdentity(producer.SnapshotChannel(), story, judge.Info())
		reader.judgments[key] = domain.StoryJudgment{Fit: id != "unfit-override", Weight: "segment"}
		if id == "skip-override" {
			reader.judgments[key] = domain.StoryJudgment{Fit: true, Weight: "skip"}
		}
		if id == "old-coverage" {
			segment := domain.Segment{ID: "old-segment", StoryID: story.ID, Mode: "new", Sources: story.Sources}
			reader.previous[story.ID] = segment
			reader.coverage[segment.ID] = domain.AutomaticCoverage(producer.SnapshotChannel().ID, story.ID, "new", nil, at.Add(-2*domain.FreshWindow))
		}
	}
	pool, err := producer.ReadinessPool(context.Background(), "", false, at, nil)
	if err != nil || len(pool) != 1 || pool[0].StoryID != "approved" || judge.calls != 0 {
		t.Fatal("optional preparation admitted missing/rejected advice or stale immutable coverage", pool, err, judge.calls)
	}
	// Ordinary listening retains its permissive judge behavior and older pool.
	ordinary, err := producer.ListeningPool(context.Background(), "", false, at)
	if err != nil || len(ordinary) != len(reader.stories) {
		t.Fatal("readiness changed the ordinary listener contract", ordinary, err)
	}
	heard := map[string]bool{pool[0].CoverageID: true}
	pool, err = producer.ReadinessPool(context.Background(), "", false, at, heard)
	if err != nil || len(pool) != 0 {
		t.Fatal("readiness ignored exact regular-heard coverage", pool, err)
	}
}

func TestReadinessJudgeFiltersFirstSeenBeforeHistoryReads(t *testing.T) {
	reader, producer, judge, at := readinessPoolFixture(t)
	for i := range 1500 {
		story := readinessPoolStory(fmt.Sprint(i), at.Add(-time.Hour))
		story.FirstSeen = at.Add(-2 * JudgeWindow)
		reader.stories = append(reader.stories, story)
	}
	fresh := readinessPoolStory("new-judge", at.Add(-time.Hour))
	reader.stories = append(reader.stories, fresh)
	// Judging must retain its 48h window even if called from readiness context.
	ctx := WithReadinessWindow(usage.WithBackground(context.Background()))
	count, err := producer.JudgeNewStories(ctx, "", false, 20, func(context.Context) error { return nil })
	if err != nil || count != 1 || judge.calls != 1 || len(reader.historyReads) != 1 || reader.historyReads[0] != fresh.ID || reader.scopedStories != 1 {
		t.Fatal("background judging read history outside its bounded first-seen window", count, judge.calls, reader.historyReads, reader.scopedStories, err)
	}
}

func TestReadinessIdleRecordingRetainsDevelopmentButEnforcesSourceAccess(t *testing.T) {
	reader, producer, _, at := readinessPoolFixture(t)
	story := readinessPoolStory("changed", at)
	previous := domain.Segment{ID: "prior", StoryID: story.ID, Mode: "new", Review: "model-reviewed", Sources: story.Sources}
	story.Sources = append(append([]domain.Article(nil), story.Sources...), domain.Article{ID: "new-report", Title: "A changed deployment", Excerpt: "The service is now generally available.", PublishedAt: at})
	usable, err := producer.ReadinessRecordingUsable(context.Background(), story, previous)
	if err != nil || !usable {
		t.Fatal("idle station lost an authorized immutable recording after a development", usable, err)
	}
	story.Origin = domain.OriginFrame
	previous.Origin = domain.OriginFrame
	usable, err = producer.ReadinessRecordingUsable(context.Background(), story, previous)
	if err != nil || !usable {
		t.Fatal("idle grouped development lost its authorized recording", usable, err)
	}
	reader.removeSource = true
	usable, err = producer.ReadinessRecordingUsable(context.Background(), story, previous)
	if err != nil || usable {
		t.Fatal("idle readiness retained a revoked source", usable, err)
	}
	reader.removeSource = false
	previous.Review = "preview"
	usable, err = producer.ReadinessRecordingUsable(context.Background(), story, previous)
	if err != nil || usable {
		t.Fatal("preview script counted as an idle recording", usable, err)
	}
}

func TestReadinessPoolIncludesFreshApprovedFrameWithOlderMembers(t *testing.T) {
	reader, producer, judge, at := readinessPoolFixture(t)
	member := readinessPoolStory("old-member", at.Add(-2*domain.FreshWindow))
	member.Version = 1
	reader.stories = []domain.Story{member, readinessPoolStory("unrelated-old", at.Add(-3*domain.FreshWindow))}
	station := producer.SnapshotChannel().ID
	reader.frames = []domain.FrameTarget{{
		Frame:    domain.StoryFrame{ID: "approved-frame", StationID: station, Question: "How do the reported controls compare?", Members: []domain.FrameMember{{StoryID: member.ID, Development: member.Development(), EvidenceRevision: member.Version, ReportIDs: []string{member.Sources[0].ID}, Relationship: "Approved control comparison"}}},
		Coverage: domain.CoverageKey{StationID: station, StoryID: "approved-frame", Development: 1}, Sequence: 1,
		Story:           domain.Story{ID: "approved-frame", Origin: domain.OriginFrame, Labels: []string{"AI"}, Title: "Approved comparison", Sources: member.Sources, LatestPublishedAt: at},
		FirstEligibleAt: at, ApprovedAt: at, DevelopmentID: "approved-development", EvidenceHash: "approved-evidence", PromisedPoints: []string{"Current comparison"}, OrientationPoints: []string{"Original question"},
	}}
	pool, err := producer.ReadinessPool(context.Background(), "", false, at, nil)
	if err != nil || len(pool) != 1 || pool[0].StoryID != "approved-frame" || pool[0].Origin != domain.OriginFrame {
		t.Fatal("fresh approved frame was hidden by its older source members", pool, err)
	}
	if len(reader.historyReads) != 1 || reader.historyReads[0] != member.ID || judge.calls != 0 {
		t.Fatal("frame inclusion read unrelated old stories or called a provider", reader.historyReads, judge.calls)
	}
}

func TestReadinessProductionRankingRetainsEntireMargin(t *testing.T) {
	channel := domain.DefaultChannel()
	policy := channel.CurationSettings()
	policy.StoriesPerShow = 3
	channel.Curation = &policy
	at := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	var pool []ListeningCandidate
	for i := range 12 {
		story := readinessPoolStory(fmt.Sprint(i), at.Add(-time.Hour))
		coverage := domain.AutomaticCoverage(channel.ID, story.ID, "new", nil, story.LatestPublishedAt)
		pool = append(pool, ListeningCandidate{Coverage: coverage.Coverage, CoverageID: coverage.CoverageID, StoryID: story.ID, Story: story, FirstEligibleAt: coverage.FirstEligibleAt, Selection: domain.Selection{Score: domain.SelectionScore{Importance: float64(12 - i)}}})
	}
	selection := SelectListening(channel, pool, ListeningOptions{RankForProduction: true}, at)
	if selection.Selected == nil || len(selection.Upcoming)+1 != len(pool) {
		t.Fatal("listener display batch truncated the background 2N candidate margin", selection)
	}
	ordinary := SelectListening(channel, pool, ListeningOptions{}, at)
	if ordinary.Selected == nil || len(ordinary.Upcoming)+1 != policy.StoriesPerShow {
		t.Fatal("background ranking changed the ordinary display batch", ordinary)
	}
}
