package store

import "context"

// PublishedSegmentStations retains all immutable publication associations. A
// shared recording can be available through an explicitly published station
// without exposing the station that first produced it or granting private access.
func (s *Store) PublishedSegmentStations(ctx context.Context, segmentID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT shows.channel_id FROM show_segments JOIN shows ON shows.id=show_segments.show_id WHERE show_segments.segment_id=? ORDER BY shows.channel_id`, segmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []string{}
	for rows.Next() {
		var station string
		if err = rows.Scan(&station); err != nil {
			return nil, err
		}
		result = append(result, station)
	}
	return result, rows.Err()
}
