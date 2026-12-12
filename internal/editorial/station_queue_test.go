package editorial

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestStationQueueReachUsesScopedNormalizedPublishers(t *testing.T) {
	for _, tc := range []struct {
		name       string
		publishers []string
		points     float64
		outlets    int
	}{
		// Authored/no-source candidates receive no reach points or penalty.
		{"no publishers", nil, 0, 0},
		{"blank publishers", []string{"", "  "}, 0, 0},
		{"one outlet", []string{"The Verge"}, 0, 1},
		// RSS and Bluesky reports already carry the connector's shared publisher identity.
		{"shared RSS and Bluesky outlet", []string{"The Verge", " the verge "}, 0, 1},
		{"two outlets", []string{"The Verge", "Independent Wire", "THE VERGE"}, 1, 2},
		{"four outlets", []string{"A", "B", "C", "D"}, 3, 4},
		{"reach cap", []string{"A", "B", "C", "D", "E"}, 3, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			story := domain.Story{Importance: .5}
			for _, publisher := range tc.publishers {
				story.Sources = append(story.Sources, domain.Article{Publisher: publisher})
			}
			selection := selectionFor(story, domain.DefaultChannel(), "new", 0, false)
			if selection.Score.Coverage != tc.points || len(selection.Publishers) != tc.outlets {
				t.Fatalf("reach=%g publishers=%v; want %g points for %d outlets", selection.Score.Coverage, selection.Publishers, tc.points, tc.outlets)
			}
		})
	}
}

func TestStationQueueFreshDecayAndBreaking(t *testing.T) {
	for _, tc := range []struct {
		name     string
		age      time.Duration
		breaking bool
		points   float64
	}{
		{"new", 0, false, 4},
		{"breaking", 0, true, 7},
		{"decay", 12 * time.Hour, false, 4 * math.Exp(-.5)},
		{"last fresh instant", domain.FreshWindow - time.Nanosecond, true, 4*math.Exp(-(domain.FreshWindow-time.Nanosecond).Hours()/24) + 3},
		{"exact boundary", domain.FreshWindow, true, 4 / math.E},
		{"older", 48 * time.Hour, true, 4 * math.Exp(-2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection := selectionFor(domain.Story{Importance: .5}, domain.DefaultChannel(), "new", tc.age.Hours(), tc.breaking)
			if math.Abs(selection.Score.Freshness-tc.points) > 1e-12 {
				t.Fatalf("freshness=%g, want %g", selection.Score.Freshness, tc.points)
			}
		})
	}
}

func TestStationQueueWorkedExamples(t *testing.T) {
	reader, producer, judge, at := readinessPoolFixture(t)
	channel := producer.SnapshotChannel()
	brief, _ := channel.EffectiveProducerBrief()
	brief.Airtime["politics"] = "deep"
	channel.ProducerBrief = &brief
	policy := channel.CurationSettings()
	policy.Diversity = "priority"
	channel.Curation = &policy
	producer.SetChannel(channel)
	// These are the specification's examples, before fit and owner publisher preference.
	// None declares breaking; its separate bonus is tested above.
	examples := []struct {
		title   string
		kind    string
		outlets int
		age     time.Duration
		score   float64
		older   bool
	}{
		{"Supreme Court ruling", "politics", 5, 3 * time.Hour, 10.5, false},
		{"Model launch", "launch", 2, time.Hour, 7.4, false},
		{"Funding round", "funding", 1, 30 * time.Minute, 6.5, false},
		{"Yesterday's big ruling, unheard", "politics", 6, 26 * time.Hour, 8.4, true},
		{"Conference promo", "event_promotion", 1, time.Hour, 0, false},
	}
	for _, example := range examples {
		story := readinessPoolStory(example.title, at.Add(-example.age))
		story.Title = example.title
		story.Sources = nil
		for i := range example.outlets {
			story.Sources = append(story.Sources, domain.Article{ID: domain.Hash(example.title, string(rune('A'+i))), Title: example.title, Publisher: string(rune('A' + i)), PublishedAt: story.LatestPublishedAt})
		}
		reader.stories = append(reader.stories, story)
		key, _, _ := storyJudgmentIdentity(channel, story, judge.Info())
		// A non-skip weight proves kind alone excludes event_promotion.
		reader.judgments[key] = domain.StoryJudgment{Fit: true, Weight: "segment", Kind: example.kind}
	}
	pool, err := producer.ListeningPool(context.Background(), "", false, at)
	if err != nil || len(pool) != 4 {
		t.Fatal("worked examples eligibility", pool, err)
	}
	selection := SelectListening(channel, pool, ListeningOptions{RankForProduction: true}, at)
	for _, candidate := range append([]ListeningCandidate{*selection.Selected}, selection.Upcoming...) {
		for _, example := range examples {
			if candidate.Title != example.title {
				continue
			}
			score := candidate.Selection.Score
			points := score.Total - score.Relevance - score.SourcePreference
			if math.Round(points*10)/10 != example.score {
				t.Fatalf("%s: score %g rounds to %g, want %g", example.title, points, math.Round(points*10)/10, example.score)
			}
			var wire map[string]any
			raw, _ := json.Marshal(candidate)
			if err := json.Unmarshal(raw, &wire); err != nil || (wire["older"] == true) != example.older {
				t.Fatalf("%s: older=%v want %v: %v", example.title, wire["older"], example.older, err)
			}
		}
	}
	if judge.calls != 0 {
		t.Fatal("ranking dispatched the judge")
	}
}

func TestStationQueueSavedKindControlsPointsAndExclusion(t *testing.T) {
	for _, tc := range []struct {
		name       string
		judgment   *domain.StoryJudgment
		treatment  string
		override   bool
		importance float64
		points     float64
		excluded   bool
	}{
		{"unjudged", nil, "", false, .5, 2, false},
		{"mention weight research kind", &domain.StoryJudgment{Fit: true, Weight: "mention", Kind: "research"}, "", false, .5, 2.6, false},
		{"segment weight research kind", &domain.StoryJudgment{Fit: true, Weight: "segment", Kind: "research"}, "", false, .5, 2.6, false},
		{"deep weight research kind", &domain.StoryJudgment{Fit: true, Weight: "deep", Kind: "research"}, "", false, .5, 2.6, false},
		{"owner deep", &domain.StoryJudgment{Fit: true, Weight: "mention", Kind: "research"}, "deep", false, .5, 4, false},
		{"owner producer", &domain.StoryJudgment{Fit: true, Weight: "deep", Kind: "research"}, "producer", false, .5, 2.6, false},
		{"owner skip", &domain.StoryJudgment{Fit: true, Weight: "deep", Kind: "research"}, "skip", false, .5, 0, true},
		{"judge skip", &domain.StoryJudgment{Fit: true, Weight: "skip", Kind: "research"}, "deep", false, .5, 0, true},
		{"off topic", &domain.StoryJudgment{Fit: false, Weight: "segment", Kind: "research"}, "", false, .5, 0, true},
		{"built-in skip", &domain.StoryJudgment{Fit: true, Weight: "deep", Kind: "event_promotion"}, "", false, .5, 0, true},
		{"explicit editorial override", &domain.StoryJudgment{Fit: true, Weight: "mention", Kind: "research"}, "deep", true, .5, 2, false},
		{"legacy editorial override", &domain.StoryJudgment{Fit: true, Weight: "mention", Kind: "research"}, "deep", false, .8, 3.2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, producer, judge, at := readinessPoolFixture(t)
			channel := producer.SnapshotChannel()
			brief, _ := channel.EffectiveProducerBrief()
			if tc.treatment != "" {
				brief.Airtime["research"] = tc.treatment
			}
			channel.ProducerBrief = &brief
			producer.SetChannel(channel)
			story := readinessPoolStory("story", at.Add(-time.Hour))
			story.Importance, story.EditorialOverride = tc.importance, tc.override
			reader.stories = []domain.Story{story}
			if tc.judgment != nil {
				key, _, _ := storyJudgmentIdentity(channel, story, judge.Info())
				reader.judgments[key] = *tc.judgment
			}
			before := domain.JSONHash(reader.judgments)
			pool, err := producer.ListeningPool(context.Background(), "", false, at)
			if err != nil || len(pool) != map[bool]int{true: 0, false: 1}[tc.excluded] {
				t.Fatal("kind eligibility", pool, err)
			}
			if !tc.excluded && pool[0].Selection.Score.Importance != tc.points {
				t.Fatalf("importance %g want %g", pool[0].Selection.Score.Importance, tc.points)
			}
			preview, err := producer.Preview(context.Background())
			if err != nil || preview.Excluded.Judged != map[bool]int{true: 1, false: 0}[tc.excluded] {
				t.Fatal("preview eligibility diverged from listening", preview, err)
			}
			if tc.judgment != nil && (len(preview.Judgments) != 1 || preview.Judgments[0].Excluded != tc.excluded) {
				t.Fatal("preview judgment exclusion disagreed with its candidate set", preview.Judgments)
			}
			if judge.calls != 0 || domain.JSONHash(reader.judgments) != before || StoryJudgePromptVersion != "station-story-judge-v6" {
				t.Fatal("ranking changed or regenerated the saved judge contract")
			}
		})
	}
}

func TestStationQueueListeningUsesImmutableCoverageAge(t *testing.T) {
	reader, producer, _, at := readinessPoolFixture(t)
	story := readinessPoolStory("corroborated", at.Add(-time.Hour))
	previous := domain.Segment{ID: "prior", StoryID: story.ID, Mode: "new", Sources: story.Sources}
	coverage := domain.AutomaticCoverage(producer.SnapshotChannel().ID, story.ID, "new", nil, at.Add(-26*time.Hour))
	reader.stories = []domain.Story{story}
	reader.previous[story.ID], reader.coverage[previous.ID] = previous, coverage
	pool, err := producer.ListeningPool(context.Background(), "", false, at)
	if err != nil || len(pool) != 1 {
		t.Fatal("coverage fixture", pool, err)
	}
	score := pool[0].Selection
	if score.AgeHours != 26 || math.Abs(score.Score.Freshness-4*math.Exp(-26.0/24)) > 1e-12 || pool[0].CoverageID != coverage.CoverageID {
		t.Fatal("newer reporting refreshed unchanged immutable coverage", pool[0])
	}
	preview, err := producer.Preview(context.Background())
	if err != nil || len(preview.Items) != 1 {
		t.Fatal("preview coverage fixture", preview, err)
	}
	listening := SelectListening(producer.SnapshotChannel(), pool, ListeningOptions{}, at)
	if listening.Selected == nil || preview.Items[0].Selection.AgeHours != listening.Selected.Selection.AgeHours || preview.Items[0].Selection.Score.Freshness != listening.Selected.Selection.Score.Freshness {
		t.Fatalf("same coverage has different Preview/listening freshness: preview=%+v listening=%+v", preview.Items[0].Selection, listening.Selected)
	}
}

func TestStationQueueCoverageAgePreservesReportAgeEligibility(t *testing.T) {
	reader, producer, _, at := readinessPoolFixture(t)
	channel := producer.SnapshotChannel()
	policy := channel.CurationSettings()
	policy.MaxAgeHours = 24
	channel.Curation = &policy
	producer.SetChannel(channel)
	for _, tc := range []struct {
		id          string
		reportAge   time.Duration
		coverageAge time.Duration
	}{
		{"recent-report-old-coverage", time.Hour, 26 * time.Hour},
		{"old-report-recent-coverage", 25 * time.Hour, time.Hour},
	} {
		story := readinessPoolStory(tc.id, at.Add(-tc.reportAge))
		previous := domain.Segment{ID: "prior-" + tc.id, StoryID: story.ID, Mode: "new", Sources: story.Sources}
		reader.stories = append(reader.stories, story)
		reader.previous[story.ID] = previous
		reader.coverage[previous.ID] = domain.AutomaticCoverage(channel.ID, story.ID, "new", nil, at.Add(-tc.coverageAge))
	}
	preview, err := producer.Preview(context.Background())
	if err != nil || preview.Excluded.TooOld != 1 || len(preview.Items) != 1 || preview.Items[0].StoryID != "recent-report-old-coverage" || preview.Items[0].Selection.AgeHours != 26 {
		t.Fatalf("coverage scoring changed the report-clock max_age_hours cutoff: %+v %v", preview, err)
	}
}

func TestStationQueueOlderIsOptionalAndUsesExactBoundary(t *testing.T) {
	at := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		first time.Time
		older bool
	}{
		{"fresh", at.Add(-domain.FreshWindow + time.Nanosecond), false},
		{"boundary", at.Add(-domain.FreshWindow), true},
		{"older", at.Add(-48 * time.Hour), true},
		{"unknown", time.Time{}, false},
		{"future", at.Add(time.Hour), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := ListeningCandidate{CoverageID: "coverage", StoryID: "story", FirstEligibleAt: tc.first, ScriptReady: true, AudioReady: true, Story: domain.Story{ID: "story"}}
			selection := SelectListening(domain.DefaultChannel(), []ListeningCandidate{candidate}, ListeningOptions{}, at)
			raw, err := json.Marshal(selection.Selected)
			var wire map[string]any
			if err != nil || json.Unmarshal(raw, &wire) != nil {
				t.Fatal("candidate wire", string(raw), err)
			}
			older, exists := wire["older"]
			if exists != tc.older || exists && older != true || selection.PolicyVersion != "station-unheard-v3-scored" {
				t.Fatal("older/policy response", string(raw), selection.PolicyVersion)
			}
		})
	}
}

func TestStationQueuePreparedSnapshotUsesSelectionAgeProjection(t *testing.T) {
	at := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		first time.Time
	}{
		{"fresh", at.Add(-domain.FreshWindow + time.Nanosecond)},
		{"boundary", at.Add(-domain.FreshWindow)},
		{"older", at.Add(-48 * time.Hour)},
		{"unknown", time.Time{}},
		{"future", at.Add(time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := domain.DefaultChannel()
			coverage := domain.AutomaticCoverage(channel.ID, "story", "new", nil, tc.first)
			coverage.SegmentID, coverage.PublicationID = "segment", "publication"
			segment := domain.Segment{ID: "segment", StoryID: "story"}
			show := domain.Show{ChannelID: channel.ID, CreatedAt: at, Items: []domain.ShowItem{{SegmentID: segment.ID, Coverage: &coverage}}}
			prepared, err := ListeningPreparedFromSnapshot(show, segment, domain.Story{ID: "story"})
			if err != nil {
				t.Fatal(err)
			}
			selected := SelectListening(channel, []ListeningCandidate{prepared.Candidate}, ListeningOptions{}, at).Selected
			if selected == nil || prepared.Candidate.Older != selected.Older || prepared.Candidate.Selection.AgeHours != selected.Selection.AgeHours || prepared.Candidate.Selection.Score.Freshness != selected.Selection.Score.Freshness {
				t.Fatalf("snapshot candidate disagrees with selection age: prepared=%+v selected=%+v", prepared.Candidate, selected)
			}
			if !reflect.DeepEqual(prepared.Show, show) {
				t.Fatal("response projection changed the immutable show")
			}
		})
	}
}

func TestStationQueueScoredOrderIsSharedWithReadiness(t *testing.T) {
	at := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	channel := domain.DefaultChannel()
	policy := channel.CurationSettings()
	policy.Diversity = "priority"
	channel.Curation = &policy
	var pool []ListeningCandidate
	for _, tc := range []struct {
		id         string
		age        time.Duration
		importance float64
		outlets    int
		breaking   bool
	}{
		{"older-big-ruling", 26 * time.Hour, 1, 6, false},
		{"fresh-breaking-mention", time.Hour, .25, 1, true},
		{"fresh-mention", time.Hour, .25, 1, false},
		{"arrived-old-mention", 48 * time.Hour, .25, 1, false},
	} {
		story := domain.Story{ID: tc.id, Importance: tc.importance, EditorialOverride: true}
		for i := range tc.outlets {
			story.Sources = append(story.Sources, domain.Article{Publisher: string(rune('A' + i))})
		}
		pool = append(pool, ListeningCandidate{CoverageID: tc.id, StoryID: tc.id, FirstEligibleAt: at.Add(-tc.age), Breaking: tc.breaking, Story: story, ScriptReady: true, AudioReady: true, Selection: selectionFor(story, channel, "new", tc.age.Hours(), tc.breaking)})
	}
	complete := true
	options := ListeningOptions{KnownCoverageIDs: []string{pool[0].CoverageID, pool[1].CoverageID, pool[2].CoverageID}, BaselineComplete: &complete}
	before := domain.JSONHash(pool)
	listener := SelectListening(channel, pool, options, at)
	options.RankForProduction = true
	readiness := SelectListening(channel, pool, options, at)
	ids := func(selection ListeningSelection) []string {
		values := []string{selection.Selected.CoverageID}
		for _, candidate := range selection.Upcoming {
			values = append(values, candidate.CoverageID)
		}
		return values
	}
	want := []string{"older-big-ruling", "fresh-breaking-mention", "fresh-mention", "arrived-old-mention"}
	if !reflect.DeepEqual(ids(listener), want) || !reflect.DeepEqual(ids(readiness), want) || listener.IncomingCount == nil || *listener.IncomingCount != 1 || before != domain.JSONHash(pool) {
		t.Fatal("score/ready/readiness order or arrival telemetry diverged", ids(listener), ids(readiness), listener.IncomingCount)
	}
	for i, candidate := range append([]ListeningCandidate{*listener.Selected}, listener.Upcoming...) {
		production := append([]ListeningCandidate{*readiness.Selected}, readiness.Upcoming...)[i]
		if candidate.Selection.Score != production.Selection.Score || candidate.Selection.Score.Mode != 0 {
			t.Fatal("listener and readiness used different scoring", candidate, production)
		}
	}
}
