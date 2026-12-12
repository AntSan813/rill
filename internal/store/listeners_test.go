package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func listeningFixture(t *testing.T, db *store.Store, at time.Time) []domain.Segment {
	t.Helper()
	ctx := context.Background()
	if err := db.EnsureListenerSchema(ctx, at); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"station-one", "station-two"} {
		channel := domain.DefaultChannel()
		channel.ID, channel.Name = id, id
		if _, err := db.EnsureChannel(ctx, channel); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"alpha", "beta", "legacy"} {
		if _, err := db.Import(ctx, []domain.Article{article("https://example.com/listening/"+id, "Fictional report "+id)}, at); err != nil {
			t.Fatal(err)
		}
	}
	stories, err := db.Stories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	segments := []domain.Segment{}
	show := domain.Show{ID: "listening-fixture", ChannelID: "station-one", CreatedAt: at}
	for i, story := range stories {
		segment := domain.Segment{ID: "listen-" + story.ID, StoryID: story.ID, StoryVersion: story.Version, Title: story.Title, CacheKey: "listen-" + story.ID, EstimatedSeconds: 1800}
		segments = append(segments, segment)
		show.Items = append(show.Items, domain.ShowItem{SegmentID: segment.ID, Position: i})
	}
	if len(segments) != 3 {
		t.Fatalf("fixture unexpectedly grouped distinct reports: %d", len(segments))
	}
	if err := db.Publish(ctx, show, segments); err != nil {
		t.Fatal(err)
	}
	return segments
}

func heartbeat(station string, segment string, ms int64, ended bool) store.ListeningHeartbeat {
	value := store.ListeningHeartbeat{ListenedMS: ms, Segments: []store.ListeningSegment{{SegmentID: segment, ListenedMS: ms}}, Ended: ended}
	if station != "" {
		value.StationID = &station
	}
	return value
}

func TestListeningSnapshotsAreIdempotentAndClosedSessionsIgnoreLateCallbacks(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	segments := listeningFixture(t, db, now)
	if err := db.MarkHeard(ctx, "alice", segments[2].ID, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	initial, err := db.ListenerInsights(ctx, "alice", 0, now)
	if err != nil || initial.Total.ListenedMS != 0 || initial.Total.Sessions != 0 || initial.Total.FinishedStories != 1 || len(initial.Recent) != 1 || initial.Recent[0].ListenedMS != nil {
		t.Fatalf("legacy completions fabricated listening time: %+v %v", initial, err)
	}
	if _, err := db.RecordListening(ctx, "alice", "run", heartbeat("station-one", segments[0].ID, 0, false), now); err != nil {
		t.Fatal(err)
	}
	value := heartbeat("station-one", segments[0].ID, 3000, false)
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.RecordListening(ctx, "alice", "run", value, now.Add(3*time.Second))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	// A delayed lower counter is ignored, and a complete snapshot retains each
	// story's time when queue boundaries or retries arrive out of order.
	if _, err := db.RecordListening(ctx, "alice", "run", heartbeat("station-one", segments[0].ID, 1000, false), now.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	value.ListenedMS, value.Ended = 6000, true
	value.Segments = append(value.Segments, store.ListeningSegment{SegmentID: segments[1].ID, ListenedMS: 3000})
	if _, err := db.RecordListening(ctx, "alice", "run", value, now.Add(6*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, "alice", "run", heartbeat("station-one", segments[0].ID, 16000, false), now.Add(20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkHeard(ctx, "alice", segments[1].ID, now.Add(6*time.Second)); err != nil {
		t.Fatal(err)
	}
	insights, err := db.ListenerInsights(ctx, "alice", 0, now.Add(time.Minute))
	if err != nil || insights.Total.ListenedMS != 6000 || insights.Total.Sessions != 1 || insights.Total.FinishedStories != 2 || insights.HistoryWithoutListeningTime != 1 || len(insights.Stations) != 1 || insights.Stations[0].ListenedMS != 6000 {
		t.Fatalf("duplicate/late heartbeat changed totals: %+v %v", insights, err)
	}
	if insights.Recent[0].ListenedMS == nil || *insights.Recent[0].ListenedMS != 3000 {
		t.Fatal("tracked completion lost per-story wall-clock time")
	}
	other, err := db.ListenerInsights(ctx, "bob", 0, now.Add(time.Minute))
	if err != nil || other.Total.ListenedMS != 0 || len(other.Recent) != 0 {
		t.Fatal("listening activity leaked across local identities")
	}
}

func TestListeningValidatesCumulativeCountersWithoutUsingMediaDuration(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	segments := listeningFixture(t, db, now)
	segment := segments[0].ID
	if _, err := db.RecordListening(ctx, "alice", "unregistered", heartbeat("", segment, 500, false), now); !errors.Is(err, store.ErrListenerSessionNotStarted) {
		t.Fatalf("accepted activity without zero registration: %v", err)
	}
	if _, err := db.RecordListening(ctx, "alice", "run", heartbeat("", segment, 0, false), now); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []store.ListeningHeartbeat{
		heartbeat("", segment, -1, false),
		heartbeat("", segment, 1800000, false), // Seeking to an estimated end is not wall-clock time.
		{ListenedMS: 1000, Segments: []store.ListeningSegment{{SegmentID: segment, ListenedMS: 999}}},
		{ListenedMS: 1000, Segments: []store.ListeningSegment{{SegmentID: segment, ListenedMS: 500}, {SegmentID: segment, ListenedMS: 500}}},
	} {
		if _, err := db.RecordListening(ctx, "alice", "run", invalid, now.Add(time.Second)); !errors.Is(err, store.ErrInvalidListening) {
			t.Fatalf("invalid heartbeat accepted: %+v %v", invalid, err)
		}
	}
	if _, err := db.RecordListening(ctx, "alice", "missing", heartbeat("", "missing", 0, false), now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing segment accepted: %v", err)
	}
	if _, err := db.RecordListening(ctx, "alice", "run", heartbeat("", segment, 1000, true), now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	insights, err := db.ListenerInsights(ctx, "alice", 7, now.Add(time.Minute))
	if err != nil || insights.Total.ListenedMS != 1000 || insights.Total.FinishedStories != 0 {
		t.Fatalf("heartbeat marked an incomplete story as finished: %+v %v", insights, err)
	}
}

func TestListeningAcrossUTCDateBoundaryAndStationSessions(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	at := time.Date(2026, 10, 1, 23, 59, 58, 0, time.UTC)
	segments := listeningFixture(t, db, at)
	for i, station := range []string{"station-one", "station-two"} {
		start := at.Add(time.Duration(i) * 10 * time.Second)
		id := station + "-run"
		if _, err := db.RecordListening(ctx, "alice", id, heartbeat(station, segments[0].ID, 0, false), start); err != nil {
			t.Fatal(err)
		}
		if _, err := db.RecordListening(ctx, "alice", id, heartbeat(station, segments[0].ID, 5000, true), start.Add(5*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	all, err := db.ListenerInsights(ctx, "alice", 0, at.Add(time.Minute))
	if err != nil || all.Total.ListenedMS != 10000 || all.Total.Sessions != 2 || len(all.Stations) != 2 || all.Total.ActiveDays != 2 {
		t.Fatalf("station/day totals were combined: %+v %v", all, err)
	}
	today, err := db.ListenerInsights(ctx, "alice", 1, at.Add(time.Minute))
	if err != nil || today.Total.ListenedMS != 8000 || len(today.Daily) != 1 || today.Daily[0].ListenedMS != 8000 {
		t.Fatalf("UTC boundary was not split: %+v %v", today, err)
	}
}

func TestListenerPreferencesPatchIndependenceAndPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "listener-persist.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	segments := listeningFixture(t, db, now)
	favorites, rate, volume := []string{"station-one"}, 1.5, .4
	if _, err := db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{FavoriteStationIDs: &favorites}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, patch := range []store.ListenerPreferencePatch{{PlaybackRate: &rate}, {Volume: &volume}} {
		wg.Add(1)
		go func(patch store.ListenerPreferencePatch) {
			defer wg.Done()
			_, err := db.SaveListenerPreferences(ctx, "alice", patch)
			errs <- err
		}(patch)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.RecordListening(ctx, "alice", "persist", heartbeat("station-one", segments[0].ID, 0, false), now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, "alice", "persist", heartbeat("station-one", segments[0].ID, 1000, true), now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.EnsureListenerSchema(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	value, err := db.ListenerPreferences(ctx, "alice")
	if err != nil || value.Version != 3 || value.PlaybackRate != rate || value.Volume != volume || len(value.FavoriteStationIDs) != 1 {
		t.Fatalf("independent preference save overwrote another field: %+v %v", value, err)
	}
	insights, err := db.ListenerInsights(ctx, "alice", 0, now.Add(time.Hour))
	if err != nil || insights.Total.ListenedMS != 1000 || !insights.TrackingStartedAt.Equal(now) {
		t.Fatalf("restart lost time or reset tracking boundary: %+v %v", insights, err)
	}
	other, err := db.ListenerPreferences(ctx, "bob")
	if err != nil || len(other.FavoriteStationIDs) != 0 || other.PlaybackRate != 1 || other.Volume != .8 {
		t.Fatal("preferences leaked across local identities")
	}
	missing := []string{"missing"}
	if _, err := db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{FavoriteStationIDs: &missing}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown favorite accepted: %v", err)
	}
}

func TestDelayedListeningRegistrationAndReorderedFinalsKeepMeasuredTime(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	segments := listeningFixture(t, db, now)
	initial := heartbeat("station-one", segments[0].ID, 0, false)
	started := now
	initial.StartedAt = &started
	// An unavailable connection delays registration, but the trusted browser's
	// monotonic listening clock began at audible playback rather than the retry.
	if _, err := db.RecordListening(ctx, "alice", "delayed", initial, now.Add(20*time.Second)); err != nil {
		t.Fatal(err)
	}
	final := heartbeat("station-one", segments[0].ID, 25000, true)
	final.StartedAt = &started
	if _, err := db.RecordListening(ctx, "alice", "delayed", final, now.Add(25*time.Second)); err != nil {
		t.Fatal(err)
	}
	older := heartbeat("station-one", segments[0].ID, 15000, false)
	older.StartedAt = &started
	if _, err := db.RecordListening(ctx, "alice", "delayed", older, now.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, "alice", "delayed", final, now.Add(31*time.Second)); err != nil {
		t.Fatal(err)
	}
	insights, err := db.ListenerInsights(ctx, "alice", 0, now.Add(time.Minute))
	if err != nil || insights.Total.ListenedMS != 25000 || insights.Total.Sessions != 1 {
		t.Fatalf("registration/reordered final changed measured time: %+v %v", insights, err)
	}
	for _, stamp := range []time.Time{now.Add(-25 * time.Hour), now.Add(2 * time.Second)} {
		initial.StartedAt = &stamp
		if _, err := db.RecordListening(ctx, "alice", "out-of-bound", initial, now); !errors.Is(err, store.ErrInvalidListening) {
			t.Fatalf("out-of-bound initial timestamp accepted: %v", err)
		}
	}
}

func TestListeningMidnightFractionalWindowsRetainEveryMillisecond(t *testing.T) {
	for _, fraction := range []time.Duration{0, 100 * time.Microsecond, 1100 * time.Microsecond} {
		t.Run(fraction.String(), func(t *testing.T) {
			ctx := context.Background()
			db := database(t)
			end := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC).Add(fraction)
			start := end.Add(-2 * time.Second)
			segments := listeningFixture(t, db, start)
			if _, err := db.RecordListening(ctx, "alice", "midnight", heartbeat("station-one", segments[0].ID, 0, false), start); err != nil {
				t.Fatal(err)
			}
			if _, err := db.RecordListening(ctx, "alice", "midnight", heartbeat("station-one", segments[0].ID, 2000, true), end); err != nil {
				t.Fatal(err)
			}
			all, err := db.ListenerInsights(ctx, "alice", 0, end)
			if err != nil || all.Total.ListenedMS != 2000 || all.Total.Sessions != 1 {
				t.Fatalf("fractional date split lost cumulative time: %+v %v", all, err)
			}
			today, err := db.ListenerInsights(ctx, "alice", 1, end)
			if err != nil || today.Total.ListenedMS != fraction.Milliseconds() {
				t.Fatalf("fractional date window fabricated or lost whole milliseconds: %+v %v", today, err)
			}
		})
	}
}

func TestListenerLegacyCompletionStaysUnknownUntilAReplayFinishes(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	segments := listeningFixture(t, db, now)
	segment := segments[0].ID
	if err := db.MarkHeard(ctx, "alice", segment, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, "alice", "partial-replay", heartbeat("station-one", segment, 0, false), now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, "alice", "partial-replay", heartbeat("station-one", segment, 2000, true), now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	before, err := db.ListenerInsights(ctx, "alice", 0, now.Add(3*time.Second))
	if err != nil || before.Total.ListenedMS != 2000 || before.Total.FinishedStories != 1 || before.Recent[0].ListenedMS != nil || before.HistoryWithoutListeningTime != 1 {
		t.Fatalf("a partial replay backfilled legacy completion duration: %+v %v", before, err)
	}
	if err := db.MarkHeard(ctx, "alice", segment, now.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	after, err := db.ListenerInsights(ctx, "alice", 0, now.Add(5*time.Second))
	if err != nil || len(after.Recent) != 1 || after.Total.FinishedStories != 1 || after.Recent[0].ListenedMS == nil || *after.Recent[0].ListenedMS != 2000 || after.HistoryWithoutListeningTime != 0 {
		t.Fatalf("a new completion lost tracked playback or duplicated history: %+v %v", after, err)
	}
}
