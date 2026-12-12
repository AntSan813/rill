package store

import (
	"context"

	"github.com/AntSan813/rill/internal/domain"
)

// RecentAutomaticFormats provides frozen story-writing context, newest first.
// Authored publications and storyline frames have their own writing contracts.
func (s *Store) RecentAutomaticFormats(ctx context.Context, channelID string, limit int) ([]string, error) {
	if limit <= 0 {
		return []string{}, nil
	}
	segments, err := many[domain.Segment](ctx, s.db, `SELECT data FROM segments
WHERE json_extract(data,'$.channel_id')=?
AND coalesce(json_extract(data,'$.origin'),'') IN ('',?,?)
AND coalesce(json_extract(data,'$.author_kind'),'')=''
AND json_extract(data,'$.mode') IN ('new','update','recap')
ORDER BY julianday(json_extract(data,'$.created_at')) DESC,id DESC LIMIT ?`, channelID, domain.OriginReported, domain.OriginAgentSession, limit)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(segments))
	for _, segment := range segments {
		format := segment.Format
		if format == "" {
			format = domain.FormatDiscussion
		}
		result = append(result, format)
	}
	return result, nil
}
