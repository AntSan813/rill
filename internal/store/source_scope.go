package store

import (
	"context"
	"database/sql"
	"fmt"
)

// Run before Open exposes the store. A dedicated connection is necessary:
// SQLite only permits changing foreign_keys outside a transaction, and the
// articles replacement must not rename the referenced table in its dependents.
func (s *Store) ensureSourceScopeSchema(ctx context.Context) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	scoped, err := hasArticleScope(ctx, conn)
	if err != nil {
		return err
	}
	var legacyIndex int
	if err = conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='index' AND name='source_name'`).Scan(&legacyIndex); err != nil {
		return err
	}
	if scoped && legacyIndex == 0 {
		_, err := conn.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS source_owner_name ON sources(coalesce(json_extract(data,'$.owner_id'),''),lower(json_extract(data,'$.name')));`)
		return err
	}
	if _, err = conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		return err
	}
	defer func() {
		_, restoreErr := conn.ExecContext(context.Background(), "PRAGMA foreign_keys=ON")
		if err == nil {
			err = restoreErr
		}
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Recheck after acquiring the write transaction: another startup may have
	// completed the migration while this connection waited for the lock.
	scoped, err = hasArticleScope(ctx, tx)
	if err != nil {
		return err
	}
	if !scoped {
		// Copy bytes, IDs and URLs exactly. Existing rows are catalog evidence;
		// no ownership or historical acquisition attribution is invented.
		if _, err = tx.ExecContext(ctx, `CREATE TABLE articles_scoped(id TEXT PRIMARY KEY, acquisition_scope TEXT NOT NULL DEFAULT '', url TEXT NOT NULL, data TEXT NOT NULL, UNIQUE(acquisition_scope,url));
INSERT INTO articles_scoped(id,acquisition_scope,url,data) SELECT id,'',url,data FROM articles;
DROP TABLE articles;
ALTER TABLE articles_scoped RENAME TO articles;`); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DROP INDEX IF EXISTS source_name;
CREATE UNIQUE INDEX IF NOT EXISTS source_owner_name ON sources(coalesce(json_extract(data,'$.owner_id'),''),lower(json_extract(data,'$.name')));`); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	broken := rows.Next()
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if broken {
		return fmt.Errorf("source scope migration found an invalid foreign key")
	}
	var integrity string
	if err = tx.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return fmt.Errorf("source scope migration integrity check: %s", integrity)
	}
	return tx.Commit()
}

func hasArticleScope(ctx context.Context, q querier) (bool, error) {
	rows, err := q.QueryContext(ctx, "PRAGMA table_info(articles)")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	scoped := false
	for rows.Next() {
		var ordinal, required, primary int
		var name, kind string
		var defaultValue sql.NullString
		if err := rows.Scan(&ordinal, &name, &kind, &required, &defaultValue, &primary); err != nil {
			return false, err
		}
		scoped = scoped || name == "acquisition_scope"
	}
	return scoped, rows.Err()
}
