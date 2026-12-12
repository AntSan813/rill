package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

var ErrOwnerRequired = errors.New("station owner required")

// Flags are operator controlled. Session/completion provenance copies this
// value at acceptance; later flag edits never reclassify an old measurement.
func accountTestTraffic(ctx context.Context, q querier, accountID string) (bool, error) {
	if accountID == "" {
		return false, nil
	}
	var value bool
	err := q.QueryRowContext(ctx, `SELECT COALESCE(f.test_traffic,0) FROM accounts a
LEFT JOIN account_traffic_flags f ON f.account_id=a.id WHERE a.id=?`, accountID).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, auth.ErrAccountNotFound
	}
	return value, err
}

func (s *Store) AccountTestTraffic(ctx context.Context, accountID string) (bool, error) {
	return accountTestTraffic(ctx, s.db, accountID)
}

func (s *Store) SetAccountTestTraffic(ctx context.Context, accountID string, value bool) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO account_traffic_flags(account_id,test_traffic)
SELECT id,? FROM accounts WHERE id=? ON CONFLICT(account_id) DO UPDATE SET test_traffic=excluded.test_traffic`, value, accountID)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err == nil && changed != 1 {
		return auth.ErrAccountNotFound
	}
	return err
}

// The additive migration preserves NULL account provenance for every existing
// session. Matching today's accounts.listener_id is never a backfill rule.
func (s *Store) ensureListeningProvenanceColumns(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info(listener_sessions)")
	if err != nil {
		return err
	}
	columns := map[string]bool{}
	for rows.Next() {
		var ordinal, required, primary int
		var name, kind string
		var defaultValue sql.NullString
		if err = rows.Scan(&ordinal, &name, &kind, &required, &defaultValue, &primary); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, column := range []struct{ name, definition string }{
		{"account_id", "TEXT REFERENCES accounts(id)"},
		{"test_traffic", "INTEGER NOT NULL DEFAULT 0 CHECK(test_traffic IN (0,1))"},
	} {
		if !columns[column.name] {
			if _, err = tx.ExecContext(ctx, "ALTER TABLE listener_sessions ADD COLUMN "+column.name+" "+column.definition); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) OwnerInsights(ctx context.Context, stationID, actor string, admin bool, now time.Time) (domain.OwnerInsights, error) {
	value, err := s.OwnerAnalytics(ctx, stationID, actor, admin, 30, now)
	return value.OwnerInsights, err
}
