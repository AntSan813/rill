package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

type stationQueueCompatibilityFixture struct {
	Database map[string][]string        `json:"database"`
	Values   map[string]json.RawMessage `json:"values"`
}

// Build this same probe against both source trees, then use an isolated
// RILL_STATION_QUEUE_COMPAT_DB with MODE=write followed by MODE=read in either
// binary order. The default is a temporary self-contained round trip. Numerical
// score changes are stored in the existing fields; neither reader recomputes
// immutable publication snapshots or rewrites the judge's v6 labels.
func TestStationQueueStoredCompatibilityProbe(t *testing.T) {
	path := os.Getenv("RILL_STATION_QUEUE_COMPAT_DB")
	if path == "" {
		path = filepath.Join(t.TempDir(), "station-queue-overlap.sqlite")
	}
	mode := os.Getenv("RILL_STATION_QUEUE_COMPAT_MODE")
	if mode != "" && mode != "write" && mode != "read" {
		t.Fatal("RILL_STATION_QUEUE_COMPAT_MODE must be write or read")
	}
	manifest := path + ".expected.json"
	if mode != "read" {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("compatibility writes require a new isolated fixture database", err)
		}
		stationQueueCompatibilityWrite(t, path)
		db, err := store.OpenApplication(path)
		if err != nil {
			t.Fatal(err)
		}
		values := stationQueueCompatibilityValues(t, db)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		fixture := stationQueueCompatibilityFixture{Database: stationQueueCompatibilitySnapshot(t, path), Values: values}
		raw, err := json.Marshal(fixture)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifest, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if mode == "write" {
			return
		}
	}
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var fixture stationQueueCompatibilityFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(stationQueueCompatibilitySnapshot(t, path), fixture.Database) {
		t.Fatal("database schema or stored bytes changed before reader startup")
	}
	db, err := store.OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if values := stationQueueCompatibilityValues(t, db); !reflect.DeepEqual(values, fixture.Values) {
		t.Fatal("other binary did not preserve decoded publications, judge labels, coverage or receipts")
	}
	ctx := context.Background()
	facts, err := db.CompletionFacts(ctx, "compat-listener")
	if err != nil || len(facts) != 1 {
		t.Fatalf("exact receipt missing: %+v %v", facts, err)
	}
	retry, err := db.CompletePublication(ctx, "compat-listener", "compat-listener", false, facts[0], facts[0].CompletedAt.Add(time.Hour))
	if err != nil || retry != facts[0] {
		t.Fatalf("rollback retry changed the original exact receipt: %+v %v", retry, err)
	}
	heard, err := db.HeardCoverage(ctx, "compat-listener", "compat-station")
	if err != nil || !heard[facts[0].CoverageID] {
		t.Fatalf("exact completion no longer suppresses its station coverage: %+v %v", heard, err)
	}
	if !reflect.DeepEqual(stationQueueCompatibilitySnapshot(t, path), fixture.Database) {
		t.Fatal("startup, reads or idempotent retry changed existing schema or any stored row bytes")
	}
}

func stationQueueCompatibilityWrite(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	db, err := store.OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Seed the catalog while empty so subsequent application startup performs
	// no legacy data migration. This invokes no connector or provider.
	if err := db.EnsureCatalog(ctx, nil, 2, at); err != nil {
		t.Fatal(err)
	}
	if err := db.EnsureListenerSchema(ctx, at); err != nil {
		t.Fatal(err)
	}
	channel := domain.DefaultChannel()
	channel.ID = "compat-station"
	channel, err = db.EnsureChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Import(ctx, []domain.Article{{ID: "compat-report", URL: "https://fixture.invalid/station-queue", Publisher: "Fixture Wire", Title: "A fictional court ruling", Excerpt: "The court issued a fictional ruling.", PublishedAt: at.Add(-26 * time.Hour), RetrievedAt: at}}, at)
	if err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatalf("fixture story: %+v %v", stories, err)
	}
	story := stories[0]
	judgment := domain.StoryJudgment{Fit: true, Weight: "segment", Kind: "politics", Reason: "A substantive fictional decision.", Provider: "fixture", Model: "fixture", CacheKey: "compat-judge", EvidenceHash: "compat-evidence", BriefHash: "compat-brief", PromptVersion: "station-story-judge-v6", At: at}
	if claimed, err := db.ClaimStoryJudgment(ctx, channel, story.ID, judgment.CacheKey, "", false); err != nil || !claimed {
		t.Fatal("fixture judgment claim", claimed, err)
	}
	if err := db.SaveStoryJudgment(ctx, channel, story.ID, "", false, judgment); err != nil {
		t.Fatal(err)
	}
	segment := domain.Segment{ID: "compat-segment", StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: story.Development(), CacheKey: "compat-script", Title: story.Title, Sources: story.Sources, CreatedAt: at}
	coverage := domain.AutomaticCoverage(channel.ID, story.ID, "new", nil, story.LatestPublishedAt)
	// These are the new score magnitudes in unchanged stored fields. Older
	// readers must preserve them even though their live ranking differs.
	selection := domain.Selection{MatchedTopics: []string{"Policy"}, Publishers: []string{"Fixture Wire"}, AgeHours: 26, Reasons: []string{"Fixture immutable selection"}, Score: domain.SelectionScore{Importance: 4, Freshness: 1.4, Coverage: 3, Total: 8.4}}
	show := domain.Show{ID: "compat-show", ChannelID: channel.ID, CreatedAt: at, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: story.ID, Mode: "new", Coverage: &coverage, Selection: &selection}}}
	if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	heartbeat := store.ListeningHeartbeat{StationID: &channel.ID, Segments: []store.ListeningSegment{{SegmentID: segment.ID}}}
	if _, err := db.RecordListening(ctx, "compat-listener", "compat-session", heartbeat, at); err != nil {
		t.Fatal(err)
	}
	heartbeat.ListenedMS, heartbeat.Segments[0].ListenedMS = 4000, 4000
	heartbeat.Skips = []store.ListeningSkip{{SegmentID: segment.ID, PositionMS: 99000, DurationMS: 100000}}
	heartbeat.Ended = true
	if _, err := db.RecordListening(ctx, "compat-listener", "compat-session", heartbeat, at.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	mapped, err := db.StationCoverage(ctx, channel.ID, segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	request := domain.ExactCompletion{CompletionID: "compat-occurrence", StationID: channel.ID, PublicationID: mapped.PublicationID, SegmentID: segment.ID, Coverage: mapped.Coverage}
	if _, err := db.CompletePublication(ctx, "compat-listener", "compat-listener", false, request, at.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func stationQueueCompatibilityValues(t *testing.T, db *store.Store) map[string]json.RawMessage {
	t.Helper()
	ctx := context.Background()
	values := map[string]json.RawMessage{}
	record := func(key string, value any, err error) {
		if err != nil {
			t.Fatal(key, err)
		}
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(key, err)
		}
		values[key] = raw
	}
	channel, err := db.Channel(ctx, "compat-station")
	record("channel", channel, err)
	segment, err := db.Segment(ctx, "compat-segment")
	record("segment", segment, err)
	story, err := db.Story(ctx, segment.StoryID)
	record("story", story, err)
	show, err := db.Show(ctx, "compat-show")
	record("show", show, err)
	coverage, err := db.StationCoverage(ctx, channel.ID, segment.ID)
	record("coverage", coverage, err)
	judgment, err := db.StoryJudgment(ctx, "compat-judge")
	record("judgment", judgment, err)
	if !judgment.Fit || judgment.Weight != "segment" || judgment.Kind != "politics" || judgment.PromptVersion != "station-story-judge-v6" || judgment.Importance() != .65 {
		t.Fatalf("judge's unchanged v6 contract was lost: %+v", judgment)
	}
	facts, err := db.CompletionFacts(ctx, "compat-listener")
	record("completions", facts, err)
	history, err := db.History(ctx, "compat-listener")
	record("history", history, err)
	return values
}

// Preserve every table row's serialized column values, including raw JSON
// bytes, and every schema definition. Database file headers/WAL checkpoint
// bytes are intentionally outside the immutable data contract.
func stationQueueCompatibilitySnapshot(t *testing.T, path string) map[string][]string {
	t.Helper()
	raw, err := sql.Open("sqlite3", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	snapshot := map[string][]string{"schema": {}}
	rows, err := raw.Query("SELECT type,name,tbl_name,sql FROM sqlite_master ORDER BY type,name")
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var kind, name, table string
		var definition sql.NullString
		if err := rows.Scan(&kind, &name, &table, &definition); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal([]any{kind, name, table, definition})
		if err != nil {
			t.Fatal(err)
		}
		snapshot["schema"] = append(snapshot["schema"], string(encoded))
		if kind == "table" {
			tables = append(tables, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	for _, table := range tables {
		rows, err := raw.Query(`SELECT * FROM "` + strings.ReplaceAll(table, `"`, `""`) + `"`)
		if err != nil {
			t.Fatal(err)
		}
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		key := "rows:" + table
		snapshot[key] = []string{}
		for rows.Next() {
			values := make([]any, len(columns))
			targets := make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			if err := rows.Scan(targets...); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(values)
			if err != nil {
				t.Fatal(err)
			}
			snapshot[key] = append(snapshot[key], string(encoded))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		sort.Strings(snapshot[key])
	}
	return snapshot
}
