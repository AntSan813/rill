package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

// TransitionLine is a separately cached handoff, never a published story or a
// change to its immutable script. A rejected line also consumes its variant.
type TransitionLine struct {
	Key               string    `json:"key"`
	ChannelID         string    `json:"channel_id"`
	FromSegmentID     string    `json:"from_segment_id"`
	ToSegmentID       string    `json:"to_segment_id"`
	Variant           int       `json:"variant"`
	CastHash          string    `json:"cast_hash"`
	WriterFingerprint string    `json:"writer_fingerprint"`
	SpeechFingerprint string    `json:"speech_fingerprint"`
	HostID            string    `json:"host_id"`
	Text              string    `json:"text"`
	Rejected          bool      `json:"rejected"`
	CreatedAt         time.Time `json:"created_at"`
}

// PublishedStationSegment verifies membership through a real immutable show;
// an arbitrary station ID on a segment alone cannot authorize a handoff.
func (s *Store) PublishedStationSegment(ctx context.Context, channelID, segmentID string) (domain.Segment, domain.Show, error) {
	var segment domain.Segment
	var show domain.Show
	var segmentRaw, showRaw []byte
	err := s.db.QueryRowContext(ctx, `SELECT segments.data,shows.data FROM segments JOIN show_segments ON show_segments.segment_id=segments.id JOIN shows ON shows.id=show_segments.show_id WHERE shows.channel_id=? AND segments.id=? ORDER BY shows.created_at,shows.rowid LIMIT 1`, channelID, segmentID).Scan(&segmentRaw, &showRaw)
	if err != nil {
		return segment, show, transitionMissing(err)
	}
	if err = json.Unmarshal(segmentRaw, &segment); err == nil {
		err = json.Unmarshal(showRaw, &show)
	}
	return segment, show, err
}

func (s *Store) TransitionLine(ctx context.Context, key string) (TransitionLine, error) {
	return one[TransitionLine](s.db.QueryRowContext(ctx, "SELECT data FROM transition_lines WHERE key=?", key))
}

// SaveTransitionLine keeps the first generated or rejected result immutable.
func (s *Store) SaveTransitionLine(ctx context.Context, value TransitionLine) (TransitionLine, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO transition_lines(key,channel_id,from_segment_id,to_segment_id,data) VALUES(?,?,?,?,?) ON CONFLICT(key) DO NOTHING", value.Key, value.ChannelID, value.FromSegmentID, value.ToSegmentID, string(raw))
	if err != nil {
		return value, err
	}
	return s.TransitionLine(ctx, value.Key)
}

// Speech has its own first-result index: a usable script can survive a
// transient speech failure, while an oversized recording is not tried again.
type TransitionAudio struct {
	AudioKey string
	Rejected bool
}

func (s *Store) TransitionAudio(ctx context.Context, key string) (TransitionAudio, error) {
	var value TransitionAudio
	err := s.db.QueryRowContext(ctx, "SELECT audio_key,rejected FROM transition_audio WHERE key=?", key).Scan(&value.AudioKey, &value.Rejected)
	return value, transitionMissing(err)
}

func (s *Store) SaveTransitionAudio(ctx context.Context, key string, value TransitionAudio) (TransitionAudio, error) {
	_, err := s.db.ExecContext(ctx, "INSERT INTO transition_audio(key,audio_key,rejected) VALUES(?,?,?) ON CONFLICT(key) DO NOTHING", key, value.AudioKey, value.Rejected)
	if err != nil {
		return value, err
	}
	return s.TransitionAudio(ctx, key)
}

func transitionMissing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
