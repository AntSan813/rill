package store

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/AntSan813/rill/internal/insights"
)

const listenerPlaysDDL = `CREATE TABLE IF NOT EXISTS listener_plays(
listener_id TEXT NOT NULL, play_id TEXT NOT NULL, session_id TEXT NOT NULL,
station_id TEXT NOT NULL REFERENCES channels(id), segment_id TEXT NOT NULL REFERENCES segments(id),
publication_id TEXT, account_id TEXT REFERENCES accounts(id),
test_traffic INTEGER NOT NULL CHECK(test_traffic IN (0,1)), guest INTEGER NOT NULL CHECK(guest IN (0,1)),
started_at TEXT NOT NULL, first_audio_ms INTEGER,
ended_at TEXT, end_reason TEXT, end_position_ms INTEGER, duration_ms INTEGER,
audible_ms INTEGER NOT NULL DEFAULT 0, covered_mask INTEGER NOT NULL DEFAULT 0,
timezone TEXT NOT NULL, client TEXT NOT NULL, control TEXT NOT NULL,
player_style TEXT NOT NULL, lighter_visuals INTEGER NOT NULL CHECK(lighter_visuals IN (0,1)),
updated_at TEXT NOT NULL, PRIMARY KEY(listener_id,play_id));`

const listenerActivityHoursDDL = `CREATE TABLE IF NOT EXISTS listener_activity_hours(
listener_id TEXT NOT NULL, session_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id),
hour TEXT NOT NULL, listened_ms INTEGER NOT NULL CHECK(listened_ms>0),
PRIMARY KEY(listener_id,session_id,segment_id,hour));`

const clientErrorsDDL = `CREATE TABLE IF NOT EXISTS client_errors(
id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, fingerprint TEXT NOT NULL,
kind TEXT NOT NULL, name TEXT NOT NULL, code TEXT NOT NULL, frame TEXT NOT NULL,
build TEXT NOT NULL, route TEXT NOT NULL, client TEXT NOT NULL,
play_id TEXT NOT NULL, station_id TEXT NOT NULL, listener_key TEXT NOT NULL);`

func (s *Store) ensureListenerTelemetrySchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, listenerPlaysDDL+"\n"+listenerActivityHoursDDL+"\n"+clientErrorsDDL+`
CREATE INDEX IF NOT EXISTS listener_plays_started ON listener_plays(started_at);
CREATE INDEX IF NOT EXISTS listener_plays_station_started ON listener_plays(station_id,started_at);
CREATE INDEX IF NOT EXISTS listener_plays_segment ON listener_plays(segment_id);
CREATE INDEX IF NOT EXISTS listener_plays_listener_started ON listener_plays(listener_id,started_at);
CREATE INDEX IF NOT EXISTS listener_plays_ended ON listener_plays(ended_at);
CREATE INDEX IF NOT EXISTS listener_activity_hours_hour ON listener_activity_hours(hour);
CREATE INDEX IF NOT EXISTS client_errors_at ON client_errors(at);
CREATE INDEX IF NOT EXISTS client_errors_fingerprint_at ON client_errors(fingerprint,at);`)
	return err
}

// GuestListenerID never persists the caller's raw anonymous device identifier.
func GuestListenerID(device string) string {
	return fmt.Sprintf("guest:%x", sha256.Sum256([]byte(device)))
}

// ClientErrorListenerKey is a one-way diagnostic key, never a raw listener ID.
func ClientErrorListenerKey(listener string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(listener)))
}

// PruneListenerTelemetry is called only by the existing leader-owned insights
// pass. Every table has its own small batch so one backlog cannot starve another.
func (s *Store) PruneListenerTelemetry(ctx context.Context, now time.Time) error {
	playCutoff := now.UTC().Add(-time.Duration(insights.PlaysRetentionDays) * 24 * time.Hour)
	// Hours are stored in RFC3339 at whole-hour precision. Round a fractional
	// cutoff upward so lexical comparisons implement strict hour-start < cutoff.
	hourCutoff := playCutoff.Truncate(time.Hour)
	if playCutoff.After(hourCutoff) {
		hourCutoff = hourCutoff.Add(time.Hour)
	}
	for _, spec := range []struct{ table, clock, cutoff string }{
		{"listener_plays", "started_at", playCutoff.Format(sqlTimeLayout)},
		{"listener_activity_hours", "hour", hourCutoff.Format(time.RFC3339)},
		{"client_errors", "at", now.UTC().Add(-time.Duration(insights.ClientErrorsRetentionDays) * 24 * time.Hour).Format(sqlTimeLayout)},
	} {
		_, err := s.db.ExecContext(ctx, `DELETE FROM `+spec.table+` WHERE rowid IN (SELECT rowid FROM `+spec.table+` WHERE `+spec.clock+`<? ORDER BY `+spec.clock+` LIMIT ?)`, spec.cutoff, insights.InsightPruneBatchSize)
		if err != nil {
			return err
		}
	}
	return nil
}
