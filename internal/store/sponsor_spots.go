package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/insights"
)

func (s *Store) ensureSponsorSpotsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS sponsor_spots(
id TEXT PRIMARY KEY, data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sponsor_spot_plays(
listener_id TEXT NOT NULL, play_id TEXT NOT NULL, spot_id TEXT NOT NULL REFERENCES sponsor_spots(id),
audio_key TEXT NOT NULL, account_id TEXT, guest INTEGER NOT NULL CHECK(guest IN (0,1)),
test_traffic INTEGER NOT NULL CHECK(test_traffic IN (0,1)), started_at TEXT NOT NULL,
heard_ms INTEGER NOT NULL CHECK(heard_ms>=0), completed INTEGER NOT NULL CHECK(completed IN (0,1)),
updated_at TEXT NOT NULL, PRIMARY KEY(listener_id,play_id));
CREATE INDEX IF NOT EXISTS sponsor_spot_plays_spot_started ON sponsor_spot_plays(spot_id,started_at);
CREATE TABLE IF NOT EXISTS sponsor_spot_recordings(
spot_id TEXT NOT NULL REFERENCES sponsor_spots(id), audio_key TEXT NOT NULL,
duration_seconds REAL NOT NULL, PRIMARY KEY(spot_id,audio_key));`)
	return err
}

func sponsorSpot(ctx context.Context, q querier, id string) (advertising.SponsorSpot, error) {
	var raw string
	var value advertising.SponsorSpot
	err := q.QueryRowContext(ctx, `SELECT data FROM sponsor_spots WHERE id=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	err = json.Unmarshal([]byte(raw), &value)
	return value, err
}

func (s *Store) SponsorSpot(ctx context.Context, id string) (advertising.SponsorSpot, error) {
	return sponsorSpot(ctx, s.db, id)
}

func (s *Store) CreateSponsorSpot(ctx context.Context, value advertising.SponsorSpot, at time.Time) (advertising.SponsorSpot, error) {
	if value.Enabled {
		return value, advertising.ErrInvalidSponsorSpot
	}
	value.Recording = nil
	value, err := advertising.NormalizeSponsorSpot(value)
	if err != nil {
		return value, err
	}
	value.ID, value.Revision = rand.Text(), 1
	data, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO sponsor_spots(id,data,created_at,updated_at) VALUES(?,?,?,?)`, value.ID, string(data), at.UTC().Format(sqlTimeLayout), at.UTC().Format(sqlTimeLayout))
	return value, err
}

func saveSponsorSpot(ctx context.Context, tx *sql.Tx, value advertising.SponsorSpot, at time.Time) (advertising.SponsorSpot, error) {
	value, err := advertising.NormalizeSponsorSpot(value)
	if err != nil {
		return value, err
	}
	value.Revision++
	data, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sponsor_spots SET data=?,updated_at=? WHERE id=?`, string(data), at.UTC().Format(sqlTimeLayout), value.ID)
	return value, err
}

func (s *Store) SaveSponsorSpot(ctx context.Context, value advertising.SponsorSpot, expected int64, at time.Time) (advertising.SponsorSpot, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	previous, err := sponsorSpot(ctx, tx, value.ID)
	if err != nil {
		return value, err
	}
	if expected < 1 || previous.Revision != expected {
		return value, ErrConflict
	}
	value.Revision, value.Recording = previous.Revision, previous.Recording
	value, err = saveSponsorSpot(ctx, tx, value, at)
	if err != nil {
		return value, err
	}
	return value, tx.Commit()
}

func (s *Store) SaveSponsorRecording(ctx context.Context, id string, expected int64, recording advertising.SponsorRecording, at time.Time) (advertising.SponsorSpot, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return advertising.SponsorSpot{}, err
	}
	defer tx.Rollback()
	value, err := sponsorSpot(ctx, tx, id)
	if err != nil {
		return value, err
	}
	if expected < 1 || value.Revision != expected {
		return value, ErrConflict
	}
	if recording.Fingerprint != value.Fingerprint() || recording.AudioKey == "" || !advertising.ValidSponsorDuration(recording.DurationSeconds) {
		return value, advertising.ErrInvalidSponsorSpot
	}
	value.Recording = &recording
	value, err = saveSponsorSpot(ctx, tx, value, at)
	if err != nil {
		return value, err
	}
	// Retain every accepted key for administrator previews after another read.
	if _, err = tx.ExecContext(ctx, `INSERT INTO sponsor_spot_recordings(spot_id,audio_key,duration_seconds) VALUES(?,?,?) ON CONFLICT DO NOTHING`, id, recording.AudioKey, recording.DurationSeconds); err != nil {
		return value, err
	}
	return value, tx.Commit()
}

type SponsorSpotReport struct {
	Plays       int64 `json:"plays"`
	Completed   int64 `json:"completed"`
	Listeners   int64 `json:"listeners"`
	Plays7D     int64 `json:"plays_7d"`
	Completed7D int64 `json:"completed_7d"`
}

type SponsorSpotWithReport struct {
	advertising.SponsorSpot
	Report           SponsorSpotReport `json:"report"`
	RecordingCurrent bool              `json:"recording_current"`
}

func (s *Store) SponsorSpots(ctx context.Context, at time.Time) ([]SponsorSpotWithReport, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT s.data,COALESCE(p.plays,0),COALESCE(p.completed,0),COALESCE(p.listeners,0),COALESCE(p.plays_7d,0),COALESCE(p.completed_7d,0)
FROM sponsor_spots s LEFT JOIN (
SELECT spot_id,COUNT(*) plays,SUM(completed) completed,COUNT(DISTINCT listener_id) listeners,
SUM(CASE WHEN started_at>=? THEN 1 ELSE 0 END) plays_7d,
SUM(CASE WHEN started_at>=? THEN completed ELSE 0 END) completed_7d
FROM sponsor_spot_plays WHERE test_traffic=0 GROUP BY spot_id
) p ON p.spot_id=s.id ORDER BY s.created_at DESC,s.id DESC`, at.UTC().Add(-7*24*time.Hour).Format(sqlTimeLayout), at.UTC().Add(-7*24*time.Hour).Format(sqlTimeLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []SponsorSpotWithReport{}
	for rows.Next() {
		var raw string
		var value SponsorSpotWithReport
		if err := rows.Scan(&raw, &value.Report.Plays, &value.Report.Completed, &value.Report.Listeners, &value.Report.Plays7D, &value.Report.Completed7D); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &value.SponsorSpot); err != nil {
			return nil, err
		}
		value.RecordingCurrent = value.CurrentRecording()
		result = append(result, value)
	}
	return result, rows.Err()
}

func (s *Store) ActiveSponsorSpots(ctx context.Context, at time.Time) ([]advertising.SponsorSpot, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT data FROM sponsor_spots ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []advertising.SponsorSpot{}
	for rows.Next() {
		var raw string
		var value advertising.SponsorSpot
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			return nil, err
		}
		if value.Active(at) {
			result = append(result, value)
			if len(result) == advertising.ActiveSponsorLimit() {
				break
			}
		}
	}
	return result, rows.Err()
}

func (s *Store) SponsorAudioAllowed(ctx context.Context, id, key string, admin bool, at time.Time) (bool, error) {
	value, err := s.SponsorSpot(ctx, id)
	if err != nil {
		return false, err
	}
	if value.Active(at) && value.Recording.AudioKey == key {
		return true, nil
	}
	if !admin {
		return false, nil
	}
	var count int
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sponsor_spot_recordings WHERE spot_id=? AND audio_key=?`, id, key).Scan(&count)
	return count > 0, err
}

type SponsorPlay struct {
	PlayID    string `json:"play_id"`
	SpotID    string `json:"spot_id"`
	AudioKey  string `json:"audio_key"`
	HeardMS   int64  `json:"heard_ms"`
	Completed bool   `json:"completed"`
}

func (p SponsorPlay) Validate() error {
	if !validPlayKey(p.PlayID, insights.PlayIDMax) || p.SpotID == "" || p.AudioKey == "" || p.HeardMS < 0 {
		return ErrInvalidPlay
	}
	return nil
}

func (s *Store) RecordSponsorPlay(ctx context.Context, listener string, p SponsorPlay, guest bool, accountID string, at time.Time) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if listener == "" || guest && accountID != "" {
		return ErrInvalidPlay
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var spot, audioKey, account string
	var existingGuest bool
	err = tx.QueryRowContext(ctx, `SELECT spot_id,audio_key,COALESCE(account_id,''),guest FROM sponsor_spot_plays WHERE listener_id=? AND play_id=?`, listener, p.PlayID).Scan(&spot, &audioKey, &account, &existingGuest)
	if err == nil {
		if spot != p.SpotID || audioKey != p.AudioKey || account != accountID || existingGuest != guest {
			return ErrPlayChanged
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	testTraffic := false
	if errors.Is(err, sql.ErrNoRows) && accountID != "" {
		var accountListener string
		if err := tx.QueryRowContext(ctx, `SELECT listener_id FROM accounts WHERE id=? AND active=1`, accountID).Scan(&accountListener); errors.Is(err, sql.ErrNoRows) || err == nil && accountListener != listener {
			return ErrInvalidPlay
		} else if err != nil {
			return err
		}
		testTraffic, err = accountTestTraffic(ctx, tx, accountID)
		if err != nil {
			return err
		}
	}
	value, err := sponsorSpot(ctx, tx, p.SpotID)
	if err != nil {
		return err
	}
	if !value.Active(at) || value.Recording.AudioKey != p.AudioKey {
		return ErrNotFound
	}
	var accountValue any
	if accountID != "" {
		accountValue = accountID
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO sponsor_spot_plays(listener_id,play_id,spot_id,audio_key,account_id,guest,test_traffic,started_at,heard_ms,completed,updated_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(listener_id,play_id) DO UPDATE SET
heard_ms=MAX(sponsor_spot_plays.heard_ms,excluded.heard_ms),completed=MAX(sponsor_spot_plays.completed,excluded.completed),updated_at=MAX(sponsor_spot_plays.updated_at,excluded.updated_at)`, listener, p.PlayID, p.SpotID, p.AudioKey, accountValue, guest, testTraffic, at.UTC().Format(sqlTimeLayout), min(p.HeardMS, advertising.SponsorHeardLimit(value.Recording.DurationSeconds)), p.Completed, at.UTC().Format(sqlTimeLayout))
	if err != nil {
		return err
	}
	return tx.Commit()
}
