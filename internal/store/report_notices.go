package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"

	"github.com/AntSan813/rill/internal/auth"
)

func (s *Store) ensureReportNoticeSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS listener_report_deliveries(
 report_id TEXT PRIMARY KEY, address_hash TEXT NOT NULL,
 attempted_at TEXT NOT NULL, sent_at TEXT);
CREATE INDEX IF NOT EXISTS listener_report_delivery_time ON listener_report_deliveries(attempted_at);
CREATE INDEX IF NOT EXISTS listener_report_delivery_pending ON listener_report_deliveries(address_hash,sent_at);`)
	return err
}

// administratorMailboxes is shared with access-request notices. Normalize and
// deduplicate active administrator addresses before applying deterministic order.
func administratorMailboxes(ctx context.Context, q querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT email FROM accounts WHERE active=1 AND role='admin' AND email<>''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	addresses := []string{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		address, err := auth.NormalizeEmail(raw)
		if err == nil && !seen[address] {
			seen[address] = true
			addresses = append(addresses, address)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(addresses)
	return addresses, nil
}

// ReserveReportNotice chooses one eligible administrator. The report key makes
// reservation durable across repeated calls, concurrent submissions and failed
// sends; address rotation cannot resend an already attempted report. An empty
// address_hash reserves a suppressed notice, excluded from send allowances.
// Its sent_at records acknowledgement in a subsequently delivered summary.
func (s *Store) ReserveReportNotice(ctx context.Context, reportID string, now time.Time) (auth.ReportNoticeReservation, error) {
	reservation := auth.ReportNoticeReservation{}
	if reportID == "" || now.IsZero() {
		return reservation, auth.ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return reservation, err
	}
	defer tx.Rollback()
	addresses, err := administratorMailboxes(ctx, tx)
	if err != nil || len(addresses) == 0 {
		return reservation, err
	}
	var submitter string
	if err := tx.QueryRowContext(ctx, "SELECT submitter_key FROM listener_reports WHERE id=?", reportID).Scan(&submitter); err != nil {
		return reservation, err
	}
	var exists int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM listener_report_deliveries WHERE report_id=?", reportID).Scan(&exists)
	if err == nil {
		return reservation, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return reservation, err
	}
	var total, account int
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(CASE WHEN r.submitter_key=? THEN 1 END)
FROM listener_report_deliveries d LEFT JOIN listener_reports r ON r.id=d.report_id
WHERE d.address_hash<>'' AND d.attempted_at>?`, submitter, now.Add(-time.Hour).UTC().Format(sqlTimeLayout)).Scan(&total, &account)
	if err != nil {
		return reservation, err
	}
	addressHash := ""
	if total < auth.AdminReportNoticesPerHour && account < auth.AdminReportNoticesPerAccountPerHour {
		addressHash = auth.HashSecret(addresses[0])
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MAX(rowid),0)
FROM listener_report_deliveries WHERE address_hash='' AND sent_at IS NULL`).Scan(&reservation.ReportsNotEmailed, &reservation.SuppressedThrough); err != nil {
			return reservation, err
		}
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO listener_report_deliveries(report_id,address_hash,attempted_at)
 VALUES(?,?,?) ON CONFLICT(report_id) DO NOTHING`, reportID, addressHash, now.UTC().Format(sqlTimeLayout))
	if err != nil {
		return reservation, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return reservation, err
	}
	if err := tx.Commit(); err != nil {
		return reservation, err
	}
	if count != 0 && addressHash != "" {
		reservation.To = addresses[0]
	}
	return reservation, nil
}

func (s *Store) ReportNoticeSent(ctx context.Context, reportID string, suppressedThrough int64, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE listener_report_deliveries SET sent_at=? WHERE report_id=? AND address_hash<>'' AND sent_at IS NULL", now.UTC().Format(sqlTimeLayout), reportID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return auth.ErrAccountNotFound
	}
	// The reservation's high-water rowid excludes suppressions arriving while
	// SMTP was in flight, even when they have exactly the same server clock.
	if _, err := tx.ExecContext(ctx, "UPDATE listener_report_deliveries SET sent_at=? WHERE address_hash='' AND sent_at IS NULL AND rowid<=?", now.UTC().Format(sqlTimeLayout), suppressedThrough); err != nil {
		return err
	}
	return tx.Commit()
}
