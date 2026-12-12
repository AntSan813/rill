package store

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

// RecentlyPlayedChannels uses measured audible time; opening a station or
// registering a zero-time session cannot activate optional paid preparation.
func (s *Store) RecentlyPlayedChannels(ctx context.Context, since time.Time) ([]domain.Channel, error) {
	values, err := channelsWithBrief(ctx, s.db, channelBriefSelect+` WHERE c.id IN (
		SELECT DISTINCT station_id FROM listener_sessions
		WHERE listened_ms>0 AND julianday(updated_at)>=julianday(?)
	) ORDER BY c.id`, since.UTC().Format(sqlTimeLayout))
	if err != nil {
		return nil, err
	}
	result := make([]domain.Channel, 0, len(values))
	for _, value := range values {
		if value.DeletedAt == nil {
			result = append(result, stationDefaults(value))
		}
	}
	return result, nil
}

// PreparationStories narrows optional work before decoding reporting bodies.
// Fresh frame members may retain older reporting; exact eligibility and source
// scope remain the producer's responsibility after this coarse read.
func (s *Store) PreparationStories(ctx context.Context, firstSeenSince, publishedAfter time.Time, includeStoryIDs []string) ([]domain.Story, error) {
	if firstSeenSince.IsZero() && publishedAfter.IsZero() {
		return s.Stories(ctx)
	}
	query := "SELECT data FROM stories WHERE coalesce(json_extract(data,'$.merged_into_story_id'),'')=''"
	args := []any{}
	if !firstSeenSince.IsZero() {
		query += " AND julianday(json_extract(data,'$.first_seen'))>=julianday(?)"
		args = append(args, firstSeenSince.UTC().Format(sqlTimeLayout))
	}
	members := make(map[string]bool, len(includeStoryIDs))
	for _, id := range includeStoryIDs {
		members[id] = true
	}
	if !publishedAfter.IsZero() {
		// Day-number precision is coarser than Go timestamps. Include the
		// boundary in SQL, then apply the strict freshness cutoff after decode.
		query += " AND (julianday(json_extract(data,'$.latest_published_at'))>=julianday(?)"
		args = append(args, publishedAfter.UTC().Format(sqlTimeLayout))
		if len(members) > 0 {
			ids := make([]string, 0, len(members))
			for id := range members {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			query += " OR id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ")"
			for _, id := range ids {
				args = append(args, id)
			}
		}
		query += ")"
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Story{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var story domain.Story
		if err := json.Unmarshal(raw, &story); err != nil {
			return nil, err
		}
		if !firstSeenSince.IsZero() && story.FirstSeen.Before(firstSeenSince) || !publishedAfter.IsZero() && !story.LatestPublishedAt.After(publishedAfter) && !members[story.ID] {
			continue
		}
		result = append(result, story)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Parse before ordering: legacy RFC3339 values may have different offsets
	// and fractional precision while representing the same reporting instant.
	sort.Slice(result, func(i, j int) bool {
		if result[i].LatestPublishedAt.Equal(result[j].LatestPublishedAt) {
			return result[i].ID < result[j].ID
		}
		return result[i].LatestPublishedAt.After(result[j].LatestPublishedAt)
	})
	return result, nil
}
