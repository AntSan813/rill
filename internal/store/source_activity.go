package store

import (
	"context"
	"encoding/json"
	"sort"
	"time"
)

type SourceItem struct {
	SourceID    string
	Title       string
	URL         string
	PublishedAt time.Time
}

// SourceItemsSince reads current stored reports in the source owner's exact
// acquisition scope. The timestamp comparison is only a coarse prefilter;
// callers apply their precise window after parsing RFC3339 fractional seconds.
func (s *Store) SourceItemsSince(ctx context.Context, sourceIDs []string, since time.Time) ([]SourceItem, error) {
	values := []SourceItem{}
	if len(sourceIDs) == 0 {
		return values, nil
	}
	ids, err := json.Marshal(sourceIDs)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT source_reports.source_id,
json_extract(articles.data,'$.title'), articles.url, json_extract(articles.data,'$.published_at')
FROM source_reports
JOIN sources ON sources.id=source_reports.source_id
JOIN articles ON articles.id=source_reports.report_id
 AND articles.acquisition_scope=COALESCE(json_extract(sources.data,'$.owner_id'),'')
WHERE source_reports.source_id IN (SELECT value FROM json_each(?))
 AND json_extract(articles.data,'$.published_at')>=?
ORDER BY source_reports.source_id,json_extract(articles.data,'$.published_at') DESC`, string(ids), since.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var value SourceItem
		var publishedAt string
		if err := rows.Scan(&value.SourceID, &value.Title, &value.URL, &publishedAt); err != nil {
			return nil, err
		}
		value.PublishedAt, err = time.Parse(time.RFC3339, publishedAt)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// RFC3339 strings do not order fractional and whole seconds correctly.
	sort.SliceStable(values, func(i, j int) bool {
		if values[i].SourceID != values[j].SourceID {
			return values[i].SourceID < values[j].SourceID
		}
		return values[i].PublishedAt.After(values[j].PublishedAt)
	})
	return values, nil
}
