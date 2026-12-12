package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/mattn/go-sqlite3"
)

type listeningQueryProbe struct {
	path    string
	queries atomic.Int32
	writes  atomic.Int32
}

func (p *listeningQueryProbe) Driver() driver.Driver { return &sqlite3.SQLiteDriver{} }
func (p *listeningQueryProbe) Connect(context.Context) (driver.Conn, error) {
	conn, err := p.Driver().Open(p.path)
	if err != nil {
		return nil, err
	}
	return &listeningQueryConnection{Conn: conn, probe: p}, nil
}

type listeningQueryConnection struct {
	driver.Conn
	probe *listeningQueryProbe
}

func (c *listeningQueryConnection) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.probe.queries.Add(1)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}
func (c *listeningQueryConnection) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.probe.writes.Add(1)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func TestCoverageListeningTimesBatchesExactStationHistoryReadOnly(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "coverage-time.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	other := channel
	other.ID = "other-station"
	if _, err := db.EnsureChannel(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := db.EnsureListenerSchema(ctx, at); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(ctx, []domain.Article{{URL: "https://example.com/audible-fixture", Publisher: "Fixture", Title: "A fictional AI research result", PublishedAt: at}}, at); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal(stories, err)
	}
	show := domain.Show{ID: "batch-fixture", ChannelID: channel.ID, CreatedAt: at}
	var segments []domain.Segment
	const segmentCount = 128
	for i := range segmentCount {
		id := fmt.Sprintf("segment-%03d", i)
		segment := domain.Segment{ID: id, StoryID: stories[0].ID, CacheKey: id, DevelopmentVersion: i + 1, Hosts: channel.Hosts}
		coverage := domain.AutomaticCoverage(channel.ID, segment.StoryID, "new", nil, at)
		coverage.Coverage.Development = i + 1
		coverage.CoverageID = coverage.Coverage.ID()
		item := domain.ShowItem{Position: i, SegmentID: id, StoryID: segment.StoryID, Coverage: &coverage}
		// Legacy show membership alone is not the immutable association used
		// by the batched audible-time projection.
		if i == segmentCount-1 {
			item.Coverage = nil
		}
		show.Items = append(show.Items, item)
		segments = append(segments, segment)
	}
	if err := db.Publish(ctx, show, segments); err != nil {
		t.Fatal(err)
	}
	record := func(listener, station, session, segment string, ms int64) {
		t.Helper()
		input := ListeningHeartbeat{Segments: []ListeningSegment{{SegmentID: segment}}}
		if station != "" {
			input.StationID = &station
		}
		if _, err := db.RecordListening(ctx, listener, session, input, at); err != nil {
			t.Fatal(err)
		}
		input.ListenedMS, input.Segments[0].ListenedMS = ms, ms
		if _, err := db.RecordListening(ctx, listener, session, input, at.Add(time.Duration(ms)*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	for _, segment := range segments {
		record("alice", channel.ID, segment.ID+"-first", segment.ID, 3000)
		record("alice", channel.ID, segment.ID+"-replay", segment.ID, 3000)
	}
	// The same recording can belong to another station. Session attribution,
	// rather than recording identity, owns audible-time suppression.
	otherCoverage := domain.AutomaticCoverage(other.ID, segments[0].StoryID, "new", nil, at)
	otherShow := domain.Show{ID: "other-fixture", ChannelID: other.ID, CreatedAt: at, Items: []domain.ShowItem{{SegmentID: segments[0].ID, Coverage: &otherCoverage}}}
	if err := db.Publish(ctx, otherShow, nil); err != nil {
		t.Fatal(err)
	}
	record("alice", other.ID, "other-station", segments[0].ID, 9000)
	record("bob", channel.ID, "another-listener", segments[0].ID, 9000)
	record("alice", "", "standalone", segments[0].ID, 9000)
	probe := &listeningQueryProbe{path: path}
	observed := sql.OpenDB(probe)
	original := db.db
	db.db = observed
	defer func() { db.db = original; observed.Close() }()
	values, err := db.CoverageListeningTimes(ctx, "alice", channel.ID)
	if err != nil || len(values) != segmentCount-1 {
		t.Fatalf("batched history: %d rows, %v", len(values), err)
	}
	if probe.queries.Load() != 1 || probe.writes.Load() != 0 {
		t.Fatalf("audible history needs one read query: queries=%d writes=%d", probe.queries.Load(), probe.writes.Load())
	}
	for i, value := range values {
		if value.SegmentID != segments[i].ID || value.CoverageID != show.Items[i].Coverage.CoverageID || value.ListenedMS != 6000 || value.Segment.ID != segments[i].ID || domain.JSONHash(value.Segment.Hosts) != domain.JSONHash(channel.Hosts) {
			t.Fatalf("exact segment/coverage accumulation changed or leaked scope: %+v", value)
		}
	}
	values, err = db.CoverageListeningTimes(ctx, "alice", other.ID)
	if err != nil || len(values) != 1 || values[0].ListenedMS != 9000 || values[0].CoverageID != otherCoverage.CoverageID || probe.queries.Load() != 2 || probe.writes.Load() != 0 {
		t.Fatalf("other station query: %+v %v queries=%d writes=%d", values, err, probe.queries.Load(), probe.writes.Load())
	}
}

func TestHeardCoverageBatches128SkipsAnd20RegularsReadOnly(t *testing.T) {
	db, channel, path := briefStoreFixture(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	if err := db.EnsureListenerSchema(ctx, at); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(ctx, []domain.Article{{URL: "https://fixture.example/skip-history", Publisher: "Fixture", Title: "A fictional research result", PublishedAt: at}}, at); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal(stories, err)
	}
	const segmentCount = 128
	show := domain.Show{ID: "skip-query-show", ChannelID: channel.ID, CreatedAt: at}
	segments := make([]domain.Segment, 0, segmentCount)
	for i := range segmentCount {
		id := fmt.Sprintf("skip-query-segment-%03d", i)
		segment := domain.Segment{ID: id, CacheKey: id, StoryID: stories[0].ID, DevelopmentVersion: i + 1, CreatedAt: at}
		if i == segmentCount-1 {
			segment.StoryVersion, segment.DevelopmentVersion = i+1, 0
		}
		coverage := domain.AutomaticCoverage(channel.ID, segment.StoryID, "new", nil, at)
		coverage.Coverage.Development = segment.Development()
		coverage.CoverageID = coverage.Coverage.ID()
		item := domain.ShowItem{Position: i, SegmentID: id, StoryID: segment.StoryID, Coverage: &coverage}
		if i >= segmentCount-2 {
			// Legacy skips still require immutable show membership. Their
			// development fallback must be resolved by the same batched read.
			item.Coverage = nil
		}
		show.Items = append(show.Items, item)
		segments = append(segments, segment)
	}
	if err := db.Publish(ctx, show, segments); err != nil {
		t.Fatal(err)
	}
	var sessions []domain.ReadinessSession
	for i := range domain.RegularsLimit {
		listener := fmt.Sprintf("regular-%02d", i)
		sessions = append(sessions, domain.ReadinessSession{ListenerID: listener, StartedAt: at.Add(-time.Hour), UpdatedAt: at, ListenedMS: 1})
		for start := 0; start < segmentCount; start += maxListeningSkips {
			input := ListeningHeartbeat{StationID: &channel.ID, Ended: true}
			for _, segment := range segments[start:min(start+maxListeningSkips, segmentCount)] {
				input.Segments = append(input.Segments, ListeningSegment{SegmentID: segment.ID})
				input.Skips = append(input.Skips, ListeningSkip{SegmentID: segment.ID})
			}
			if _, err := db.RecordListening(ctx, listener, fmt.Sprintf("skip-session-%d", start), input, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A completion and a second-session skip duplicate an already heard key;
	// neither can substitute for a distinct regular in the grouped union.
	first, err := db.StationCoverage(ctx, channel.ID, segments[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompletePublication(ctx, sessions[0].ListenerID, "", false, domain.ExactCompletion{CompletionID: "also-completed", StationID: channel.ID, PublicationID: first.PublicationID, SegmentID: first.SegmentID, Coverage: first.Coverage}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, sessions[0].ListenerID, "repeat-skip", ListeningHeartbeat{StationID: &channel.ID, Ended: true, Segments: []ListeningSegment{{SegmentID: segments[0].ID}}, Skips: []ListeningSkip{{SegmentID: segments[0].ID}}}, at); err != nil {
		t.Fatal(err)
	}
	probe := &listeningQueryProbe{path: path}
	observed := sql.OpenDB(probe)
	original := db.db
	db.db = observed
	defer func() { db.db = original; observed.Close() }()
	for _, tc := range []struct {
		name string
		read func() (map[string]bool, error)
		want int
	}{
		{"empty-history", func() (map[string]bool, error) { return db.HeardCoverage(ctx, "newcomer", channel.ID) }, 0},
		{"128-skips", func() (map[string]bool, error) { return db.HeardCoverage(ctx, sessions[0].ListenerID, channel.ID) }, segmentCount},
		{"one-regular", func() (map[string]bool, error) { return db.RegularsHeardCoverage(ctx, channel.ID, sessions[:1], at) }, segmentCount},
		{"20-regulars-with-128-skips-each", func() (map[string]bool, error) { return db.RegularsHeardCoverage(ctx, channel.ID, sessions, at) }, segmentCount},
		{"newcomer-keeps-every-coverage", func() (map[string]bool, error) {
			return db.RegularsHeardCoverage(ctx, channel.ID, append(append([]domain.ReadinessSession{}, sessions[:19]...), domain.ReadinessSession{ListenerID: "newcomer", StartedAt: at, UpdatedAt: at, ListenedMS: 1}), at)
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe.queries.Store(0)
			probe.writes.Store(0)
			heard, err := tc.read()
			if err != nil || len(heard) != tc.want {
				t.Fatalf("heard=%d want=%d err=%v", len(heard), tc.want, err)
			}
			if tc.want > 0 {
				for _, segment := range segments {
					key := domain.CoverageKey{StationID: channel.ID, StoryID: segment.StoryID, Development: segment.Development()}
					if !heard[key.ID()] {
						t.Fatalf("missing exact coverage for %s", segment.ID)
					}
				}
			}
			// One optional-schema probe plus one grouped completion/skip query,
			// independent of both accumulated history and the regular count.
			if probe.queries.Load() != 2 || probe.writes.Load() != 0 {
				t.Fatalf("history must use two constant reads: queries=%d writes=%d", probe.queries.Load(), probe.writes.Load())
			}
		})
	}
}
