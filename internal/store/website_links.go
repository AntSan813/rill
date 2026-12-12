package store

import (
	"context"
	"encoding/json"

	"github.com/AntSan813/rill/internal/domain"
)

func (s *Store) ensureWebsiteLinksSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS website_links(
source_id TEXT NOT NULL REFERENCES sources(id),
listing_url TEXT NOT NULL,
url TEXT NOT NULL,
data TEXT NOT NULL,
PRIMARY KEY(source_id,listing_url,url));`)
	return err
}

// WebsiteLinks loads only current listing identities. The separate indexed
// existence check preserves the baseline after all historical links rotate out.
func (s *Store) WebsiteLinks(ctx context.Context, sourceID, listingURL string, currentURLs []string) (map[string]domain.WebsiteLink, bool, error) {
	var anyRows bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM website_links WHERE source_id=? AND listing_url=?)", sourceID, listingURL).Scan(&anyRows); err != nil {
		return nil, false, err
	}
	result := make(map[string]domain.WebsiteLink, len(currentURLs))
	if len(currentURLs) == 0 || !anyRows {
		return result, anyRows, nil
	}
	urls, err := json.Marshal(currentURLs)
	if err != nil {
		return nil, false, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT url,data FROM website_links WHERE source_id=? AND listing_url=? AND url IN (SELECT value FROM json_each(?))", sourceID, listingURL, string(urls))
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var link domain.WebsiteLink
		var data []byte
		if err := rows.Scan(&link.URL, &data); err != nil {
			return nil, false, err
		}
		if err := json.Unmarshal(data, &link); err != nil {
			return nil, false, err
		}
		result[link.URL] = link
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return result, anyRows, nil
}

// SaveWebsiteLinks commits the complete observed batch atomically. Repeating a
// completed batch after an import failure does not create another cache row.
func (s *Store) SaveWebsiteLinks(ctx context.Context, sourceID, listingURL string, links []domain.WebsiteLink) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, link := range links {
		data, err := json.Marshal(link)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO website_links(source_id,listing_url,url,data) VALUES(?,?,?,?) ON CONFLICT(source_id,listing_url,url) DO UPDATE SET data=excluded.data`, sourceID, listingURL, link.URL, data); err != nil {
			return err
		}
	}
	return tx.Commit()
}
