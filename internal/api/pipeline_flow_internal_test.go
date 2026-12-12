package api

import (
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestFlowCountsOnlyThePeriodAndTheActorsScope(t *testing.T) {
	to := time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)
	from := to.Add(-pipelineFlowPeriod)
	at := func(record store.FlowRecord, when time.Time) store.FlowRecord { record.At = when; return record }
	catalog := func(key string) store.FlowRecord { return store.FlowRecord{Key: key, Title: "Story " + key} }
	foreign := store.FlowRecord{Key: "foreign", Scope: "someone-else"}
	sources := []domain.Source{
		{ID: "wire", Enabled: true}, {ID: "desk", Enabled: true}, {ID: "paused"},
		{ID: "theirs", OwnerID: "someone-else", Enabled: true}, {ID: "mine", OwnerID: "admin", Enabled: true},
	}
	activity := store.PipelineActivity{
		Fetches: []store.FlowRecord{
			at(catalog("wire"), from),                      // the period excludes its start
			at(catalog("wire"), from.Add(time.Nanosecond)), // and includes everything after it
			at(catalog("wire"), to),                        // a source counts once
			at(catalog("paused"), to),                      // only active sources count
			at(store.FlowRecord{Key: "theirs", Scope: "someone-else"}, to),
			at(store.FlowRecord{Key: "mine", Scope: "admin"}, to),
			at(catalog("desk"), to.Add(time.Second)), // after the period's end
		},
		Reports: []store.FlowRecord{
			at(catalog("r1"), to), at(catalog("r1"), to.Add(-time.Hour)), at(catalog("r2"), from.Add(time.Minute)),
			at(catalog("r3"), from), at(foreign, to),
		},
		StoryVersions: []store.FlowRecord{at(catalog("s1"), to), at(catalog("s1"), to.Add(-time.Minute)), at(foreign, to), at(catalog("s2"), from)},
		Segments: []store.FlowRecord{
			at(catalog("saved"), to.Add(-time.Hour)), at(catalog("old"), from), at(foreign, to),
		},
		Writing: []store.FlowRecord{
			at(catalog("saved"), to.Add(-time.Hour)),                          // saved at its start
			at(catalog("unfinished"), to.Add(-audio.SharedJobLimit)),          // the job limit has passed
			at(catalog("unfinished-earlier"), to.Add(-2*time.Hour)),           // listed newest first
			at(catalog("writing"), to.Add(-audio.SharedJobLimit+time.Second)), // still within its job
			at(catalog("old"), from),                                          // before the period
			at(foreign, to.Add(-time.Hour)),                                   // another owner's story
		},
	}
	got := flowOver(activity, sources, "admin", to)
	if !got.From.Equal(from) || !got.To.Equal(to) {
		t.Fatalf("period %s–%s", got.From, got.To)
	}
	want := flowView{SourcesChecked: 2, SourcesTotal: 3, Reports: 2, StoriesUpdated: 1, SegmentsMade: 1, SegmentsUnfinished: 2, SegmentsInProgress: 1}
	if got.SourcesChecked != want.SourcesChecked || got.SourcesTotal != want.SourcesTotal || got.Reports != want.Reports || got.StoriesUpdated != want.StoriesUpdated ||
		got.SegmentsMade != want.SegmentsMade || got.SegmentsUnfinished != want.SegmentsUnfinished || got.SegmentsInProgress != want.SegmentsInProgress {
		t.Fatalf("flow %+v, want %+v", got, want)
	}
	if len(got.UnfinishedSegments) != 2 || got.UnfinishedSegments[0].StoryID != "unfinished" || got.UnfinishedSegments[0].Title != "Story unfinished" || got.UnfinishedSegments[1].StoryID != "unfinished-earlier" {
		t.Fatalf("unfinished attempts %+v", got.UnfinishedSegments)
	}
	// A conversation saved for the story after an unfinished attempt resolves it.
	activity.Segments = append(activity.Segments, at(catalog("unfinished"), to.Add(-time.Minute)))
	if resolved := flowOver(activity, sources, "admin", to); resolved.SegmentsUnfinished != 1 || resolved.SegmentsMade != 2 {
		t.Fatalf("resolved flow %+v", resolved)
	}
	// Without an actor, owned feeds are never active or counted.
	if anonymous := flowOver(activity, sources, "", to); anonymous.SourcesTotal != 2 || anonymous.SourcesChecked != 1 {
		t.Fatalf("anonymous flow %+v", anonymous)
	}
}

func TestFlowListsAtMostTenUnfinishedAttempts(t *testing.T) {
	to := time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)
	activity := store.PipelineActivity{}
	for i := range 12 {
		activity.Writing = append(activity.Writing, store.FlowRecord{Key: "story", At: to.Add(-time.Duration(i+1) * time.Hour)})
	}
	got := flowOver(activity, nil, "", to)
	if got.SegmentsUnfinished != 12 || len(got.UnfinishedSegments) != maxUnfinishedSegments || !got.UnfinishedSegments[0].StartedAt.Equal(to.Add(-time.Hour)) {
		t.Fatalf("flow %+v", got)
	}
}
