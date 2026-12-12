package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

var (
	ErrInvalidPlay = errors.New("invalid listener play")
	ErrPlayChanged = errors.New("play identity changed")
	playKey        = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

type PlayEnd struct {
	Reason      string `json:"reason"`
	PositionMS  int64  `json:"position_ms"`
	DurationMS  int64  `json:"duration_ms"`
	AudibleMS   int64  `json:"audible_ms"`
	CoveredMask int64  `json:"covered_mask"`
}

type Play struct {
	PlayID         string   `json:"play_id"`
	SessionID      string   `json:"session_id"`
	StationID      string   `json:"station_id"`
	SegmentID      string   `json:"segment_id"`
	PublicationID  string   `json:"publication_id,omitempty"`
	Timezone       string   `json:"timezone"`
	Client         string   `json:"client"`
	Control        string   `json:"control,omitempty"`
	PlayerStyle    string   `json:"player_style,omitempty"`
	LighterVisuals bool     `json:"lighter_visuals,omitempty"`
	FirstAudioMS   *int64   `json:"first_audio_ms,omitempty"`
	End            *PlayEnd `json:"end,omitempty"`
}

func validPlayKey(value string, limit int) bool {
	return len(value) > 0 && len(value) <= limit && playKey.MatchString(value)
}

func validTelemetryClient(value string) bool {
	switch value {
	case "phone_browser", "tablet_browser", "desktop_browser", "installed_app", "unknown":
		return true
	}
	return false
}

func (p Play) Validate() error {
	if !validPlayKey(p.PlayID, insights.PlayIDMax) || !validPlayKey(p.SessionID, insights.PlaySessionIDMax) || p.StationID == "" || p.SegmentID == "" || p.Timezone == "" || len(p.Timezone) > insights.PlayTimezoneMax || p.Timezone == "Local" || !validTelemetryClient(p.Client) {
		return ErrInvalidPlay
	}
	if _, err := time.LoadLocation(p.Timezone); err != nil {
		return ErrInvalidPlay
	}
	if p.Control != "" && p.Control != "screen" && p.Control != "lock_screen" && p.Control != "car" && p.Control != "unknown" || p.PlayerStyle != "" && !domain.ValidPlayerStyle(p.PlayerStyle) {
		return ErrInvalidPlay
	}
	bounded := func(ms int64) bool { return ms >= 0 && ms <= insights.PlayClockMaxMS }
	if p.FirstAudioMS != nil && !bounded(*p.FirstAudioMS) {
		return ErrInvalidPlay
	}
	if p.End != nil {
		switch p.End.Reason {
		case "completed", "skipped", "paused", "stopped", "station_changed", "error", "unknown":
		default:
			return ErrInvalidPlay
		}
		if !bounded(p.End.PositionMS) || !bounded(p.End.DurationMS) || !bounded(p.End.AudibleMS) || p.End.CoveredMask < 0 || p.End.CoveredMask > insights.PlayCoveredMaskMax {
			return ErrInvalidPlay
		}
		if p.End.DurationMS > 0 && p.End.PositionMS > p.End.DurationMS+insights.PlayPositionToleranceMS {
			return ErrInvalidPlay
		}
	}
	return nil
}

// RecordPlay is independent of heartbeat delivery. Context and account/test
// provenance are pinned on first receipt; later observations can only add data.
func (s *Store) RecordPlay(ctx context.Context, listener string, p Play, guest bool, accountID string, now time.Time) error {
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
	var session, station, segment, publication, account string
	var existingGuest bool
	err = tx.QueryRowContext(ctx, `SELECT session_id,station_id,segment_id,COALESCE(publication_id,''),COALESCE(account_id,''),guest FROM listener_plays WHERE listener_id=? AND play_id=?`, listener, p.PlayID).Scan(&session, &station, &segment, &publication, &account, &existingGuest)
	if err == nil {
		if session != p.SessionID || station != p.StationID || segment != p.SegmentID || publication != p.PublicationID || account != accountID || existingGuest != guest {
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
	var endedAt, endReason, position, duration any
	var audible, mask int64
	if p.End != nil {
		endedAt, endReason, position, duration = now.UTC().Format(sqlTimeLayout), p.End.Reason, p.End.PositionMS, p.End.DurationMS
		audible, mask = p.End.AudibleMS, p.End.CoveredMask
	}
	control := p.Control
	if control == "" {
		control = "unknown"
	}
	var accountValue, publicationValue any
	if accountID != "" {
		accountValue = accountID
	}
	if p.PublicationID != "" {
		publicationValue = p.PublicationID
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO listener_plays(
listener_id,play_id,session_id,station_id,segment_id,publication_id,account_id,test_traffic,guest,
started_at,first_audio_ms,ended_at,end_reason,end_position_ms,duration_ms,audible_ms,covered_mask,
timezone,client,control,player_style,lighter_visuals,updated_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(listener_id,play_id) DO UPDATE SET
first_audio_ms=COALESCE(listener_plays.first_audio_ms,excluded.first_audio_ms),
ended_at=COALESCE(listener_plays.ended_at,excluded.ended_at),
end_reason=CASE WHEN listener_plays.ended_at IS NULL THEN excluded.end_reason ELSE listener_plays.end_reason END,
end_position_ms=CASE WHEN listener_plays.ended_at IS NULL THEN excluded.end_position_ms ELSE listener_plays.end_position_ms END,
duration_ms=CASE WHEN listener_plays.ended_at IS NULL THEN excluded.duration_ms ELSE listener_plays.duration_ms END,
audible_ms=MAX(listener_plays.audible_ms,excluded.audible_ms),
covered_mask=listener_plays.covered_mask | excluded.covered_mask,
updated_at=MAX(listener_plays.updated_at,excluded.updated_at)
WHERE (listener_plays.first_audio_ms IS NULL AND excluded.first_audio_ms IS NOT NULL)
 OR (listener_plays.ended_at IS NULL AND excluded.ended_at IS NOT NULL)
 OR excluded.audible_ms>listener_plays.audible_ms
 OR (listener_plays.covered_mask | excluded.covered_mask)!=listener_plays.covered_mask`,
		listener, p.PlayID, p.SessionID, p.StationID, p.SegmentID, publicationValue, accountValue, testTraffic, guest,
		now.UTC().Format(sqlTimeLayout), p.FirstAudioMS, endedAt, endReason, position, duration, audible, mask,
		p.Timezone, p.Client, control, p.PlayerStyle, p.LighterVisuals, now.UTC().Format(sqlTimeLayout))
	if err != nil {
		return err
	}
	return tx.Commit()
}
