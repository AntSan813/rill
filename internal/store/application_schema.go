package store

import (
	"context"
	"database/sql"
	"fmt"
)

// Historical nonadditive migrations cannot run beside a live process. Refuse
// those old schemas before writing anything, rather than quietly upgrading
// them. Missing whole tables are fine: startup creates their current schema.
func checkApplicationSchema(ctx context.Context, db *sql.DB) error {
	for table, required := range map[string][]string{
		"articles":               {"acquisition_scope"},
		"accounts":               {"email", "status", "revision", "base_tier", "activated_at", "password_hash", "credential_version"},
		"creator_station_tokens": {"allow_generation"},
		"listener_preferences":   {"transition_style"},
		"listener_sessions":      {"account_id", "test_traffic"},
		"usage_events":           {"admitted", "payer_id", "settled", "charged_microusd"},
	} {
		rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
		if err != nil {
			return err
		}
		columns := map[string]bool{}
		for rows.Next() {
			var id, required, primary int
			var name, kind string
			var defaultValue any
			if err := rows.Scan(&id, &name, &kind, &required, &defaultValue, &primary); err != nil {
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
		if len(columns) == 0 {
			continue
		}
		for _, name := range required {
			if !columns[name] {
				return fmt.Errorf("application startup refuses legacy schema %s.%s; an offline compatible migration is required", table, name)
			}
		}
	}
	var oldIndex int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='index' AND name='source_name'").Scan(&oldIndex); err != nil {
		return err
	}
	if oldIndex != 0 {
		return fmt.Errorf("application startup refuses legacy source_name index; an offline compatible migration is required")
	}
	// EnsureCatalog's historical first-run path rewrites legacy story/channel
	// links. Current catalogs only read their seed marker. Refuse a populated
	// pre-catalog database instead of performing that rewrite at startup.
	var catalogTable, initialized int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='catalog_meta'").Scan(&catalogTable); err != nil {
		return err
	}
	if catalogTable > 0 {
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM catalog_meta").Scan(&initialized); err != nil {
			return err
		}
	}
	if initialized == 0 {
		for _, table := range []string{"channels", "articles", "stories"} {
			var exists, rows int
			if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				continue
			}
			if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&rows); err != nil {
				return err
			}
			if rows > 0 {
				return fmt.Errorf("application startup refuses populated pre-catalog data; an offline compatible migration is required")
			}
		}
	}
	return nil
}
