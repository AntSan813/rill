package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestHeardCoverageUnionsSkipsWithExactStationCompletionsReadOnly(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "heard-union.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	a, b := completionStation(t, db, "skip-a"), completionStation(t, db, "skip-b")
	segment := completionSegment(t, db, "skip-exact", now.Add(-time.Minute))
	first := domain.AutomaticCoverage(a.ID, segment.StoryID, "new", nil, now.Add(-time.Hour))
	publishCoverage(t, db, a.ID, segment, &first, now, "skip-first")
	other := domain.AutomaticCoverage(b.ID, segment.StoryID, "new", nil, now.Add(-time.Hour))
	publishCoverage(t, db, b.ID, segment, &other, now, "same-segment-other-station")
	updated := segment
	updated.ID, updated.CacheKey, updated.DevelopmentVersion = "skip-new-development", "skip-new-development", 88
	second := domain.AutomaticCoverage(a.ID, segment.StoryID, "update", &first, now)
	publishCoverage(t, db, a.ID, updated, &second, now, "different-coverage-same-story")
	completed := segment
	completed.ID, completed.CacheKey, completed.DevelopmentVersion = "completed-third", "completed-third", 89
	third := domain.AutomaticCoverage(a.ID, segment.StoryID, "update", &second, now)
	publishCoverage(t, db, a.ID, completed, &third, now, "completed-third")
	completedMap, err := db.StationCoverage(ctx, a.ID, completed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompletePublication(ctx, "alice", "alice", false, exactRequest(completedMap, "exact-completion"), now); err != nil {
		t.Fatal(err)
	}
	// A skip is now heard even before any audible playback. Its recorded seek
	// position and duration remain analytics, not a manufactured completion.
	value := withListeningSkips(t, heartbeat(a.ID, segment.ID, 0, true), []listeningSkipInput{{segment.ID, 0, 180000}})
	if _, err := db.RecordListening(ctx, "alice", "skip-before-audio", value, now); err != nil {
		t.Fatal(err)
	}
	type storedSnapshot struct {
		Schema                                          string
		Facts, History, Sessions, Time, Skips, Coverage int
	}
	snapshot := func() storedSnapshot {
		t.Helper()
		var value storedSnapshot
		if err := raw.QueryRow(`SELECT group_concat(sql, '\n') FROM (SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY name)`).Scan(&value.Schema); err != nil {
			t.Fatal(err)
		}
		if err := raw.QueryRow(`SELECT
(SELECT count(*) FROM listener_completion_facts),
(SELECT count(*) FROM listener_history),
(SELECT count(*) FROM listener_sessions),
(SELECT count(*) FROM listener_segment_time),
(SELECT count(*) FROM listener_segment_skips),
(SELECT count(*) FROM station_segment_coverage)`).Scan(&value.Facts, &value.History, &value.Sessions, &value.Time, &value.Skips, &value.Coverage); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := snapshot()
	for i := 0; i < 2; i++ {
		heard, err := db.HeardCoverage(ctx, "alice", a.ID)
		if err != nil || len(heard) != 2 || !heard[first.CoverageID] || !heard[third.CoverageID] || heard[second.CoverageID] {
			t.Fatalf("skip/completion union lost exact development: %+v %v", heard, err)
		}
		for _, request := range []struct{ listener, station string }{{"alice", b.ID}, {"bob", a.ID}} {
			heard, err := db.HeardCoverage(ctx, request.listener, request.station)
			if err != nil || len(heard) != 0 {
				t.Fatalf("skip leaked across station/listener: %+v %+v %v", request, heard, err)
			}
		}
	}
	if after := snapshot(); !reflect.DeepEqual(after, before) || after.Facts != 1 || after.History != 1 {
		t.Fatalf("read-time union changed schema or persisted completion/history: before=%+v after=%+v", before, after)
	}
	facts, err := db.CompletionFacts(ctx, "alice")
	if err != nil || len(facts) != 1 || facts[0].CompletionID != "exact-completion" {
		t.Fatalf("skip was promoted to a completion fact: %+v %v", facts, err)
	}
}

func TestHeardCoverageSkipRequiresKnownStationAssociation(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if err := db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	station := completionStation(t, db, "station-with-skips")
	other := completionStation(t, db, "unassociated-station")
	segment := completionSegment(t, db, "station-skip-segment", now)
	coverage := domain.AutomaticCoverage(station.ID, segment.StoryID, "new", nil, now)
	publishCoverage(t, db, station.ID, segment, &coverage, now, "station-skip")
	for _, tc := range []struct{ listener, sessionStation string }{{"standalone", ""}, {"wrong-station", other.ID}} {
		value := withListeningSkips(t, heartbeat(tc.sessionStation, segment.ID, 0, true), []listeningSkipInput{{segment.ID, 1000, 180000}})
		if _, err := db.RecordListening(ctx, tc.listener, "skip", value, now); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{station.ID, other.ID} {
			heard, err := db.HeardCoverage(ctx, tc.listener, id)
			if err != nil || len(heard) != 0 {
				t.Fatalf("unattributed skip inferred station coverage: %+v station=%s heard=%+v err=%v", tc, id, heard, err)
			}
		}
	}
}

func TestHeardCoverageWithoutListeningSchemaKeepsExactFacts(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := completionStation(t, db, "without-tracking-schema")
	segment := completionSegment(t, db, "exact-without-tracking", now)
	coverage := domain.AutomaticCoverage(station.ID, segment.StoryID, "new", nil, now)
	publishCoverage(t, db, station.ID, segment, &coverage, now, "exact-without-tracking")
	mapping, err := db.StationCoverage(ctx, station.ID, segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompletePublication(ctx, "alice", "alice", false, exactRequest(mapping, "exact"), now); err != nil {
		t.Fatal(err)
	}
	heard, err := db.HeardCoverage(ctx, "alice", station.ID)
	if err != nil || len(heard) != 1 || !heard[mapping.CoverageID] {
		t.Fatalf("optional tracking tables became required for exact heard facts: %+v %v", heard, err)
	}
}

func TestHeardCoverageSkipKeepsCreatorStyleAndTreatmentCoverage(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if err := db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	station := creatorStationFixture(t, db, "creator-skip-station")
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "skip-draft", StationID: station.ID, Content: creatorContent()}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(id, change string) store.CreatorPublishResult {
		t.Helper()
		value, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, store.CreatorPublishRequest{Revision: draft.Revision, SettingsVersion: station.SettingsVersion, RequestID: id, ChangeKind: change}, now)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	first := publish("first", "style")
	skip := withListeningSkips(t, heartbeat(station.ID, first.Segment.ID, 0, true), []listeningSkipInput{{first.Segment.ID, 0, 0}})
	if _, err := db.RecordListening(ctx, "bob", "skip-original", skip, now); err != nil {
		t.Fatal(err)
	}
	draft.Content.Turns[0].Text = "A style revision retains the same exact reporting coverage."
	draft, err = db.SaveCreatorDraft(ctx, station.ID, draft.ID, "alice", false, draft.Revision, draft.Content, now)
	if err != nil {
		t.Fatal(err)
	}
	style := publish("style", "style")
	if first.Publication.Coverage() != style.Publication.Coverage() || first.Segment.ID == style.Segment.ID {
		t.Fatal("invalid style fixture: expected different script and same coverage")
	}
	draft.Content.Turns[0].Text = "A distinct treatment changes the explanation's coverage."
	draft, err = db.SaveCreatorDraft(ctx, station.ID, draft.ID, "alice", false, draft.Revision, draft.Content, now)
	if err != nil {
		t.Fatal(err)
	}
	treatment := publish("treatment", "treatment")
	heard, err := db.HeardCoverage(ctx, "bob", station.ID)
	if err != nil || len(heard) != 1 || !heard[style.Publication.Coverage().ID()] || heard[treatment.Publication.Coverage().ID()] {
		t.Fatalf("creator skip inferred another treatment or lost original coverage: %+v %v", heard, err)
	}
	// A different regular completed the replacement script. The grouped union
	// must recognize its exact creator coverage as the original skip's key.
	if _, err := db.CompletePublication(ctx, "carol", "alice", false, domain.ExactCompletion{CompletionID: "style-completed", StationID: station.ID, PublicationID: style.Publication.ID, SegmentID: style.Segment.ID, Coverage: style.Publication.Coverage()}, now); err != nil {
		t.Fatal(err)
	}
	sessions := []domain.ReadinessSession{
		{ListenerID: "bob", StartedAt: now.Add(-time.Hour), UpdatedAt: now, ListenedMS: 1},
		{ListenerID: "carol", StartedAt: now.Add(-time.Hour), UpdatedAt: now, ListenedMS: 1},
	}
	common, err := db.RegularsHeardCoverage(ctx, station.ID, sessions, now)
	if err != nil || len(common) != 1 || !common[style.Publication.Coverage().ID()] || common[treatment.Publication.Coverage().ID()] {
		t.Fatalf("creator completion/skip intersection lost style lineage or merged treatments: %+v %v", common, err)
	}
	facts, err := db.CompletionFacts(ctx, "bob")
	if err != nil || len(facts) != 0 {
		t.Fatalf("creator skip manufactured completion: %+v %v", facts, err)
	}
}
