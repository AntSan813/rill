package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestFrameAssessmentLegacyClaimRemainsRetained(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-frame.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	station, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err = raw.ExecContext(ctx, "INSERT INTO frame_assessments(id,station_id,state) VALUES(?,?,'attempted')", "legacy-assessment", station.ID); err != nil {
		t.Fatal(err)
	}
	if err = db.ReleaseUnchargedFrameAssessment(ctx, "legacy-assessment", station.ID, "legacy-story"); err != nil {
		t.Fatal("legacy claim cannot be interpreted as a new ledger watermark", err)
	}
	if claimed, err := db.ClaimFrameAssessment(ctx, station.ID, "legacy-assessment"); err != nil || claimed {
		t.Fatal("legacy assessment allowed another purchase", claimed, err)
	}
}
