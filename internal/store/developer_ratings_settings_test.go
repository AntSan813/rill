package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

// The rollback binary's exact typed JSON shape deliberately has no new field.
type oldDeveloperSettings struct {
	Revision              int64     `json:"revision"`
	PrepareStories        string    `json:"prepare_stories"`
	PreparationDepth      int       `json:"preparation_depth"`
	StoryLength           string    `json:"story_length"`
	ShowStoryDetails      bool      `json:"show_story_details"`
	CatalogRefreshSeconds int       `json:"catalog_refresh_seconds,omitempty"`
	UpdatedAt             time.Time `json:"updated_at,omitzero"`
}

func oldDeveloperSave(t *testing.T, db *Store, at time.Time) {
	t.Helper()
	ctx := context.Background()
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT data FROM developer_settings WHERE id=1").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var old oldDeveloperSettings
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal("old decoder could not read new settings", err)
	}
	old.PreparationDepth = (old.PreparationDepth + 1) % 3
	old.Revision++
	old.UpdatedAt = at
	raw, err = json.Marshal(old)
	if err != nil || strings.Contains(string(raw), "segment_ratings") {
		t.Fatal("fixture does not match old typed writer", string(raw), err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO developer_settings(id,revision,data) VALUES(1,?,?) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,data=excluded.data", old.Revision, string(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO developer_settings_revisions(revision,data,actor_id,action,result) VALUES(?,?,?,?,?)", old.Revision, string(raw), "old-admin", "update", "success"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestSegmentRatingsSettingsSurviveOldDecoderAndWriter(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "rollback.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	at := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	value, err := db.SaveDeveloperSettings(ctx, domain.DeveloperSettingsPatch{Revision: 1, SegmentRatings: developerValue(true)}, "", true, at)
	if err != nil || !value.SegmentRatings || value.Revision != 2 {
		t.Fatal("enable did not follow typed settings save", value, err)
	}
	oldDeveloperSave(t, db, at.Add(time.Minute))
	oldDeveloperSave(t, db, at.Add(2*time.Minute))
	value, err = db.DeveloperSettings(ctx)
	if err != nil || !value.SegmentRatings || value.Revision != 4 || value.PreparationDepth != 1 {
		t.Fatal("old save reset new switch or lost old change", value, err)
	}
	var stored string
	if err := db.db.QueryRowContext(ctx, "SELECT data FROM developer_settings WHERE id=1").Scan(&stored); err != nil || strings.Contains(stored, "segment_ratings") {
		t.Fatal("read rewrote old settings JSON", stored, err)
	}
	db.Close()
	db, err = OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	value, err = db.DeveloperSettings(ctx)
	if err != nil || !value.SegmentRatings || value.Revision != 4 {
		t.Fatal("restart lost retained switch", value, err)
	}
	// A new-binary partial patch serializes the recovered switch explicitly.
	value, err = db.SaveDeveloperSettings(ctx, domain.DeveloperSettingsPatch{Revision: value.Revision, StoryLength: developerValue("short")}, "", true, at.Add(3*time.Minute))
	if err != nil || !value.SegmentRatings || value.Revision != 5 {
		t.Fatal("new partial patch dropped retained switch", value, err)
	}
	value, err = db.SaveDeveloperSettings(ctx, domain.DeveloperSettingsPatch{Revision: value.Revision, SegmentRatings: developerValue(false)}, "", true, at.Add(4*time.Minute))
	if err != nil || value.SegmentRatings || value.Revision != 6 {
		t.Fatal("explicit false did not close switch", value, err)
	}
	oldDeveloperSave(t, db, at.Add(5*time.Minute))
	value, err = db.DeveloperSettings(ctx)
	if err != nil || value.SegmentRatings || value.Revision != 7 {
		t.Fatal("rollback revived previous true", value, err)
	}
	unchanged, err := db.SaveDeveloperSettings(ctx, domain.DeveloperSettingsPatch{Revision: value.Revision, SegmentRatings: developerValue(false)}, "", true, at.Add(6*time.Minute))
	if err != nil || unchanged != value {
		t.Fatal("switch no-op advanced revision", unchanged, err)
	}
	history, err := db.DeveloperSettingsRevisions(ctx)
	if err != nil || len(history) != 6 {
		t.Fatal("lost settings audit", history, err)
	}
	for i, want := range []bool{false, false, true, true, true, true} {
		if history[i].SegmentRatings != want {
			t.Fatalf("revision %d ratings=%v, want %v", history[i].Revision, history[i].SegmentRatings, want)
		}
	}
	if history[0].ActorID != "old-admin" || history[1].ActorID != "local-admin" {
		t.Fatal("audit actor changed", history)
	}
}

func TestSegmentRatingsDefaultDoesNotUseFutureRevision(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "default.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	legacy := `{"revision":2,"prepare_stories":"on_play","preparation_depth":2,"story_length":"normal","show_story_details":true,"catalog_refresh_seconds":120}`
	if _, err := db.db.ExecContext(ctx, "INSERT INTO developer_settings(id,revision,data) VALUES(1,2,?)", legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, `INSERT INTO developer_settings_revisions(revision,data,actor_id,action,result) VALUES(3,'{"revision":3,"segment_ratings":true}','fixture','update','success')`); err != nil {
		t.Fatal(err)
	}
	value, err := db.DeveloperSettings(ctx)
	if err != nil || value.SegmentRatings || value.Revision != 2 {
		t.Fatal("legacy/default reader used a future revision", value, err)
	}
}
