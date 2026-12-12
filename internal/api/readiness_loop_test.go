package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
)

func developerReadinessFixture(t testing.TB, count int, databasePath ...string) (*Server, *developerPreparationWriter, *developerPreparationSpeech) {
	t.Helper()
	s, writer, speech := developerPreparationFixture(t, databasePath...)
	ctx := context.Background()
	readiness, err := s.Store.StationReadiness(ctx, s.Producer.SnapshotChannel().ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.SaveReadinessRevision(ctx, s.Producer.SnapshotChannel().ID, readiness.Revision, domain.DefaultReadinessSettings(), store.ReadinessRevision{SavedAt: developerPreparationAt, SavedBy: "fixture", Origin: "owner"}); err != nil {
		t.Fatal(err)
	}
	judge := &developerStoryJudge{answer: `{"fit":true,"weight":"segment","kind":"news","reason":"A substantive fictional report."}`}
	s.Producer.JudgeTextProvider = func(context.Context) providers.TextProvider { return judge }
	policy, err := s.Store.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Stopped = false
	policy.Weekly = &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 10_000_000, SharedMicroUSD: 5_000_000, Stations: []usage.WeeklyStationLimit{{StationID: "ai-tech", AdminMicroUSD: 10_000_000}}}
	if _, err := s.Store.SaveProductionPolicyAt(ctx, policy, policy.Version, developerPreparationAt); err != nil {
		t.Fatal(err)
	}
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-time.Minute), 500)
	// Keep an audible session open to exercise immediate refill rather than
	// the deliberately slower idle cadence.
	input := store.ListeningHeartbeat{StationID: &channel.ID, Segments: []store.ListeningSegment{{SegmentID: "played-" + channel.ID}}}
	if _, err := s.Store.RecordListening(ctx, "fixture-listener", "active", input, developerPreparationAt.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	input.ListenedMS = 500
	input.Segments[0].ListenedMS = 500
	if _, err := s.Store.RecordListening(ctx, "fixture-listener", "active", input, developerPreparationAt); err != nil {
		t.Fatal(err)
	}
	for i := 2; i < count; i++ {
		if _, err := s.Store.Import(ctx, []domain.Article{{URL: fmt.Sprintf("https://fixture.example/ready-%d", i), Publisher: "Fixture", Title: fmt.Sprintf("AI readiness experiment %d", i), Excerpt: "A distinct fictional experiment reports a measured result.", PublishedAt: developerPreparationAt.Add(-time.Duration(i+1) * time.Minute)}}, developerPreparationAt); err != nil {
			t.Fatal(err)
		}
	}
	developerSetPreparation(t, s, "ahead_of_time")
	return s, writer, speech
}

func TestReadinessLoopCountsDisjointBackgroundAndListenerWork(t *testing.T) {
	s, writer, _ := developerReadinessFixture(t, 6)
	s.Workflows = developerJudgeWorkflows{}
	ctx := context.Background()
	if _, err := s.Producer.JudgeNewStories(editorial.WithStoryJudgePass(usage.WithBackground(ctx)), "", false, 20, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	state, err := s.readinessPolicyState(ctx, "ai-tech", s.now())
	if err != nil {
		t.Fatal(err)
	}
	pool, _, _, err := s.readinessCandidates(ctx, s.Producer, state, "")
	if err != nil || len(pool) < 3 {
		t.Fatal(pool, err)
	}
	for i := range 2 {
		if _, _, err := s.Store.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: fmt.Sprintf("outside-pool-%d", i), Kind: "station_preparation", StationID: "ai-tech", ResourceID: fmt.Sprintf("older-story-%d", i), SettingsVersion: s.Producer.SnapshotChannel().SettingsVersion, Background: true, CreatedAt: time.Now().UTC(), Deadline: time.Now().UTC().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.startStationWorkflow(ctx, s.Producer, pool[0], "", false); err != nil {
		t.Fatal(err)
	}
	s.prepareDeveloperStories(ctx)
	operations, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now())
	if err != nil || len(operations) != 3 || writer.writes.Load() != 0 {
		t.Fatal("disjoint work was undercounted", len(operations), err)
	}
}

type readinessFailingWriter struct{ *developerPreparationWriter }

func (p readinessFailingWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	if request.Task == "dialogue" {
		p.writes.Add(1)
		return nil, errors.New("local fixture transport failed")
	}
	return p.developerPreparationWriter.GenerateJSON(ctx, request)
}

func TestReadinessLegacyFailedStartsRemainAudited(t *testing.T) {
	s, writer, _ := developerReadinessFixture(t, 4)
	s.Producer.Text = readinessFailingWriter{writer}
	s.prepareDeveloperStories(context.Background())
	records, err := s.Store.ReadinessPreparations(context.Background(), "ai-tech")
	if err != nil || len(records) != 4 || writer.writes.Load() != 4 {
		t.Fatal("failed starts disappeared", len(records), writer.writes.Load(), err)
	}
}

func TestReadinessPreemptedRecordingRedeliveryRetainsTerminalReceipt(t *testing.T) {
	s, _, _ := developerReadinessFixture(t, 3)
	s.Workflows = developerJudgeWorkflows{}
	ctx := context.Background()
	s.prepareDeveloperStories(ctx)
	operations, _ := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now())
	if len(operations) == 0 {
		t.Fatal("missing optional operation")
	}
	operation := operations[0]
	if closed, err := s.Store.PreemptBackgroundWorkflow(ctx, operation.ID, s.now()); err != nil || !closed {
		t.Fatal(closed, err)
	}
	result, err := s.recordWorkflowPublication(ctx, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	if err != nil || result.Code != "workflow_attempts_exhausted" {
		t.Fatal("recording redelivery lost terminal bridge", result, err)
	}
	result, err = s.finishProductionWorkflow(ctx, workflows.FinishRef{OperationRef: workflows.OperationRef{ID: operation.ID}, State: domain.WorkflowStatusExpired, Code: result.Code})
	if err != nil || result.State != domain.WorkflowStatusCanceled || result.Code != "background_preempted" {
		t.Fatal("finish changed terminal cancellation", result, err)
	}
}

func TestReadinessActivityWakesOnFirstHeartbeatAndCompletion(t *testing.T) {
	s, _, _ := developerReadinessFixture(t, 4)
	s.prepareDeveloperStories(context.Background())
	s.developerPreparationWake = make(chan struct{}, 8)
	input := store.ListeningHeartbeat{StationID: &s.Producer.Channel.ID, Segments: []store.ListeningSegment{{SegmentID: "played-ai-tech"}}}
	heartbeat := func() {
		raw, _ := json.Marshal(input)
		r := httptest.NewRequest("POST", "/heartbeat", bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.SetPathValue("id", "wake-listener")
		r.SetPathValue("session", "wake-session")
		w := httptest.NewRecorder()
		s.listeningHeartbeat(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	heartbeat()
	if len(s.developerPreparationWake) != 1 {
		t.Fatal("new session did not wake readiness")
	}
	<-s.developerPreparationWake
	heartbeat()
	if len(s.developerPreparationWake) != 0 {
		t.Fatal("heartbeat retry was treated as another new session")
	}
	state, _ := s.readinessPolicyState(context.Background(), "ai-tech", s.now())
	pool, _, _, err := s.readinessCandidates(context.Background(), s.Producer, state, "")
	if err != nil {
		t.Fatal(err)
	}
	var candidate editorial.ListeningCandidate
	for _, item := range pool {
		if item.AudioReady {
			candidate = item
			break
		}
	}
	raw, _ := json.Marshal(map[string]any{"completion_id": "wake-completion", "station_id": "ai-tech", "publication_id": candidate.PublicationID, "segment_id": candidate.SegmentID, "coverage": candidate.Coverage})
	r := httptest.NewRequest("POST", "/completed", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.SetPathValue("id", "wake-listener")
	w := httptest.NewRecorder()
	s.completed(w, r)
	if w.Code != 200 || len(s.developerPreparationWake) != 1 {
		t.Fatal("completion did not wake readiness", w.Code, w.Body.String())
	}
}

func TestReadinessIdleDevelopmentKeepsRecordingUntilListening(t *testing.T) {
	s, writer, _ := developerReadinessFixture(t, 2)
	ctx := context.Background()
	revision, _ := s.Store.StationReadiness(ctx, "ai-tech")
	target := 1
	if _, err := s.Store.SaveReadinessRevision(ctx, "ai-tech", revision.Revision, domain.ReadinessSettings{Preset: domain.ReadinessWhenListening, Customize: &domain.ReadinessCustomize{StoriesKeptReady: &target}}, store.ReadinessRevision{SavedAt: s.now(), SavedBy: "fixture", Origin: "owner"}); err != nil {
		t.Fatal(err)
	}
	s.prepareDeveloperStories(ctx)
	state, _ := s.readinessPolicyState(ctx, "ai-tech", s.now())
	pool, _, _, _ := s.readinessCandidates(ctx, s.Producer, state, "")
	var original editorial.ListeningCandidate
	for _, candidate := range pool {
		if candidate.AudioReady {
			original = candidate
			break
		}
	}
	at := developerPreparationAt.Add(5 * time.Minute)
	readinessBudgetSetClock(s, at)
	report := original.Story.Sources[0]
	report.Excerpt = "A new fictional deployment changes the measured result."
	report.PublishedAt = at
	if _, err := s.Store.Import(ctx, []domain.Article{report}, at); err != nil {
		t.Fatal(err)
	}
	s.prepareDeveloperStories(ctx)
	at = developerPreparationAt.Add(domain.IdleRefresh)
	readinessBudgetSetClock(s, at)
	s.prepareDeveloperStories(ctx)
	state, _ = s.readinessPolicyState(ctx, "ai-tech", s.now())
	_, ready, _, err := s.readinessCandidates(ctx, s.Producer, state, "")
	if err != nil || ready != 1 || writer.writes.Load() != 1 {
		t.Fatal("idle development repurchased recording", ready, writer.writes.Load(), err)
	}
	input := store.ListeningHeartbeat{StationID: &s.Producer.Channel.ID, ListenedMS: 1000, Segments: []store.ListeningSegment{{SegmentID: "played-ai-tech", ListenedMS: 1000}}}
	if _, err := s.Store.RecordListening(ctx, "fixture-listener", "active", input, at); err != nil {
		t.Fatal(err)
	}
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 2 {
		t.Fatal("active listener did not refresh development", writer.writes.Load())
	}
	unchanged, err := s.Store.Segment(ctx, original.SegmentID)
	if err != nil || unchanged.StoryVersion != original.Story.Version {
		t.Fatal("idle refresh changed historical publication", err)
	}
}

func TestReadinessLoopFillsThreeStopsAndRefillsHeard(t *testing.T) {
	s, writer, speech := developerReadinessFixture(t, 6)
	ctx := context.Background()
	s.prepareDeveloperStories(ctx)
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 3 || speech.calls.Load() != 3 {
		t.Fatalf("want three shared recordings, writes=%d speech=%d", writer.writes.Load(), speech.calls.Load())
	}
	state, err := s.readinessPolicyState(ctx, s.Producer.SnapshotChannel().ID, s.now())
	if err != nil {
		t.Fatal(err)
	}
	pool, ready, progress, err := s.readinessCandidates(ctx, s.Producer, state, "")
	if err != nil || ready != 3 || progress != 0 {
		t.Fatalf("ready=%d progress=%d err=%v", ready, progress, err)
	}
	var heard editorial.ListeningCandidate
	for _, candidate := range pool {
		if candidate.AudioReady {
			heard = candidate
			break
		}
	}
	if _, err := s.Store.CompletePublication(ctx, "fixture-listener", "", false, domain.ExactCompletion{CompletionID: "readiness-heard", StationID: heard.Coverage.StationID, PublicationID: heard.PublicationID, SegmentID: heard.SegmentID, Coverage: heard.Coverage}, s.now()); err != nil {
		t.Fatal(err)
	}
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 4 || speech.calls.Load() != 4 {
		t.Fatalf("heard story was not replaced: writes=%d speech=%d", writer.writes.Load(), speech.calls.Load())
	}
	records, err := s.Store.ReadinessPreparations(ctx, s.Producer.SnapshotChannel().ID)
	if err != nil || len(records) != 4 {
		t.Fatalf("audit=%+v err=%v", records, err)
	}
	for _, record := range records {
		if record.Target != 3 || record.Stage != domain.ReadinessListeningNow {
			t.Fatal("wrong dispatch policy", record)
		}
	}
}

func TestReadinessLoopBoundsAllOpenWorkAndSurvivesPromotion(t *testing.T) {
	s, writer, speech := developerReadinessFixture(t, 8)
	s.Workflows = developerJudgeWorkflows{}
	ctx := context.Background()
	station := s.Producer.SnapshotChannel().ID
	for range 3 {
		s.prepareDeveloperStories(ctx)
	}
	operations, err := s.Store.ReadinessWorkflows(ctx, station, s.now())
	if err != nil || len(operations) != 3 || writer.writes.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatalf("open=%d err=%v writes=%d", len(operations), err, writer.writes.Load())
	}
	audit, err := s.Store.ReadinessPreparations(ctx, station)
	if err != nil || len(audit) != 3 {
		t.Fatal(audit, err)
	}
	if _, err := s.Store.PromoteWorkflow(ctx, operations[0].ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.prepareDeveloperStories(ctx)
	if all, _ := s.Store.ReadinessWorkflows(ctx, station, s.now()); len(all) != 3 {
		t.Fatal("promotion bought another slot", len(all))
	}
	if err := s.Store.SetWorkflowState(ctx, operations[1].ID, domain.WorkflowStatusRejected, "review", "editorial_review_rejected", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.prepareDeveloperStories(ctx)
	if all, _ := s.Store.ReadinessWorkflows(ctx, station, s.now()); len(all) != 3 {
		t.Fatal("rejected story was not replaced", len(all))
	}
	if after, _ := s.Store.ReadinessPreparations(ctx, station); len(after) != 4 {
		t.Fatal("missing replacement audit", after)
	} else {
		byID := map[string]store.ReadinessPreparation{}
		for _, record := range after {
			byID[record.OperationID] = record
		}
		for _, record := range audit {
			if domain.JSONHash(record) != domain.JSONHash(byID[record.OperationID]) {
				t.Fatal("promotion rewrote original audit", record, byID[record.OperationID])
			}
		}
	}
}

func TestReadinessStatusSharesLoopMeasurementsWithoutDispatch(t *testing.T) {
	s, writer, _ := developerReadinessFixture(t, 6)
	ctx := context.Background()
	s.prepareDeveloperStories(ctx)
	revision, _ := s.Store.StationReadiness(ctx, "ai-tech")
	for range 2 {
		r := httptest.NewRequest("GET", "/v1/stations/ai-tech/readiness", nil)
		r.SetPathValue("id", "ai-tech")
		w := httptest.NewRecorder()
		s.writeStationReadiness(w, r, revision)
		var value stationReadinessResponse
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		if value.Ready == nil || *value.Ready != 3 || value.InProgress == nil || *value.InProgress != 0 || value.Target != 3 || value.NextFillAt != nil || value.AheadShareUsed == nil || *value.AheadShareUsed != 0 {
			t.Fatal("status diverged from loop", w.Body.String())
		}
	}
	if writer.writes.Load() != 3 {
		t.Fatal("status generated content")
	}
}

func readinessPass1500Fixture(t testing.TB) (*Server, *developerPreparationWriter) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "performance.sqlite")
	s, writer, _ := developerReadinessFixture(t, editorial.JudgeBatchPerPass, path)
	s.Workflows = developerJudgeWorkflows{}
	ctx := context.Background()
	old := developerPreparationAt.Add(-3 * 24 * time.Hour)
	// Seed immutable local fixture rows directly: acquisition/matching cost is
	// unrelated to this pass benchmark and is quadratic for 1500 imports.
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := range 1500 {
		id := fmt.Sprintf("eligible-%d", i)
		report := domain.Article{ID: "report-" + id, URL: "https://fixture.example/" + id, Publisher: "Fixture", Title: "AI experiment " + id, Excerpt: "An older separate fictional experiment.", PublishedAt: old, Labels: []string{"AI"}}
		story := domain.Story{ID: id, Title: report.Title, Summary: report.Excerpt, Labels: report.Labels, Sources: []domain.Article{report}, FirstSeen: old, LatestPublishedAt: old, UpdatedAt: old, Version: 1, DevelopmentVersion: 1, Importance: .5}
		raw, err := json.Marshal(story)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO stories(id,data) VALUES(?,?)", id, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// Accumulated skips across the full regular set participate in each pass.
	// These older publications stay outside fresh production eligibility, but
	// resolving their history must not require one query per skipped segment.
	const skippedSegments = 128
	channel := s.Producer.SnapshotChannel()
	show := domain.Show{ID: "performance-history", ChannelID: channel.ID, CreatedAt: old}
	var segments []domain.Segment
	for i := range skippedSegments {
		id := fmt.Sprintf("history-%d", i)
		segment := domain.Segment{ID: id, CacheKey: id, StoryID: fmt.Sprintf("eligible-%d", i), DevelopmentVersion: 1, CreatedAt: old}
		coverage := domain.AutomaticCoverage(channel.ID, segment.StoryID, "new", nil, old)
		show.Items = append(show.Items, domain.ShowItem{Position: i, StoryID: segment.StoryID, SegmentID: id, Coverage: &coverage})
		segments = append(segments, segment)
	}
	if err := s.Store.Publish(ctx, show, segments); err != nil {
		t.Fatal(err)
	}
	for i := range domain.RegularsLimit {
		listener := fmt.Sprintf("history-regular-%02d", i)
		if i == 0 {
			listener = "fixture-listener"
		}
		for start := 0; start < skippedSegments; start += 50 {
			input := store.ListeningHeartbeat{StationID: &channel.ID}
			for _, segment := range segments[start:min(start+50, skippedSegments)] {
				input.Segments = append(input.Segments, store.ListeningSegment{SegmentID: segment.ID})
				input.Skips = append(input.Skips, store.ListeningSkip{SegmentID: segment.ID})
			}
			session := fmt.Sprintf("history-%d", start)
			if _, err := s.Store.RecordListening(ctx, listener, session, input, developerPreparationAt.Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
			input.Ended = true
			if start == 0 {
				input.ListenedMS, input.Segments[0].ListenedMS = 1, 1
			}
			if _, err := s.Store.RecordListening(ctx, listener, session, input, developerPreparationAt); err != nil {
				t.Fatal(err)
			}
		}
	}
	var skipCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM listener_segment_skips").Scan(&skipCount); err != nil || skipCount != skippedSegments*domain.RegularsLimit {
		t.Fatal("accumulated skip fixture is incomplete", skipCount, err)
	}
	sessions, err := s.Store.ReadinessSessions(ctx, channel.ID, s.now())
	if err != nil || len(domain.ReadinessRegulars(sessions, s.now())) != domain.RegularsLimit {
		t.Fatal("skip history must cover the full regular set", sessions, err)
	}
	stories, err := s.Store.Stories(ctx)
	if err != nil || len(stories) < 1500 {
		t.Fatal("fixture did not retain 1500 eligible stories", len(stories), err)
	}
	return s, writer
}

// Count the producer's database reads to catch per-story query fanout without
// relying on host speed. Store-level tests separately assert batched skip SQL.
type readinessPassQueryCounter struct {
	*store.Store
	preparation, history, cache, fullCatalog int
}

func (q *readinessPassQueryCounter) PreparationStories(ctx context.Context, firstSeenSince, publishedAfter time.Time, includeStoryIDs []string) ([]domain.Story, error) {
	q.preparation++
	return q.Store.PreparationStories(ctx, firstSeenSince, publishedAfter, includeStoryIDs)
}

func (q *readinessPassQueryCounter) LastPublishedSegment(ctx context.Context, story, channel string) (domain.Segment, error) {
	q.history++
	return q.Store.LastPublishedSegment(ctx, story, channel)
}

func (q *readinessPassQueryCounter) CachedSegment(ctx context.Context, key string) (domain.Segment, error) {
	q.cache++
	return q.Store.CachedSegment(ctx, key)
}

func (q *readinessPassQueryCounter) Stories(ctx context.Context) ([]domain.Story, error) {
	q.fullCatalog++
	return q.Store.Stories(ctx)
}

func (q *readinessPassQueryCounter) StoriesForChannel(ctx context.Context, channel domain.Channel) ([]domain.Story, error) {
	q.fullCatalog++
	return q.Store.StoriesForChannel(ctx, channel)
}

func TestReadinessLoopPassWith1500EligibleStories(t *testing.T) {
	s, writer := readinessPass1500Fixture(t)
	queries := &readinessPassQueryCounter{Store: s.Store}
	s.Producer.Store = queries
	ctx := context.Background()
	s.prepareDeveloperStories(ctx)
	// Five bounded candidate reads cover judging, readiness and dispatch.
	// Judging also sees the one older, already-played fixture story.
	if queries.preparation != 5 || queries.history != 5*editorial.JudgeBatchPerPass+1 || queries.cache != 0 || queries.fullCatalog != 0 {
		t.Fatalf("unexpected producer query counts: preparation=%d history=%d cache=%d fullCatalog=%d", queries.preparation, queries.history, queries.cache, queries.fullCatalog)
	}
	operations, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now())
	if err != nil || len(operations) != 3 || writer.writes.Load() != 0 {
		t.Fatal("bounded pass did not dispatch three exact intents", len(operations), err)
	}
}

// BenchmarkReadinessPass1500 measures a first pass with the same older stories,
// fresh stories and full regulars' skip history as the regression test.
// Run without race instrumentation:
// scripts/go.sh test ./internal/api -run '^$' -bench '^BenchmarkReadinessPass1500$' -benchtime=1x -count=1
func BenchmarkReadinessPass1500(b *testing.B) {
	b.StopTimer()
	for range b.N {
		s, writer := readinessPass1500Fixture(b)
		b.StartTimer()
		s.prepareDeveloperStories(context.Background())
		b.StopTimer()
		operations, err := s.Store.ReadinessWorkflows(context.Background(), "ai-tech", s.now())
		if err != nil || len(operations) != 3 || writer.writes.Load() != 0 {
			b.Fatal("bounded pass did not dispatch three exact intents", len(operations), err)
		}
	}
}
