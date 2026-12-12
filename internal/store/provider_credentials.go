package store

import (
	"context"
)

func (s *Store) ensureProviderCredentialsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS provider_credentials(
provider TEXT PRIMARY KEY CHECK(provider IN ('gemini','anthropic','openai','openai-compatible')),
revision INTEGER NOT NULL CHECK(revision>=1), ciphertext BLOB, updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS provider_credentials_revisions(
provider TEXT NOT NULL REFERENCES provider_credentials(provider), revision INTEGER NOT NULL CHECK(revision>=1),
ciphertext BLOB, actor_id TEXT NOT NULL, action TEXT NOT NULL, at TEXT NOT NULL, result TEXT NOT NULL,
PRIMARY KEY(provider,revision));`)
	return err
}

func (s *Store) ProviderCredentialRevisions(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT provider,revision FROM provider_credentials ORDER BY provider")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]int64{}
	for rows.Next() {
		var id string
		var revision int64
		if err := rows.Scan(&id, &revision); err != nil {
			return nil, err
		}
		result[id] = revision
	}
	return result, rows.Err()
}
