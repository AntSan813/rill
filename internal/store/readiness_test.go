package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func readinessSaveMetadata() ReadinessRevision {
	return ReadinessRevision{
		SavedAt: time.Date(2026, 10, 24, 12, 0, 0, 0, time.FixedZone("fixture", 2*60*60)),
		SavedBy: "fixture-owner",
		Origin:  "owner",
	}
}

func readinessRevisionData(t *testing.T, db *Store, station string, revision int) string {
	t.Helper()
	var raw string
	if err := db.db.QueryRow("SELECT data FROM station_readiness_revisions WHERE station_id=? AND revision=?", station, revision).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func readinessChannelData(t *testing.T, db *Store, station string) (string, int) {
	t.Helper()
	var raw string
	var version int
	if err := db.db.QueryRow("SELECT data,version FROM channels WHERE id=?", station).Scan(&raw, &version); err != nil {
		t.Fatal(err)
	}
	return raw, version
}

func TestReadinessDefaultReadsDoNotWriteStationOrRevision(t *testing.T) {
	db, station, path := briefStoreFixture(t)
	ctx := context.Background()
	before, version := readinessChannelData(t, db, station.ID)
	for i := 0; i < 2; i++ {
		got, err := db.StationReadiness(ctx, station.ID)
		if err != nil || got.StationID != station.ID || got.Revision != 0 || got.SettingsVersion != version || got.Readiness.Preset != domain.ReadinessWhenListening || got.Readiness.Customize != nil {
			t.Fatal("unexpected unsaved readiness", got, err)
		}
		if !got.SavedAt.IsZero() || got.SavedBy != "" || got.Origin != "" {
			t.Fatal("default manufactured saved metadata", got)
		}
	}
	if _, err := db.StationReadiness(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing station returned a usable default", err)
	}
	reopened, err := OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var rows int
	if err := reopened.db.QueryRow("SELECT count(*) FROM station_readiness_revisions").Scan(&rows); err != nil || rows != 0 {
		t.Fatal("startup/read persisted default revisions", rows, err)
	}
	if after, currentVersion := readinessChannelData(t, reopened, station.ID); before != after || version != currentVersion {
		t.Fatal("read or reopen rewrote the station")
	}
}

func TestReadinessSavesKeepIndependentVersionsAndImmutableSnapshots(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	ctx := context.Background()
	before, version := readinessChannelData(t, db, station.ID)
	beforeHash := domain.JSONHash(station)
	stories, hours, days, share := 4, 72, 30, 0.25
	settings := domain.ReadinessSettings{Preset: domain.ReadinessAlwaysReady, Customize: &domain.ReadinessCustomize{
		StoriesKeptReady: &stories, KeepReadyHours: &hours, KeepOneReadyDays: &days,
		UpdateWhen: "immediately", AheadShare: &share,
	}}
	metadata := readinessSaveMetadata()
	first, err := db.SaveReadinessRevision(ctx, station.ID, 0, settings, metadata)
	if err != nil || first.Revision != 1 || first.SettingsVersion != version || first.StationID != station.ID || first.Readiness.Preset != settings.Preset {
		t.Fatal("first revision not saved", first, err)
	}
	if first.SavedBy != metadata.SavedBy || first.Origin != metadata.Origin || !first.SavedAt.Equal(metadata.SavedAt) || first.SavedAt.Location() != time.UTC {
		t.Fatal("saved metadata changed", first)
	}
	firstRaw := readinessRevisionData(t, db, station.ID, 1)
	// The returned snapshot and persisted revision must own their Customize
	// values, even if the caller keeps editing its original settings object.
	stories, hours, days, share = 2, 24, 7, 0.5
	settings.Customize.UpdateWhen = "when_listening"
	if first.Readiness.Customize == nil || *first.Readiness.Customize.StoriesKeptReady != 4 || *first.Readiness.Customize.KeepReadyHours != 72 || *first.Readiness.Customize.KeepOneReadyDays != 30 || *first.Readiness.Customize.AheadShare != 0.25 || first.Readiness.Customize.UpdateWhen != "immediately" {
		t.Fatal("caller mutation changed returned revision", first)
	}
	settings.Preset = domain.ReadinessWhenListening
	second, err := db.SaveReadinessRevision(ctx, station.ID, 1, settings, metadata)
	if err != nil || second.Revision != 2 || second.SettingsVersion != version {
		t.Fatal("second revision not saved independently", second, err)
	}
	if got := readinessRevisionData(t, db, station.ID, 1); got != firstRaw {
		t.Fatal("later save overwrote the first revision", got, firstRaw)
	}
	var rows int
	if err := db.db.QueryRow("SELECT count(*) FROM station_readiness_revisions WHERE station_id=?", station.ID).Scan(&rows); err != nil || rows != 2 {
		t.Fatal("readiness history was not appended", rows, err)
	}
	latest, err := db.StationReadiness(ctx, station.ID)
	if err != nil || latest.Revision != 2 || domain.JSONHash(latest.Readiness) != domain.JSONHash(settings) {
		t.Fatal("read did not load latest revision", latest, err)
	}
	current, err := db.Channel(ctx, station.ID)
	if err != nil || domain.JSONHash(current) != beforeHash {
		t.Fatal("readiness changed recording/channel identity", current, err)
	}
	if after, currentVersion := readinessChannelData(t, db, station.ID); after != before || currentVersion != version {
		t.Fatal("readiness saved channel settings")
	}
}

func TestReadinessSurvivesSiblingAndLegacyStationSaves(t *testing.T) {
	db, station, path := briefStoreFixture(t)
	ctx := context.Background()
	settings := domain.ReadinessSettings{Preset: domain.ReadinessOnPlay}
	first, err := db.SaveReadinessRevision(ctx, station.ID, 0, settings, readinessSaveMetadata())
	if err != nil {
		t.Fatal(err)
	}
	firstRaw := readinessRevisionData(t, db, station.ID, 1)
	for _, edit := range []func(*domain.Channel){
		func(c *domain.Channel) { c.Description = "Sibling metadata edit." },
		func(c *domain.Channel) { p := c.CurationSettings(); p.StoriesPerShow = 3; c.Curation = &p },
		func(c *domain.Channel) { c.Hosts[0].Delivery = "Calm and clear." },
	} {
		edit(&station)
		station, err = db.SaveChannel(ctx, station, station.SettingsVersion)
		if err != nil {
			t.Fatal(err)
		}
		read, err := db.StationReadiness(ctx, station.ID)
		if err != nil || read.Revision != 1 || read.SettingsVersion != first.SettingsVersion || read.Readiness.Preset != settings.Preset || readinessRevisionData(t, db, station.ID, 1) != firstRaw {
			t.Fatal("sibling save changed readiness", read, err)
		}
	}
	settings.Preset = domain.ReadinessAlwaysReady
	second, err := db.SaveReadinessRevision(ctx, station.ID, 1, settings, readinessSaveMetadata())
	if err != nil || second.SettingsVersion != station.SettingsVersion || second.Revision != 2 {
		t.Fatal("readiness did not capture current settings version", second, err)
	}
	raw, _ := readinessChannelData(t, db, station.ID)
	if strings.Contains(raw, "readiness") {
		t.Fatal("readiness leaked into station JSON", raw)
	}
	// An old binary only writes channels.data and cannot drop side-table state.
	var legacy domain.Channel
	if err := json.Unmarshal([]byte(raw), &legacy); err != nil {
		t.Fatal(err)
	}
	legacy.Description, legacy.SettingsVersion = "Saved by an older binary.", legacy.SettingsVersion+1
	legacyRaw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec("UPDATE channels SET version=?,data=? WHERE id=?", legacy.SettingsVersion, string(legacyRaw), station.ID); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	read, err := reopened.StationReadiness(ctx, station.ID)
	if err != nil || read.Revision != 2 || read.SettingsVersion != second.SettingsVersion || read.Readiness.Preset != settings.Preset || readinessRevisionData(t, reopened, station.ID, 1) != firstRaw {
		t.Fatal("legacy rewrite/reopen lost readiness", read, err)
	}
	current, err := reopened.Channel(ctx, station.ID)
	if err != nil || current.Description != legacy.Description || current.SettingsVersion != legacy.SettingsVersion {
		t.Fatal("reopening readiness rewrote a legacy station save", current, err)
	}
}

func TestReadinessRejectedSavesAreAtomic(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	ctx := context.Background()
	settings := domain.DefaultReadinessSettings()
	if _, err := db.SaveReadinessRevision(ctx, station.ID, -1, settings, readinessSaveMetadata()); !errors.Is(err, ErrConflict) {
		t.Fatal("negative initial revision accepted", err)
	}
	if _, err := db.SaveReadinessRevision(ctx, station.ID, 0, settings, readinessSaveMetadata()); err != nil {
		t.Fatal(err)
	}
	before, version := readinessChannelData(t, db, station.ID)
	firstRaw := readinessRevisionData(t, db, station.ID, 1)
	badStories := 6
	badOrigin := readinessSaveMetadata()
	badOrigin.Origin = "browser"
	cases := []struct {
		name     string
		station  string
		expected int
		settings domain.ReadinessSettings
		metadata ReadinessRevision
		want     error
	}{
		{"stale", station.ID, 0, settings, readinessSaveMetadata(), ErrConflict},
		{"negative", station.ID, -1, settings, readinessSaveMetadata(), ErrConflict},
		{"ahead", station.ID, 2, settings, readinessSaveMetadata(), ErrConflict},
		{"missing station", "missing", 0, settings, readinessSaveMetadata(), ErrNotFound},
		{"unknown preset", station.ID, 1, domain.ReadinessSettings{Preset: "surprise"}, readinessSaveMetadata(), nil},
		{"missing preset", station.ID, 1, domain.ReadinessSettings{}, readinessSaveMetadata(), nil},
		{"invalid customize", station.ID, 1, domain.ReadinessSettings{Preset: domain.ReadinessAlwaysReady, Customize: &domain.ReadinessCustomize{StoriesKeptReady: &badStories}}, readinessSaveMetadata(), nil},
		{"unknown origin", station.ID, 1, settings, badOrigin, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := db.SaveReadinessRevision(ctx, tc.station, tc.expected, tc.settings, tc.metadata); err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatal("invalid save was not rejected", err)
			}
			if after, currentVersion := readinessChannelData(t, db, station.ID); after != before || currentVersion != version || readinessRevisionData(t, db, station.ID, 1) != firstRaw {
				t.Fatal("failed save changed persisted state")
			}
			var rows int
			if err := db.db.QueryRow("SELECT count(*) FROM station_readiness_revisions").Scan(&rows); err != nil || rows != 1 {
				t.Fatal("failed save appended a revision", rows, err)
			}
		})
	}
}

func TestReadinessConcurrentSavesHaveOneWinner(t *testing.T) {
	db, station, path := briefStoreFixture(t)
	other, err := OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	before, version := readinessChannelData(t, db, station.ID)
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, writer := range []*Store{db, other} {
		wg.Add(1)
		go func(writer *Store) {
			defer wg.Done()
			<-start
			_, err := writer.SaveReadinessRevision(context.Background(), station.ID, 0, domain.DefaultReadinessSettings(), readinessSaveMetadata())
			results <- err
		}(writer)
	}
	close(start)
	wg.Wait()
	close(results)
	var successes, conflicts int
	for err := range results {
		if err == nil {
			successes++
		} else if errors.Is(err, ErrConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	var rows int
	if err := db.db.QueryRow("SELECT count(*) FROM station_readiness_revisions WHERE station_id=?", station.ID).Scan(&rows); err != nil || rows != 1 || successes != 1 || conflicts != 1 {
		t.Fatal("concurrent saves did not have exactly one winner", successes, conflicts, rows, err)
	}
	if after, currentVersion := readinessChannelData(t, db, station.ID); after != before || currentVersion != version {
		t.Fatal("concurrent readiness save changed station identity")
	}
}

func TestReadinessSessionsUseAudibleStationHistoryAndRealTimestampBounds(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 24, 12, 30, 0, 0, time.UTC)
	if err := db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	other := domain.DefaultChannel()
	other.ID, other.Name = "other-station", "Other station"
	if _, err := db.EnsureChannel(ctx, other); err != nil {
		t.Fatal(err)
	}
	stamp := func(at time.Time) string { return at.Format(time.RFC3339Nano) }
	cases := []struct {
		listener string
		station  any
		started  time.Time
		updated  time.Time
		ms       int64
		ended    bool
		want     bool
	}{
		{"at-now", station.ID, now.Add(-time.Minute), now, 1, false, true},
		{"ended-offset", station.ID, now.Add(-time.Hour).In(time.FixedZone("plus14", 14*60*60)), now.Add(-time.Second).In(time.FixedZone("plus14", 14*60*60)), 20_000, true, true},
		{"legacy-rfc3339", station.ID, now.Add(-3 * time.Hour), now.Add(-2 * time.Hour), 40_000, true, true},
		{"old-start-new-heartbeat", station.ID, now.Add(-90 * 24 * time.Hour), now.Add(-3 * time.Hour), 100_000, true, true},
		{"at-lower-bound", station.ID, now.Add(-domain.AlwaysReadyStop - time.Hour), now.Add(-domain.AlwaysReadyStop), 30_000, true, true},
		{"before-lower-bound", station.ID, now.Add(-domain.AlwaysReadyStop - time.Hour), now.Add(-domain.AlwaysReadyStop - time.Second), 30_000, true, false},
		{"future-offset", station.ID, now.Add(-time.Hour), now.Add(time.Second).In(time.FixedZone("minus12", -12*60*60)), 30_000, false, false},
		{"silent", station.ID, now.Add(-time.Minute), now, 0, false, false},
		{"other-station", other.ID, now.Add(-time.Minute), now, 30_000, false, false},
		{"library", nil, now.Add(-time.Minute), now, 30_000, false, false},
	}
	want := map[string]domain.ReadinessSession{}
	for _, tc := range cases {
		if _, err := db.db.Exec(`INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended) VALUES(?,?,?,?,?,?,?)`, tc.listener, "run", tc.station, stamp(tc.started), stamp(tc.updated), tc.ms, tc.ended); err != nil {
			t.Fatal(err)
		}
		if tc.want {
			want[tc.listener] = domain.ReadinessSession{ListenerID: tc.listener, StartedAt: tc.started, UpdatedAt: tc.updated, ListenedMS: tc.ms, Ended: tc.ended}
		}
	}
	got, err := db.ReadinessSessions(ctx, station.ID, now)
	if err != nil || len(got) != len(want) {
		t.Fatal("unexpected audible station history", got, err)
	}
	for _, session := range got {
		expected, ok := want[session.ListenerID]
		if !ok || !session.StartedAt.Equal(expected.StartedAt) || !session.UpdatedAt.Equal(expected.UpdatedAt) || session.ListenedMS != expected.ListenedMS || session.Ended != expected.Ended {
			t.Fatal("session history changed or leaked", session, expected)
		}
		delete(want, session.ListenerID)
	}
	if len(want) != 0 {
		t.Fatal("missing eligible history", want)
	}
}
