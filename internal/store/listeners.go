package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

var ErrInvalidListening = errors.New("invalid listening heartbeat")
var ErrListenerSessionNotStarted = errors.New("listening session must start at zero")

const (
	// Bound each heartbeat while allowing cumulative skips across a listening session.
	maxListeningSkips = 50
	// Reject implausible recording durations without depending on mutable media metadata.
	maxListeningSkipDurationMS = int64(2 * time.Hour / time.Millisecond)
	// Media clocks can finish just beyond the reported duration.
	listeningSkipPositionToleranceMS = int64(1500)
	// Bound each heartbeat while allowing waits to accumulate across a session.
	maxListeningWaits = 50
	// Retain slow preparation observations while rejecting implausibly long waits.
	maxListeningWaitMS = int64(2 * time.Hour / time.Millisecond)
)

// Listener identity belongs to this local browser prototype, not an authenticated account.
type ListenerPreferences struct {
	Version            int      `json:"version"`
	FavoriteStationIDs []string `json:"favorite_station_ids"`
	PlaybackRate       float64  `json:"playback_rate"`
	Volume             float64  `json:"volume"`
	TransitionStyle    string   `json:"transition_style"`
	PlayerStyle        string   `json:"player_style"`
}

// Patches keep unrelated preferences intact when separate controls save concurrently.
type ListenerPreferencePatch struct {
	FavoriteStationIDs *[]string `json:"favorite_station_ids"`
	PlaybackRate       *float64  `json:"playback_rate"`
	Volume             *float64  `json:"volume"`
	TransitionStyle    *string   `json:"transition_style"`
	PlayerStyle        *string   `json:"player_style"`
}

type ListeningSegment struct {
	SegmentID  string `json:"segment_id"`
	ListenedMS int64  `json:"listened_ms"`
}

type ListeningSkip struct {
	SegmentID  string `json:"segment_id"`
	PositionMS int64  `json:"position_ms"`
	DurationMS int64  `json:"duration_ms"`
}

type ListeningWait struct {
	Kind      string `json:"kind"`
	MS        int64  `json:"ms"`
	SegmentID string `json:"segment_id"`
}

// Listening time is a complete cumulative snapshot; skips and waits are events.
type ListeningHeartbeat struct {
	AuthenticatedAccountID string             `json:"-"`
	StationID              *string            `json:"station_id"`
	StartedAt              *time.Time         `json:"started_at,omitempty"`
	ListenedMS             int64              `json:"listened_ms"`
	Segments               []ListeningSegment `json:"segments"`
	Skips                  []ListeningSkip    `json:"skips,omitempty"`
	Waits                  []ListeningWait    `json:"waits,omitempty"`
	Ended                  bool               `json:"ended"`
}

type ListeningSession struct {
	SessionID  string    `json:"session_id"`
	StationID  *string   `json:"station_id"`
	StartedAt  time.Time `json:"started_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	ListenedMS int64     `json:"listened_ms"`
	Ended      bool      `json:"ended"`
	AcceptedMS int64     `json:"-"`
	New        bool      `json:"-"`
}

type ListenerTotals struct {
	ListenedMS          int64 `json:"listened_ms"`
	Sessions            int   `json:"sessions"`
	FinishedStories     int   `json:"finished_stories"`
	CompletedRecordings int   `json:"completed_recordings"`
	ActiveDays          int   `json:"active_days"`
}

type ListenerStationStats struct {
	StationID       *string `json:"station_id"`
	StationName     string  `json:"station_name"`
	ListenedMS      int64   `json:"listened_ms"`
	Sessions        int     `json:"sessions"`
	FinishedStories int     `json:"finished_stories"`
}

type ListenerDayStats struct {
	Date            string `json:"date"`
	ListenedMS      int64  `json:"listened_ms"`
	Sessions        int    `json:"sessions"`
	FinishedStories int    `json:"finished_stories"`
}

type ListenerHistoryItem struct {
	SegmentID   string    `json:"segment_id"`
	StoryID     string    `json:"story_id"`
	Title       string    `json:"title"`
	StationID   *string   `json:"station_id"`
	StationName string    `json:"station_name"`
	CompletedAt time.Time `json:"completed_at"`
	ListenedMS  *int64    `json:"listened_ms"`
}

type ListenerInsights struct {
	ListenerID                  string                 `json:"listener_id"`
	TrackingStartedAt           time.Time              `json:"tracking_started_at"`
	From                        *time.Time             `json:"from"`
	To                          time.Time              `json:"to"`
	Days                        int                    `json:"days"`
	Total                       ListenerTotals         `json:"total"`
	Stations                    []ListenerStationStats `json:"stations"`
	Daily                       []ListenerDayStats     `json:"daily"`
	Recent                      []ListenerHistoryItem  `json:"recent"`
	HistoryWithoutListeningTime int                    `json:"history_without_listening_time"`
}

// EnsureListenerSchema is called when the API is initialized. Its insert is a
// one-time tracking boundary; reading analytics does not manufacture past time.
func (s *Store) EnsureListenerSchema(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS listener_tracking(id INTEGER PRIMARY KEY CHECK(id=1), started_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS listener_preferences(listener_id TEXT PRIMARY KEY, version INTEGER NOT NULL, favorite_stations TEXT NOT NULL, playback_rate REAL NOT NULL, volume REAL NOT NULL, transition_style TEXT NOT NULL DEFAULT 'cue');
CREATE TABLE IF NOT EXISTS listener_sessions(listener_id TEXT NOT NULL, session_id TEXT NOT NULL, station_id TEXT REFERENCES channels(id), started_at TEXT NOT NULL, updated_at TEXT NOT NULL, listened_ms INTEGER NOT NULL CHECK(listened_ms>=0), ended INTEGER NOT NULL, account_id TEXT REFERENCES accounts(id), test_traffic INTEGER NOT NULL DEFAULT 0 CHECK(test_traffic IN (0,1)), PRIMARY KEY(listener_id,session_id));
CREATE TABLE IF NOT EXISTS listener_segment_time(listener_id TEXT NOT NULL, session_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id), listened_ms INTEGER NOT NULL CHECK(listened_ms>=0), PRIMARY KEY(listener_id,session_id,segment_id), FOREIGN KEY(listener_id,session_id) REFERENCES listener_sessions(listener_id,session_id));
CREATE TABLE IF NOT EXISTS listener_segment_skips(
  listener_id TEXT NOT NULL, session_id TEXT NOT NULL,
  segment_id TEXT NOT NULL REFERENCES segments(id),
  skipped_at TEXT NOT NULL,
  position_ms INTEGER NOT NULL CHECK(position_ms>=0),
  duration_ms INTEGER NOT NULL CHECK(duration_ms>=0),
  PRIMARY KEY(listener_id,session_id,segment_id),
  FOREIGN KEY(listener_id,session_id) REFERENCES listener_sessions(listener_id,session_id));
CREATE TABLE IF NOT EXISTS listener_playback_waits(
  listener_id TEXT NOT NULL, session_id TEXT NOT NULL,
  segment_id TEXT NOT NULL REFERENCES segments(id),
  kind TEXT NOT NULL CHECK(kind IN ('start','between')),
  waited_at TEXT NOT NULL,
  wait_ms INTEGER NOT NULL CHECK(wait_ms>=0),
  PRIMARY KEY(listener_id,session_id,kind,segment_id),
  FOREIGN KEY(listener_id,session_id) REFERENCES listener_sessions(listener_id,session_id));
CREATE TABLE IF NOT EXISTS listener_activity(listener_id TEXT NOT NULL, session_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id), day TEXT NOT NULL, listened_ms INTEGER NOT NULL CHECK(listened_ms>0), PRIMARY KEY(listener_id,session_id,segment_id,day), FOREIGN KEY(listener_id,session_id) REFERENCES listener_sessions(listener_id,session_id));
CREATE INDEX IF NOT EXISTS listener_activity_date ON listener_activity(listener_id,day);
CREATE INDEX IF NOT EXISTS listener_segment_history ON listener_segment_time(listener_id,segment_id);
CREATE INDEX IF NOT EXISTS lineage_time_segment ON listener_segment_time(segment_id,listener_id,session_id);`)
	if err != nil {
		return err
	}
	if err = s.ensureTransitionStyleColumn(ctx); err != nil {
		return err
	}
	if err = s.ensureListeningProvenanceColumns(ctx); err != nil {
		return err
	}
	if _, err = s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS insight_activity_day ON listener_activity(day,listener_id,session_id);
CREATE INDEX IF NOT EXISTS insight_session_started ON listener_sessions(started_at,listener_id);
CREATE INDEX IF NOT EXISTS insight_skip_time ON listener_segment_skips(skipped_at);
CREATE INDEX IF NOT EXISTS insight_wait_time ON listener_playback_waits(kind,waited_at);`); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO listener_tracking(id,started_at) VALUES(1,?) ON CONFLICT(id) DO NOTHING", now.UTC().Format(sqlTimeLayout))
	return err
}

func defaultListenerPreferences() ListenerPreferences {
	return ListenerPreferences{FavoriteStationIDs: []string{}, PlaybackRate: 1, Volume: .8, TransitionStyle: "station", PlayerStyle: "station"}
}

func listenerPreferences(ctx context.Context, q querier, listener string) (ListenerPreferences, error) {
	value := defaultListenerPreferences()
	var raw string
	err := q.QueryRowContext(ctx, "SELECT version,favorite_stations,playback_rate,volume,transition_style,COALESCE(player_style,'station') FROM listener_preferences LEFT JOIN listener_player_styles USING(listener_id) WHERE listener_id=?", listener).Scan(&value.Version, &raw, &value.PlaybackRate, &value.Volume, &value.TransitionStyle, &value.PlayerStyle)
	if errors.Is(err, sql.ErrNoRows) {
		return value, nil
	}
	if err != nil {
		return value, err
	}
	value.TransitionStyle = domain.NormalizeTransitionStyle(value.TransitionStyle)
	// Keep legacy rows intact; a retired override follows the station on reads.
	if !domain.ValidPlayerStyle(value.PlayerStyle) {
		value.PlayerStyle = "station"
	}
	return value, json.Unmarshal([]byte(raw), &value.FavoriteStationIDs)
}

func (s *Store) ListenerPreferences(ctx context.Context, listener string) (ListenerPreferences, error) {
	return listenerPreferences(ctx, s.db, listener)
}

func (s *Store) SaveListenerPreferences(ctx context.Context, listener string, patch ListenerPreferencePatch) (ListenerPreferences, error) {
	if err := patch.Validate(); err != nil {
		return ListenerPreferences{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ListenerPreferences{}, err
	}
	defer tx.Rollback()
	value, err := listenerPreferences(ctx, tx, listener)
	if err != nil {
		return value, err
	}
	if patch.FavoriteStationIDs != nil {
		value.FavoriteStationIDs = append([]string{}, (*patch.FavoriteStationIDs)...)
		for _, station := range value.FavoriteStationIDs {
			var exists int
			if err := tx.QueryRowContext(ctx, "SELECT 1 FROM channels WHERE id=?", station).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
				return value, ErrNotFound
			} else if err != nil {
				return value, err
			}
		}
	}
	if patch.PlaybackRate != nil {
		value.PlaybackRate = *patch.PlaybackRate
	}
	if patch.Volume != nil {
		value.Volume = *patch.Volume
	}
	if patch.TransitionStyle != nil {
		value.TransitionStyle = domain.NormalizeTransitionStyle(*patch.TransitionStyle)
	}
	if patch.PlayerStyle != nil {
		value.PlayerStyle = *patch.PlayerStyle
	}
	value.Version++
	raw, err := json.Marshal(value.FavoriteStationIDs)
	if err != nil {
		return value, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO listener_preferences(listener_id,version,favorite_stations,playback_rate,volume,transition_style) VALUES(?,?,?,?,?,?) ON CONFLICT(listener_id) DO UPDATE SET version=excluded.version,favorite_stations=excluded.favorite_stations,playback_rate=excluded.playback_rate,volume=excluded.volume,transition_style=excluded.transition_style`, listener, value.Version, string(raw), value.PlaybackRate, value.Volume, value.TransitionStyle)
	if err != nil {
		return value, err
	}
	if patch.PlayerStyle != nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO listener_player_styles(listener_id,player_style) VALUES(?,?) ON CONFLICT(listener_id) DO UPDATE SET player_style=excluded.player_style`, listener, value.PlayerStyle)
		if err != nil {
			return value, err
		}
	}
	return value, tx.Commit()
}

func validateListening(value ListeningHeartbeat) error {
	if value.ListenedMS < 0 || value.ListenedMS > int64((48*time.Hour)/time.Millisecond) || len(value.Segments) == 0 || len(value.Segments) > 200 || len(value.Skips) > maxListeningSkips || len(value.Waits) > maxListeningWaits {
		return ErrInvalidListening
	}
	seen, total := map[string]bool{}, int64(0)
	for _, segment := range value.Segments {
		if segment.SegmentID == "" || seen[segment.SegmentID] || segment.ListenedMS < 0 || segment.ListenedMS > value.ListenedMS {
			return ErrInvalidListening
		}
		seen[segment.SegmentID] = true
		total += segment.ListenedMS
	}
	if total != value.ListenedMS || value.StationID != nil && *value.StationID == "" {
		return ErrInvalidListening
	}
	for _, skip := range value.Skips {
		if !seen[skip.SegmentID] || skip.PositionMS < 0 || skip.DurationMS < 0 || skip.DurationMS > maxListeningSkipDurationMS || skip.PositionMS > skip.DurationMS+listeningSkipPositionToleranceMS {
			return ErrInvalidListening
		}
	}
	for _, wait := range value.Waits {
		if !seen[wait.SegmentID] || wait.Kind != "start" && wait.Kind != "between" || wait.MS < 0 || wait.MS > maxListeningWaitMS {
			return ErrInvalidListening
		}
	}
	return nil
}

// RecordListening accepts each increase once. Closed and older snapshots cannot
// resurrect a departed player, while retries of the final snapshot are harmless.
func (s *Store) RecordListening(ctx context.Context, listener, sessionID string, input ListeningHeartbeat, now time.Time) (ListeningSession, error) {
	result := ListeningSession{SessionID: sessionID, StationID: input.StationID, StartedAt: now.UTC(), UpdatedAt: now.UTC()}
	if err := validateListening(input); err != nil {
		return result, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var station sql.NullString
	var account sql.NullString
	var start, updated string
	err = tx.QueryRowContext(ctx, "SELECT station_id,started_at,updated_at,listened_ms,ended,account_id FROM listener_sessions WHERE listener_id=? AND session_id=?", listener, sessionID).Scan(&station, &start, &updated, &result.ListenedMS, &result.Ended, &account)
	if errors.Is(err, sql.ErrNoRows) {
		result.New = true
		if input.ListenedMS != 0 {
			return result, ErrListenerSessionNotStarted
		}
		if input.StartedAt != nil {
			if input.StartedAt.Before(now.Add(-24*time.Hour)) || input.StartedAt.After(now.Add(1500*time.Millisecond)) {
				return result, ErrInvalidListening
			}
			result.StartedAt = input.StartedAt.UTC()
		}
		var accountID any
		testTraffic := false
		if input.AuthenticatedAccountID != "" {
			var pinnedListener string
			err = tx.QueryRowContext(ctx, "SELECT listener_id FROM accounts WHERE id=? AND active=1", input.AuthenticatedAccountID).Scan(&pinnedListener)
			if errors.Is(err, sql.ErrNoRows) || err == nil && pinnedListener != listener {
				return result, ErrInvalidListening
			}
			if err != nil {
				return result, err
			}
			accountID = input.AuthenticatedAccountID
			testTraffic, err = accountTestTraffic(ctx, tx, input.AuthenticatedAccountID)
			if err != nil {
				return result, err
			}
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,account_id,test_traffic) VALUES(?,?,?,?,?,0,?,?,?)", listener, sessionID, input.StationID, result.StartedAt.Format(sqlTimeLayout), now.UTC().Format(sqlTimeLayout), input.Ended, accountID, testTraffic)
		if err != nil {
			return result, err
		}
		result.Ended = input.Ended
	} else if err != nil {
		return result, err
	} else {
		if account.Valid && account.String != input.AuthenticatedAccountID {
			return result, ErrInvalidListening
		}
		result.StartedAt, err = time.Parse(time.RFC3339Nano, start)
		if err != nil {
			return result, err
		}
		result.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
		if err != nil {
			return result, err
		}
		if station.Valid != (input.StationID != nil) || station.Valid && station.String != *input.StationID {
			return result, ErrInvalidListening
		}
		if input.StartedAt != nil && !input.StartedAt.Equal(result.StartedAt) {
			return result, ErrInvalidListening
		}
		if result.Ended || input.ListenedMS < result.ListenedMS {
			return result, nil
		}
	}
	// A browser registers before accruing time. A small tolerance covers transport
	// latency; seeks, rate changes and media duration can never inflate this bound.
	if input.ListenedMS > max(0, now.Sub(result.StartedAt).Milliseconds())+1500 {
		return result, ErrInvalidListening
	}
	previous := map[string]int64{}
	rows, err := tx.QueryContext(ctx, "SELECT segment_id,listened_ms FROM listener_segment_time WHERE listener_id=? AND session_id=?", listener, sessionID)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var id string
		var ms int64
		if err = rows.Scan(&id, &ms); err != nil {
			rows.Close()
			return result, err
		}
		previous[id] = ms
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	remaining := map[string]int64{}
	for id, ms := range previous {
		remaining[id] = ms
	}
	// Counters have millisecond precision. Normalize the observation boundary
	// before splitting dates so a sub-millisecond midnight window cannot emit
	// a zero-sized activity row or stall the loop.
	activityEnd := now.UTC().Truncate(time.Millisecond)
	for _, segment := range input.Segments {
		old := previous[segment.SegmentID]
		if segment.ListenedMS < old {
			return result, ErrInvalidListening
		}
		delete(remaining, segment.SegmentID)
		_, err = tx.ExecContext(ctx, `INSERT INTO listener_segment_time(listener_id,session_id,segment_id,listened_ms) VALUES(?,?,?,?) ON CONFLICT(listener_id,session_id,segment_id) DO UPDATE SET listened_ms=excluded.listened_ms`, listener, sessionID, segment.SegmentID, segment.ListenedMS)
		if err != nil {
			// Translate a missing segment to the same public not-found contract.
			var exists int
			if queryErr := tx.QueryRowContext(ctx, "SELECT 1 FROM segments WHERE id=?", segment.SegmentID).Scan(&exists); errors.Is(queryErr, sql.ErrNoRows) {
				return result, ErrNotFound
			}
			return result, err
		}
		delta := segment.ListenedMS - old
		// Preserve the existing day allocation exactly. The same accepted interval
		// is split independently at hour boundaries in this transaction.
		hourEnd, hourDelta := activityEnd, delta
		for hourDelta > 0 {
			hour := hourEnd.Add(-time.Nanosecond).Truncate(time.Hour)
			part := min(hourDelta, hourEnd.Sub(hour).Milliseconds())
			_, err = tx.ExecContext(ctx, `INSERT INTO listener_activity_hours(listener_id,session_id,segment_id,hour,listened_ms) VALUES(?,?,?,?,?) ON CONFLICT(listener_id,session_id,segment_id,hour) DO UPDATE SET listened_ms=listened_ms+excluded.listened_ms`, listener, sessionID, segment.SegmentID, hour.Format(time.RFC3339), part)
			if err != nil {
				return result, err
			}
			hourDelta -= part
			hourEnd = hourEnd.Add(-time.Duration(part) * time.Millisecond)
		}
		for delta > 0 {
			// The interval is half-open: an exact midnight end belongs to the
			// preceding day, without shifting any measured milliseconds.
			endDay := activityEnd.Add(-time.Nanosecond)
			day := time.Date(endDay.Year(), endDay.Month(), endDay.Day(), 0, 0, 0, 0, time.UTC)
			part := min(delta, activityEnd.Sub(day).Milliseconds())
			_, err = tx.ExecContext(ctx, `INSERT INTO listener_activity(listener_id,session_id,segment_id,day,listened_ms) VALUES(?,?,?,?,?) ON CONFLICT(listener_id,session_id,segment_id,day) DO UPDATE SET listened_ms=listened_ms+excluded.listened_ms`, listener, sessionID, segment.SegmentID, day.Format("2006-01-02"), part)
			if err != nil {
				return result, err
			}
			delta -= part
			activityEnd = activityEnd.Add(-time.Duration(part) * time.Millisecond)
		}
	}
	if len(remaining) > 0 {
		return result, ErrInvalidListening
	}
	for _, skip := range input.Skips {
		_, err = tx.ExecContext(ctx, `INSERT INTO listener_segment_skips(listener_id,session_id,segment_id,skipped_at,position_ms,duration_ms) VALUES(?,?,?,?,?,?) ON CONFLICT(listener_id,session_id,segment_id) DO NOTHING`, listener, sessionID, skip.SegmentID, now.UTC().Format(sqlTimeLayout), skip.PositionMS, skip.DurationMS)
		if err != nil {
			return result, err
		}
	}
	for _, wait := range input.Waits {
		_, err = tx.ExecContext(ctx, `INSERT INTO listener_playback_waits(listener_id,session_id,segment_id,kind,waited_at,wait_ms) VALUES(?,?,?,?,?,?) ON CONFLICT(listener_id,session_id,kind,segment_id) DO NOTHING`, listener, sessionID, wait.SegmentID, wait.Kind, now.UTC().Format(sqlTimeLayout), wait.MS)
		if err != nil {
			return result, err
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE listener_sessions SET listened_ms=?,ended=?,updated_at=? WHERE listener_id=? AND session_id=?", input.ListenedMS, input.Ended, now.UTC().Format(sqlTimeLayout), listener, sessionID)
	if err != nil {
		return result, err
	}
	result.AcceptedMS = input.ListenedMS - result.ListenedMS
	result.ListenedMS, result.Ended, result.UpdatedAt = input.ListenedMS, input.Ended, now.UTC()
	return result, tx.Commit()
}

func (s *Store) ListenerInsights(ctx context.Context, listener string, days int, now time.Time) (ListenerInsights, error) {
	result := ListenerInsights{ListenerID: listener, Days: days, To: now.UTC(), Stations: []ListenerStationStats{}, Daily: []ListenerDayStats{}, Recent: []ListenerHistoryItem{}}
	var started string
	if err := s.db.QueryRowContext(ctx, "SELECT started_at FROM listener_tracking WHERE id=1").Scan(&started); err != nil {
		return result, err
	}
	var err error
	result.TrackingStartedAt, err = time.Parse(time.RFC3339Nano, started)
	if err != nil {
		return result, err
	}
	from := ""
	if days > 0 {
		boundary := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1-days)
		result.From = &boundary
		from = boundary.Format("2006-01-02")
	}
	stationStats, dayStats := map[string]*ListenerStationStats{}, map[string]*ListenerDayStats{}
	stationSessions, daySessions, allSessions := map[string]map[string]bool{}, map[string]map[string]bool{}, map[string]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT a.session_id,COALESCE(s.station_id,''),COALESCE(json_extract(c.data,'$.name'),'Library stories'),a.day,SUM(a.listened_ms) FROM listener_activity a JOIN listener_sessions s ON s.listener_id=a.listener_id AND s.session_id=a.session_id LEFT JOIN channels c ON c.id=s.station_id WHERE a.listener_id=? AND a.day>=? GROUP BY a.session_id,s.station_id,a.day ORDER BY a.day`, listener, from)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var session, station, name, day string
		var ms int64
		if err = rows.Scan(&session, &station, &name, &day, &ms); err != nil {
			rows.Close()
			return result, err
		}
		if stationStats[station] == nil {
			value := &ListenerStationStats{StationName: name}
			if station != "" {
				id := station
				value.StationID = &id
			}
			stationStats[station], stationSessions[station] = value, map[string]bool{}
		}
		if dayStats[day] == nil {
			dayStats[day], daySessions[day] = &ListenerDayStats{Date: day}, map[string]bool{}
		}
		stationStats[station].ListenedMS += ms
		stationSessions[station][session] = true
		dayStats[day].ListenedMS += ms
		daySessions[day][session] = true
		allSessions[session] = true
		result.Total.ListenedMS += ms
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	result.Total.Sessions, result.Total.ActiveDays = len(allSessions), len(dayStats)
	// History remains a completed-recording ledger. It never supplies estimated
	// duration to the wall-clock time ledger, including pre-feature completions.
	rows, err = s.db.QueryContext(ctx, `SELECT h.segment_id,seg.story_id,COALESCE(json_extract(seg.data,'$.title'),''),h.completed_at,(SELECT SUM(t.listened_ms) FROM listener_segment_time t WHERE t.listener_id=h.listener_id AND t.segment_id=h.segment_id),(SELECT COALESCE(s.station_id,'') FROM listener_segment_time t JOIN listener_sessions s ON s.listener_id=t.listener_id AND s.session_id=t.session_id WHERE t.listener_id=h.listener_id AND t.segment_id=h.segment_id ORDER BY s.updated_at DESC LIMIT 1) FROM listener_history h JOIN segments seg ON seg.id=h.segment_id WHERE h.listener_id=? ORDER BY h.completed_at DESC`, listener)
	if err != nil {
		return result, err
	}
	finished, stationFinished, dayFinished := map[string]bool{}, map[string]map[string]bool{}, map[string]map[string]bool{}
	for rows.Next() {
		var item ListenerHistoryItem
		var stamp string
		var tracked sql.NullInt64
		var station sql.NullString
		if err = rows.Scan(&item.SegmentID, &item.StoryID, &item.Title, &stamp, &tracked, &station); err != nil {
			rows.Close()
			return result, err
		}
		item.CompletedAt, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			rows.Close()
			return result, err
		}
		if result.From != nil && item.CompletedAt.Before(*result.From) {
			continue
		}
		result.Total.CompletedRecordings++
		finished[item.StoryID] = true
		day := item.CompletedAt.UTC().Format("2006-01-02")
		if dayStats[day] == nil {
			dayStats[day] = &ListenerDayStats{Date: day}
		}
		if dayFinished[day] == nil {
			dayFinished[day] = map[string]bool{}
		}
		dayFinished[day][item.StoryID] = true
		if item.CompletedAt.Before(result.TrackingStartedAt) {
			tracked.Valid, station.Valid = false, false
		}
		if tracked.Valid {
			ms := tracked.Int64
			item.ListenedMS = &ms
		} else {
			result.HistoryWithoutListeningTime++
		}
		if station.Valid && station.String != "" {
			id := station.String
			item.StationID = &id
			if stationStats[id] != nil {
				item.StationName = stationStats[id].StationName
			}
		}
		if station.Valid {
			if stationFinished[station.String] == nil {
				stationFinished[station.String] = map[string]bool{}
			}
			stationFinished[station.String][item.StoryID] = true
		}
		if len(result.Recent) < 20 {
			result.Recent = append(result.Recent, item)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	result.Total.FinishedStories = len(finished)
	for station, value := range stationStats {
		value.Sessions, value.FinishedStories = len(stationSessions[station]), len(stationFinished[station])
		result.Stations = append(result.Stations, *value)
	}
	sort.Slice(result.Stations, func(i, j int) bool {
		if result.Stations[i].ListenedMS == result.Stations[j].ListenedMS {
			return result.Stations[i].StationName < result.Stations[j].StationName
		}
		return result.Stations[i].ListenedMS > result.Stations[j].ListenedMS
	})
	// Include quiet dates for the selected period. All-time charts show the most
	// recent 30 days; the totals above retain the complete tracking period.
	chartStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1-max(days, 30))
	if days > 0 {
		chartStart = *result.From
	}
	for date := chartStart; !date.After(now); date = date.AddDate(0, 0, 1) {
		key := date.Format("2006-01-02")
		value := dayStats[key]
		if value == nil {
			value = &ListenerDayStats{Date: key}
		}
		value.Sessions, value.FinishedStories = len(daySessions[key]), len(dayFinished[key])
		result.Daily = append(result.Daily, *value)
	}
	return result, nil
}

func (value ListenerPreferencePatch) Validate() error {
	if value.PlayerStyle != nil && *value.PlayerStyle != "station" && !domain.ValidPlayerStyle(*value.PlayerStyle) {
		return fmt.Errorf("player style must be station or an available style")
	}
	if value.TransitionStyle != nil && domain.NormalizeTransitionStyle(*value.TransitionStyle) != "station" && !domain.ValidTransitionSound(*value.TransitionStyle) {
		return fmt.Errorf("transition style must be station or an available sound")
	}
	if value.PlaybackRate != nil && (*value.PlaybackRate < .5 || *value.PlaybackRate > 2) || value.Volume != nil && (*value.Volume < 0 || *value.Volume > 1) {
		return fmt.Errorf("playback rate must be 0.5–2 and volume must be 0–1")
	}
	if value.FavoriteStationIDs != nil {
		if len(*value.FavoriteStationIDs) > 100 {
			return fmt.Errorf("save at most 100 favorite stations")
		}
		seen := map[string]bool{}
		for _, id := range *value.FavoriteStationIDs {
			if id == "" || seen[id] {
				return fmt.Errorf("favorite station IDs must be present and unique")
			}
			seen[id] = true
		}
	}
	if value.PlaybackRate == nil && value.Volume == nil && value.FavoriteStationIDs == nil && value.TransitionStyle == nil && value.PlayerStyle == nil {
		return fmt.Errorf("provide a listening preference to update")
	}
	return nil
}

// Migrate existing listeners without replacing their favorites, speed or volume.
// The immediate transaction also serializes concurrent API initializations.
func (s *Store) ensureTransitionStyleColumn(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info(listener_preferences)")
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var ordinal, notNull, primary int
		var name, kind string
		var defaultValue sql.NullString
		if err = rows.Scan(&ordinal, &name, &kind, &notNull, &defaultValue, &primary); err != nil {
			rows.Close()
			return err
		}
		found = found || name == "transition_style"
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !found {
		if _, err = tx.ExecContext(ctx, "ALTER TABLE listener_preferences ADD COLUMN transition_style TEXT NOT NULL DEFAULT 'cue'"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
