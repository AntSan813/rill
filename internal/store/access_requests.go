package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
)

// Access requests and delivery reservations are additive. Startup never changes
// existing accounts, invitations, grants, sessions or publication/history rows.
func (s *Store) ensureAccessRequestSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS access_requests(
 id TEXT PRIMARY KEY, email TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('pending','invited','dismissed')),
 first_requested_at TEXT NOT NULL, last_requested_at TEXT NOT NULL,
 receipt_sent_at TEXT, decided_at TEXT, decided_by TEXT NOT NULL DEFAULT '', invitation_id TEXT NOT NULL DEFAULT '');
CREATE UNIQUE INDEX IF NOT EXISTS access_requests_pending_email ON access_requests(email) WHERE status='pending';
CREATE INDEX IF NOT EXISTS access_requests_pending_order ON access_requests(status,last_requested_at DESC,id);
CREATE TABLE IF NOT EXISTS access_request_deliveries(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 category TEXT NOT NULL CHECK(category IN ('submission','receipt','admin_notice')),
 address_hash TEXT NOT NULL, attempted_at TEXT NOT NULL, sent_at TEXT);
CREATE INDEX IF NOT EXISTS access_request_delivery_category_time ON access_request_deliveries(category,attempted_at);
CREATE INDEX IF NOT EXISTS access_request_delivery_address_time ON access_request_deliveries(address_hash,attempted_at);`)
	return err
}

const accessRequestColumns = "id,email,status,first_requested_at,last_requested_at,receipt_sent_at,decided_at,decided_by,invitation_id"

func scanAccessRequest(row accountScanner, additional ...any) (auth.AccessRequest, error) {
	var request auth.AccessRequest
	var first, last string
	var receipt, decided sql.NullString
	targets := []any{&request.ID, &request.Email, &request.Status, &first, &last, &receipt, &decided, &request.DecidedBy, &request.InvitationID}
	err := row.Scan(append(targets, additional...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return request, auth.ErrAccountNotFound
	}
	if err != nil {
		return request, err
	}
	request.FirstRequestedAt, err = time.Parse(sqlTimeLayout, first)
	if err != nil {
		return request, err
	}
	request.LastRequestedAt, err = time.Parse(sqlTimeLayout, last)
	if err != nil {
		return request, err
	}
	for _, field := range []struct {
		value  sql.NullString
		target **time.Time
	}{{receipt, &request.ReceiptSentAt}, {decided, &request.DecidedAt}} {
		if field.value.Valid {
			at, e := time.Parse(sqlTimeLayout, field.value.String)
			if e != nil {
				return request, e
			}
			*field.target = &at
		}
	}
	return request, nil
}
func accessRequestRecord(ctx context.Context, q querier, id string) (auth.AccessRequest, error) {
	return scanAccessRequest(q.QueryRowContext(ctx, "SELECT "+accessRequestColumns+" FROM access_requests WHERE id=?", id))
}
func (s *Store) AccessRequest(ctx context.Context, id string) (auth.AccessRequest, error) {
	return accessRequestRecord(ctx, s.db, id)
}
func (s *Store) AccessRequests(ctx context.Context) (auth.AccessRequestList, error) {
	result := auth.AccessRequestList{Requests: []auth.AccessRequest{}}
	rows, err := s.db.QueryContext(ctx, "SELECT "+accessRequestColumns+",COUNT(*) OVER() FROM access_requests WHERE status='pending' ORDER BY last_requested_at DESC,id LIMIT 100")
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		request, e := scanAccessRequest(rows, &result.Total)
		if e != nil {
			return result, e
		}
		result.Requests = append(result.Requests, request)
	}
	return result, rows.Err()
}

// Every submission admitted by the HTTP peer/address limits and honeypot check
// records its timestamp/hash in this transaction before any target lookup.
// Global allowances depend only on these rows, including over-cap submissions,
// unavailable delivery and saturated workers. Address state cannot refund them.
func (s *Store) RecordAccessRequest(ctx context.Context, candidate auth.AccessRequest) (auth.AccessRequestSubmission, error) {
	result := auth.AccessRequestSubmission{}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	now := candidate.LastRequestedAt
	if _, err = tx.ExecContext(ctx, "DELETE FROM access_request_deliveries WHERE category='submission' AND attempted_at<=?", now.Add(-24*time.Hour).UTC().Format(sqlTimeLayout)); err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO access_request_deliveries(category,address_hash,attempted_at) VALUES('submission',?,?)", auth.HashSecret(candidate.Email), now.UTC().Format(sqlTimeLayout)); err != nil {
		return result, err
	}
	var daily, hourly int
	if err = tx.QueryRowContext(ctx, "SELECT count(*),count(CASE WHEN attempted_at>? THEN 1 END) FROM access_request_deliveries WHERE category='submission'", now.Add(-time.Hour).UTC().Format(sqlTimeLayout)).Scan(&daily, &hourly); err != nil {
		return result, err
	}
	if daily > auth.AccessSubmissionDaily {
		result.Kind = "limited"
		return result, tx.Commit()
	}
	result.ReceiptAllowed = hourly <= auth.AccessSubmissionHourly
	result.NoticeAllowed = hourly <= auth.AccessNoticeHourly
	var found bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM account_invitations i JOIN accounts a ON a.id=i.account_id
 WHERE a.email=? AND i.accepted_at IS NULL AND i.revoked_at IS NULL AND i.expires_at>?)`, candidate.Email, candidate.LastRequestedAt.UTC().Format(sqlTimeLayout)).Scan(&found)
	if err != nil {
		return result, err
	}
	if found {
		result.Kind = "invited"
		return result, tx.Commit()
	}
	var status string
	var active bool
	err = tx.QueryRowContext(ctx, "SELECT status,active FROM accounts WHERE email=?", candidate.Email).Scan(&status, &active)
	if err == nil {
		if status == "active" && active {
			result.Kind = "account"
			return result, tx.Commit()
		}
		if status != "pending" || active {
			result.Kind = "inactive"
			return result, tx.Commit()
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	result.Kind = "pending"
	request, err := scanAccessRequest(tx.QueryRowContext(ctx, "SELECT "+accessRequestColumns+" FROM access_requests WHERE email=? AND status='pending'", candidate.Email))
	if errors.Is(err, auth.ErrAccountNotFound) {
		_, err = tx.ExecContext(ctx, "INSERT INTO access_requests(id,email,status,first_requested_at,last_requested_at) VALUES(?,?,'pending',?,?)", candidate.ID, candidate.Email, candidate.FirstRequestedAt.UTC().Format(sqlTimeLayout), candidate.LastRequestedAt.UTC().Format(sqlTimeLayout))
		if err != nil {
			return result, accountWriteError(err)
		}
		result.New = true
		request.ID = candidate.ID
	} else if err != nil {
		return result, err
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE access_requests SET last_requested_at=? WHERE id=?", candidate.LastRequestedAt.UTC().Format(sqlTimeLayout), request.ID)
		if err != nil {
			return result, err
		}
	}
	result.Request, err = accessRequestRecord(ctx, tx, request.ID)
	if err != nil {
		return result, err
	}
	if result.New {
		result.Administrators, err = administratorMailboxes(ctx, tx)
		if err != nil {
			return result, err
		}
	}
	return result, tx.Commit()
}

func pruneAccessRequestDeliveries(ctx context.Context, tx *sql.Tx, now time.Time) error {
	cutoff := now.Add(-24 * time.Hour).UTC().Format(sqlTimeLayout)
	_, err := tx.ExecContext(ctx, "DELETE FROM access_request_deliveries WHERE category<>'submission' AND attempted_at<=? AND (sent_at IS NULL OR sent_at<=?)", cutoff, cutoff)
	return err
}

// Reservations account for actual recipient attempts, including failures. The
// receipt rule is only a 24-hour per-address cooldown. Site-wide gates were
// already decided from the submission ledger; delivery attempts cannot change
// those allowances. Administrator notices do not consume requester cooldowns.
func (s *Store) ReserveAccessRequestMail(ctx context.Context, category, addressHash string, now time.Time) (int64, error) {
	if category != "receipt" && category != "admin_notice" || addressHash == "" {
		return 0, auth.ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	cutoff := now.Add(-24 * time.Hour).UTC().Format(sqlTimeLayout)
	if err = pruneAccessRequestDeliveries(ctx, tx, now); err != nil {
		return 0, err
	}
	var count int
	if category == "receipt" {
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM access_request_deliveries WHERE category='receipt' AND address_hash=? AND (attempted_at>? OR sent_at>?)", addressHash, cutoff, cutoff).Scan(&count); err != nil {
			return 0, err
		}
		if count > 0 {
			return 0, tx.Commit()
		}
	}
	inserted, err := tx.ExecContext(ctx, "INSERT INTO access_request_deliveries(category,address_hash,attempted_at) VALUES(?,?,?)", category, addressHash, now.UTC().Format(sqlTimeLayout))
	if err != nil {
		return 0, err
	}
	id, err := inserted.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (s *Store) AccessRequestMailSent(ctx context.Context, reservationID int64, requestID string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := now.UTC().Format(sqlTimeLayout)
	result, err := tx.ExecContext(ctx, "UPDATE access_request_deliveries SET sent_at=? WHERE id=?", at, reservationID)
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
	if requestID != "" {
		if _, err = tx.ExecContext(ctx, "UPDATE access_requests SET receipt_sent_at=? WHERE id=?", at, requestID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ProvisionAccessRequestInvitation(ctx context.Context, actor, requestID string, candidate auth.Account, invitation auth.Invitation, hash string) (auth.Account, auth.Invitation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.Account{}, auth.Invitation{}, err
	}
	defer tx.Rollback()
	if err = checkAccountAdmin(ctx, tx, actor); err != nil {
		return auth.Account{}, auth.Invitation{}, err
	}
	request, err := accessRequestRecord(ctx, tx, requestID)
	if err != nil {
		return auth.Account{}, auth.Invitation{}, err
	}
	if request.Status != "pending" || candidate.Email != request.Email {
		return auth.Account{}, auth.Invitation{}, auth.ErrConflict
	}
	account, invitation, err := provisionInvitation(ctx, tx, actor, candidate, invitation, hash)
	if err != nil {
		return account, invitation, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE access_requests SET status='invited',decided_at=?,decided_by=?,invitation_id=? WHERE id=?", invitation.CreatedAt.UTC().Format(sqlTimeLayout), actor, invitation.ID, request.ID)
	if err != nil {
		return account, invitation, err
	}
	return account, invitation, tx.Commit()
}
func (s *Store) DismissAccessRequest(ctx context.Context, actor, id string, now time.Time) (auth.AccessRequest, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.AccessRequest{}, err
	}
	defer tx.Rollback()
	if err = checkAccountAdmin(ctx, tx, actor); err != nil {
		return auth.AccessRequest{}, err
	}
	request, err := accessRequestRecord(ctx, tx, id)
	if err != nil {
		return request, err
	}
	if request.Status != "pending" {
		return request, auth.ErrConflict
	}
	if _, err = tx.ExecContext(ctx, "UPDATE access_requests SET status='dismissed',decided_at=?,decided_by=? WHERE id=?", now.UTC().Format(sqlTimeLayout), actor, id); err != nil {
		return request, err
	}
	request, err = accessRequestRecord(ctx, tx, id)
	if err != nil {
		return request, err
	}
	return request, tx.Commit()
}
