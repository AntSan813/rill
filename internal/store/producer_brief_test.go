package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func briefStoreFixture(t *testing.T) (*Store, domain.Channel, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "brief.sqlite")
	db, err := OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	channel := domain.DefaultChannel()
	channel.Brief, channel.WritingInstructions = " Legacy mission. ", " Legacy style. "
	channel, err = db.EnsureChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.EnsureCatalog(ctx, nil, 2, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	channel, err = db.Channel(ctx, channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	return db, channel, path
}

func fullStoredBrief() domain.ProducerBrief {
	brief := domain.DefaultProducerBrief()
	brief.Persona.Archetype = "explainer"
	brief.Audience.Knowledge, brief.Audience.Wants = "informed", []string{"stay_current"}
	brief.Mission.Statement = "Explain research for busy engineers."
	return brief
}

func briefSaveMetadata() BriefRevision {
	return BriefRevision{SavedAt: time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC), SavedBy: "fixture-owner", Origin: "owner"}
}

func storedBriefData(t *testing.T, db *Store, station string) string {
	t.Helper()
	var data string
	if err := db.db.QueryRow("SELECT data FROM station_brief_revisions WHERE station_id=? ORDER BY revision DESC LIMIT 1", station).Scan(&data); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestProducerBriefReadsDoNotMigrateLegacyRows(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	var before, after string
	if err := db.db.QueryRow("SELECT data FROM channels WHERE id=?", station.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		read, err := db.Channel(context.Background(), station.ID)
		if err != nil || read.ProducerBrief != nil || read.ProducerBriefRevision != 0 {
			t.Fatal(read, err)
		}
		brief, derived := read.EffectiveProducerBrief()
		if !derived || brief.Mission.Statement != "Legacy mission." || brief.Style.Notes != "Legacy style." {
			t.Fatal(brief, derived)
		}
		stations, err := db.Channels(context.Background())
		if err != nil || len(stations) != 1 || stations[0].ProducerBrief != nil {
			t.Fatal(stations, err)
		}
	}
	if err := db.db.QueryRow("SELECT data FROM channels WHERE id=?", station.ID).Scan(&after); err != nil || before != after {
		t.Fatal("read rewrote legacy channel", err)
	}
	rows, err := db.BriefRevisions(context.Background(), station.ID, domain.BriefRevisionsListed)
	if err != nil || len(rows) != 0 || rows == nil {
		t.Fatal("read persisted derivation", rows, err)
	}
}

func TestProducerBriefSideTableSurvivesSiblingAndOldBinarySaves(t *testing.T) {
	db, station, path := briefStoreFixture(t)
	ctx := context.Background()
	brief := fullStoredBrief()
	station.ProducerBrief = &brief
	saved, err := db.SaveChannelWithBriefRevision(ctx, station, station.SettingsVersion, 0, briefSaveMetadata())
	if err != nil || saved.ProducerBriefRevision != 1 || saved.ProducerBrief == nil || saved.ProducerBrief.Grandfathered {
		t.Fatal(saved, err)
	}
	original := storedBriefData(t, db, station.ID)
	// The persisted channel and ordinary Channel JSON must never contain brief
	// fields, including snapshots frozen by pre-brief production paths.
	var raw string
	if err := db.db.QueryRow("SELECT data FROM channels WHERE id=?", station.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(saved)
	if err != nil || strings.Contains(raw, "producer_brief") || strings.Contains(string(encoded), "producer_brief") {
		t.Fatal("brief leaked into channel JSON", raw, string(encoded), err)
	}
	if saved.Brief != station.Brief || saved.WritingInstructions != station.WritingInstructions {
		t.Fatal("brief save rewrote legacy guidance")
	}
	for _, edit := range []func(*domain.Channel){
		func(c *domain.Channel) { c.Description = "Sibling metadata edit." },
		func(c *domain.Channel) { p := c.CurationSettings(); p.StoriesPerShow = 3; c.Curation = &p },
		func(c *domain.Channel) { c.Hosts[0].Delivery = "Calm and clear." },
	} {
		edit(&saved)
		wrong := domain.DefaultProducerBrief()
		saved.ProducerBrief, saved.ProducerBriefRevision = &wrong, 999
		saved, err = db.SaveChannel(ctx, saved, saved.SettingsVersion)
		if err != nil || saved.ProducerBriefRevision != 1 || saved.ProducerBrief == nil || saved.ProducerBrief.Mission.Statement != brief.Mission.Statement || storedBriefData(t, db, station.ID) != original {
			t.Fatal("sibling save replaced brief", saved, err)
		}
	}
	// A genuinely legacy writer knows only channels.data, not the side table.
	var legacy domain.Channel
	if err := db.db.QueryRow("SELECT data FROM channels WHERE id=?", station.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(raw), &legacy); err != nil {
		t.Fatal(err)
	}
	legacy.Description, legacy.SettingsVersion = "Saved by an older binary.", legacy.SettingsVersion+1
	legacyRaw, _ := json.Marshal(legacy)
	if _, err := db.db.Exec("UPDATE channels SET version=?,data=? WHERE id=?", legacy.SettingsVersion, string(legacyRaw), station.ID); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	read, err := reopened.Channel(ctx, station.ID)
	if err != nil || read.Description != legacy.Description || read.ProducerBriefRevision != 1 || read.ProducerBrief == nil || read.ProducerBrief.Mission.Statement != brief.Mission.Statement || storedBriefData(t, reopened, station.ID) != original {
		t.Fatal("legacy rewrite lost side-table brief", read, err)
	}
	all, err := reopened.Channels(ctx)
	if err != nil || len(all) != 1 || all[0].ProducerBriefRevision != 1 || domain.JSONHash(all[0].ProducerBrief) != domain.JSONHash(read.ProducerBrief) {
		t.Fatal("list failed to load latest brief", all, err)
	}
	creator, err := creatorStation(ctx, reopened.db, station.ID, "", true, true)
	if err != nil || creator.ProducerBriefRevision != 1 {
		t.Fatal("creator read lost saved brief", creator, err)
	}
}

func TestProducerBriefRevisionConflictsAndFailedSettingsAreAtomic(t *testing.T) {
	db, channel, _ := briefStoreFixture(t)
	ctx := context.Background()
	brief := fullStoredBrief()
	channel.ProducerBrief = &brief
	saved, err := db.SaveChannelWithBriefRevision(ctx, channel, channel.SettingsVersion, 0, briefSaveMetadata())
	if err != nil {
		t.Fatal(err)
	}
	var before string
	if err := db.db.QueryRow("SELECT data FROM channels WHERE id=?", channel.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for _, versions := range [][2]int{{channel.SettingsVersion, 1}, {saved.SettingsVersion, 0}, {saved.SettingsVersion, -1}, {0, 1}} {
		next := saved
		next.Name = "Must never be committed"
		if _, err := db.SaveChannelWithBriefRevision(ctx, next, versions[0], versions[1], briefSaveMetadata()); !errors.Is(err, ErrConflict) {
			t.Fatal("stale versions accepted", versions, err)
		}
	}
	// Fail after the UPDATE by trying to attach a missing topic. This exercises
	// rollback of the real shared settings-save path, not a test-only guard.
	invalid := saved
	invalid.Name, invalid.TopicIDs = "Must roll back", []string{"missing-topic"}
	if _, err := db.SaveChannelWithBriefRevision(ctx, invalid, saved.SettingsVersion, 1, briefSaveMetadata()); err == nil {
		t.Fatal("invalid topic unexpectedly saved")
	}
	var after string
	if err := db.db.QueryRow("SELECT data FROM channels WHERE id=?", channel.ID).Scan(&after); err != nil || before != after {
		t.Fatal("failed settings update was committed", err)
	}
	rows, err := db.BriefRevisions(ctx, channel.ID, domain.BriefRevisionsListed)
	if err != nil || len(rows) != 1 {
		t.Fatal("failed save appended history", rows, err)
	}
	if rows[0].Revision != 1 || rows[0].SavedBy != "fixture-owner" || rows[0].Origin != "owner" || rows[0].SettingsVersion != saved.SettingsVersion || !rows[0].SavedAt.Equal(briefSaveMetadata().SavedAt) {
		t.Fatal("revision metadata incorrect", rows[0])
	}
}

func TestProducerBriefRevisionListingIsBoundedWithoutPruning(t *testing.T) {
	db, station, _ := briefStoreFixture(t)
	ctx := context.Background()
	brief := fullStoredBrief()
	station.ProducerBrief = &brief
	const total = 25
	for i := 1; i <= total; i++ {
		next := *station.ProducerBrief
		next.Style.Notes = fmt.Sprintf("Revision %d", i)
		station.ProducerBrief = &next
		var err error
		station, err = db.SaveChannelWithBriefRevision(ctx, station, station.SettingsVersion, i-1, briefSaveMetadata())
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, limit := range []int{-1, 0, 1, domain.BriefRevisionsListed, 100} {
		want := limit
		if want <= 0 || want > domain.BriefRevisionsListed {
			want = domain.BriefRevisionsListed
		}
		rows, err := db.BriefRevisions(ctx, station.ID, limit)
		if err != nil || len(rows) != want {
			t.Fatal("wrong history bound", limit, len(rows), err)
		}
		for i, row := range rows {
			if row.Revision != total-i || row.ProducerBrief.Style.Notes != fmt.Sprintf("Revision %d", total-i) {
				t.Fatal("history not newest-first", rows)
			}
		}
	}
	var count int
	if err := db.db.QueryRow("SELECT count(*) FROM station_brief_revisions WHERE station_id=?", station.ID).Scan(&count); err != nil || count != total {
		t.Fatal("history rows were pruned", count, err)
	}
}

func TestProducerBriefConcurrentSavesHaveOneWinner(t *testing.T) {
	db, station, path := briefStoreFixture(t)
	other, err := OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	brief := fullStoredBrief()
	station.ProducerBrief = &brief
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, writer := range []*Store{db, other} {
		wg.Add(1)
		go func(writer *Store) {
			defer wg.Done()
			<-start
			_, err := writer.SaveChannelWithBriefRevision(context.Background(), station, station.SettingsVersion, 0, briefSaveMetadata())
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
	rows, err := db.BriefRevisions(context.Background(), station.ID, domain.BriefRevisionsListed)
	if successes != 1 || conflicts != 1 || err != nil || len(rows) != 1 {
		t.Fatal("concurrent save duplicated a revision", successes, conflicts, rows, err)
	}
}
