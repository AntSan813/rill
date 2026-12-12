package store

import (
	"context"
	"encoding/json"

	"github.com/AntSan813/rill/internal/domain"
)

func (s *Store) ensureStoryJudgeSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS story_judgments(
cache_key TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id),
story_id TEXT NOT NULL REFERENCES stories(id), state TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS story_judgments_station_story ON story_judgments(station_id,story_id);`)
	return err
}

func (s *Store) StoryJudgment(ctx context.Context, key string) (domain.StoryJudgment, error) {
	return one[domain.StoryJudgment](s.db.QueryRowContext(ctx, "SELECT data FROM story_judgments WHERE cache_key=? AND state='succeeded'", key))
}

// A failed or interrupted paid attempt must not become an automatic retry loop.
func (s *Store) ClaimStoryJudgment(ctx context.Context, channel domain.Channel, story, key, actor string, admin bool) (bool, error) {
	if err := s.CheckFrameProduction(ctx, channel.ID, channel.SettingsVersion, actor, admin); err != nil {
		return false, err
	}
	policy, err := s.ProductionPolicy(ctx)
	if err != nil || !policy.StoryJudgeEnabled() {
		return false, err
	}
	result, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO story_judgments(cache_key,station_id,story_id,state,data)
VALUES(?,?,?,'attempted',json_object('usage_after',(SELECT coalesce(max(id),0) FROM usage_events)))`, key, channel.ID, story)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// A refusal after a dispatched retry must retain the receipt and charge.
func (s *Store) ReleaseUnchargedStoryJudgment(ctx context.Context, key, station, story string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM story_judgments WHERE cache_key=? AND state='attempted'
AND NOT EXISTS(SELECT 1 FROM usage_events u WHERE u.id>json_extract(story_judgments.data,'$.usage_after')
AND u.station_id=? AND json_extract(u.data,'$.resource_id')=? AND json_extract(u.data,'$.stage')='story_judge')`, key, station, story)
	return err
}

func (s *Store) SaveStoryJudgment(ctx context.Context, channel domain.Channel, story, actor string, admin bool, value domain.StoryJudgment) error {
	if err := s.CheckFrameProduction(ctx, channel.ID, channel.SettingsVersion, actor, admin); err != nil {
		return err
	}
	policy, err := s.ProductionPolicy(ctx)
	if err != nil || !policy.StoryJudgeEnabled() {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "UPDATE story_judgments SET data=?,state='succeeded' WHERE cache_key=? AND station_id=? AND story_id=? AND state='attempted'", string(raw), value.CacheKey, channel.ID, story)
	return err
}
