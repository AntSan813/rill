package api

import (
	"net/http"
	"sort"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

// pipelineFlowPeriod is the window the administrator's Pipeline flow covers.
const pipelineFlowPeriod = 24 * time.Hour

// maxUnfinishedSegments bounds the attempts listed for follow-up; the count is exact.
const maxUnfinishedSegments = 10

type unfinishedSegment struct {
	StoryID   string    `json:"story_id"`
	Title     string    `json:"title"`
	StartedAt time.Time `json:"started_at"`
}

// flowView counts what moved through the pipeline in one period. The
// period excludes its start and includes its end.
type flowView struct {
	From               time.Time           `json:"from"`
	To                 time.Time           `json:"to"`
	SourcesChecked     int                 `json:"sources_checked"`
	SourcesTotal       int                 `json:"sources_total"`
	Reports            int                 `json:"reports"`
	StoriesUpdated     int                 `json:"stories_updated"`
	SegmentsMade       int                 `json:"segments_made"`
	SegmentsUnfinished int                 `json:"segments_unfinished"`
	SegmentsInProgress int                 `json:"segments_in_progress"`
	UnfinishedSegments []unfinishedSegment `json:"unfinished_segments"`
}

// pipelineFlow is a read-only administrator view; it never calls a provider.
func (s *Server) pipelineFlow(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	actor = requestActor(r)
	to := s.now()
	activity, err := s.Store.PipelineActivity(r.Context(), to.Add(-pipelineFlowPeriod))
	if err != nil {
		s.fail(w, err)
		return
	}
	sources, err := s.Store.Sources(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, flowOver(activity, sources, actor, to))
}

// flowOver applies the same owner scoping as the pipeline snapshot: another
// listener's own feeds and the reporting they acquired are never counted.
// A conversation attempt is unresolved when no conversation for its story was
// saved at or after its start; it didn't finish once the shared job limit passed.
// That includes canceled preparations: production records no per-attempt failure.
func flowOver(activity store.PipelineActivity, sources []domain.Source, actor string, to time.Time) flowView {
	from := to.Add(-pipelineFlowPeriod)
	value := flowView{From: from, To: to, UnfinishedSegments: []unfinishedSegment{}}
	within := func(at time.Time) bool { return at.After(from) && !at.After(to) }
	usable := func(record store.FlowRecord) bool { return domain.AcquisitionScopeUsable(record.Scope, actor) }
	active := map[string]bool{}
	for _, source := range sources {
		if source.Enabled && domain.SourceVisible(source, actor) {
			active[source.ID] = true
		}
	}
	value.SourcesTotal = len(active)
	distinct := func(records []store.FlowRecord, keep func(store.FlowRecord) bool) int {
		seen := map[string]bool{}
		for _, record := range records {
			if within(record.At) && usable(record) && keep(record) {
				seen[record.Key] = true
			}
		}
		return len(seen)
	}
	value.SourcesChecked = distinct(activity.Fetches, func(record store.FlowRecord) bool { return active[record.Key] })
	value.Reports = distinct(activity.Reports, func(store.FlowRecord) bool { return true })
	value.StoriesUpdated = distinct(activity.StoryVersions, func(store.FlowRecord) bool { return true })
	for _, segment := range activity.Segments {
		if within(segment.At) && usable(segment) {
			value.SegmentsMade++
		}
	}
	for _, attempt := range activity.Writing {
		if !within(attempt.At) || !usable(attempt) {
			continue
		}
		saved := false
		for _, segment := range activity.Segments {
			if segment.Key == attempt.Key && !segment.At.Before(attempt.At) && !segment.At.After(to) {
				saved = true
				break
			}
		}
		switch {
		case saved:
		case to.Sub(attempt.At) < audio.SharedJobLimit:
			value.SegmentsInProgress++
		default:
			value.SegmentsUnfinished++
			value.UnfinishedSegments = append(value.UnfinishedSegments, unfinishedSegment{StoryID: attempt.Key, Title: attempt.Title, StartedAt: attempt.At})
		}
	}
	sort.SliceStable(value.UnfinishedSegments, func(i, j int) bool {
		return value.UnfinishedSegments[i].StartedAt.After(value.UnfinishedSegments[j].StartedAt)
	})
	value.UnfinishedSegments = value.UnfinishedSegments[:min(len(value.UnfinishedSegments), maxUnfinishedSegments)]
	return value
}
