package store

import (
	"context"

	"github.com/AntSan813/rill/internal/domain"
)

// RecentStationSegments is a bounded history of real immutable publication
// associations, independent of listener eligibility and heard suppression.
// Repeated queue associations do not make an old recording newly published.
// Callers must check the station's live audience and each publication's access.
func (s *Store) RecentStationSegments(ctx context.Context, stationID string, limit int) ([]domain.Segment, error) {
	limit = min(max(limit, 1), 200)
	return many[domain.Segment](ctx, s.db, `SELECT segments.data
FROM segments JOIN show_segments ON show_segments.segment_id=segments.id
JOIN shows ON shows.id=show_segments.show_id
WHERE shows.channel_id=? GROUP BY segments.id
ORDER BY min(shows.created_at) DESC,segments.id DESC LIMIT ?`, stationID, limit)
}
