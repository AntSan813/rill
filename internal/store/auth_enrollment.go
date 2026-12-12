package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/mattn/go-sqlite3"
)

func (s *Store) ensureAccountEnrollmentSchema(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info(accounts)")
	if err != nil {
		return err
	}
	columns := map[string]bool{}
	for rows.Next() {
		var id, required, primary int
		var name, kind string
		var def sql.NullString
		if err = rows.Scan(&id, &name, &kind, &required, &def, &primary); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	definitions := []struct{ name, sql string }{
		{"email", "TEXT NOT NULL DEFAULT ''"}, {"status", "TEXT NOT NULL DEFAULT 'active'"},
		{"revision", "INTEGER NOT NULL DEFAULT 1"}, {"base_tier", "TEXT NOT NULL DEFAULT 'studio'"},
		{"activated_at", "TEXT"}, {"password_hash", "TEXT NOT NULL DEFAULT ''"}, {"credential_version", "INTEGER NOT NULL DEFAULT 1"},
	}
	for _, column := range definitions {
		if !columns[column.name] {
			if _, err = tx.ExecContext(ctx, "ALTER TABLE accounts ADD COLUMN "+column.name+" "+column.sql); err != nil {
				return err
			}
		}
	}
	if !columns["status"] {
		if _, err = tx.ExecContext(ctx, "UPDATE accounts SET status=CASE active WHEN 1 THEN 'active' ELSE 'suspended' END"); err != nil {
			return err
		}
	}
	if !columns["activated_at"] {
		if _, err = tx.ExecContext(ctx, "UPDATE accounts SET activated_at=created_at"); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS account_email ON accounts(email) WHERE email<>'';
CREATE TABLE IF NOT EXISTS account_invitations(
id TEXT PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id), token_hash TEXT UNIQUE NOT NULL,
tier TEXT NOT NULL CHECK(tier IN ('free','creator','studio')), duration_days INTEGER NOT NULL CHECK(duration_days BETWEEN 1 AND 365),
created_at TEXT NOT NULL, expires_at TEXT NOT NULL, accepted_at TEXT, revoked_at TEXT, revision INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS invitation_account ON account_invitations(account_id);
CREATE TABLE IF NOT EXISTS account_password_resets(
token_hash TEXT PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id), credential_version INTEGER NOT NULL,
created_at TEXT NOT NULL, expires_at TEXT NOT NULL, consumed_at TEXT, revoked_at TEXT);
CREATE INDEX IF NOT EXISTS reset_account ON account_password_resets(account_id);
CREATE TABLE IF NOT EXISTS account_grants(
id TEXT PRIMARY KEY, account_id TEXT UNIQUE NOT NULL REFERENCES accounts(id), tier TEXT NOT NULL CHECK(tier IN ('free','creator','studio')),
starts_at TEXT NOT NULL, expires_at TEXT NOT NULL, revoked_at TEXT, revision INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS account_grant_revisions(
account_id TEXT NOT NULL REFERENCES accounts(id), revision INTEGER NOT NULL, id TEXT NOT NULL, tier TEXT NOT NULL,
starts_at TEXT NOT NULL, expires_at TEXT NOT NULL, revoked_at TEXT, PRIMARY KEY(account_id,revision));
CREATE TABLE IF NOT EXISTS account_actions(
id INTEGER PRIMARY KEY AUTOINCREMENT, actor_id TEXT NOT NULL, account_id TEXT NOT NULL REFERENCES accounts(id),
action TEXT NOT NULL, at TEXT NOT NULL, result TEXT NOT NULL, revision INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS account_action_target ON account_actions(account_id,id);`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

const accountColumns = "id,listener_id,role,handle,created_at,active,email,status,revision,base_tier,activated_at"

type accountScanner interface{ Scan(...any) error }

func scanAccount(row accountScanner) (auth.Account, error) {
	var account auth.Account
	var created string
	var activated sql.NullString
	err := row.Scan(&account.AccountID, &account.ListenerID, &account.Role, &account.Handle, &created, &account.Active, &account.Email, &account.Status, &account.Revision, &account.BaseTier, &activated)
	if errors.Is(err, sql.ErrNoRows) {
		return account, auth.ErrAccountNotFound
	}
	if err != nil {
		return account, err
	}
	account.CreatedAt, err = time.Parse(sqlTimeLayout, created)
	if err != nil {
		return account, err
	}
	if activated.Valid {
		at, e := time.Parse(sqlTimeLayout, activated.String)
		if e != nil {
			return account, e
		}
		account.ActivatedAt = &at
	}
	return account, nil
}
func accountRecord(ctx context.Context, q querier, id string) (auth.Account, error) {
	return scanAccount(q.QueryRowContext(ctx, "SELECT "+accountColumns+" FROM accounts WHERE id=?", id))
}
func accountSnapshot(ctx context.Context, q querier, id string, now time.Time) (auth.Account, error) {
	account, err := accountRecord(ctx, q, id)
	if err != nil {
		return account, err
	}
	grant, err := accountGrant(ctx, q, id)
	if err != nil {
		return account, err
	}
	account.Grant = grant
	var policyGrant *plans.Grant
	if grant != nil {
		policyGrant = &grant.Grant
	}
	access, err := plans.Resolve(account.BaseTier, policyGrant, now)
	if err == nil {
		account.Access = &access
	}
	return account, err
}
func checkAccountAdmin(ctx context.Context, tx *sql.Tx, id string) error {
	if auth.IsOperator(ctx) && id == auth.OperatorID {
		return nil
	}
	var active bool
	var role string
	err := tx.QueryRowContext(ctx, "SELECT active,role FROM accounts WHERE id=?", id).Scan(&active, &role)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!active || role != "admin") {
		return auth.ErrUnauthorized
	}
	return err
}
func recordAccountAction(ctx context.Context, tx *sql.Tx, actor, id, action string, now time.Time, revision int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO account_actions(actor_id,account_id,action,at,result,revision) VALUES(?,?,?,?,?,?)", actor, id, action, now.UTC().Format(sqlTimeLayout), "success", revision)
	return err
}
func accountWriteError(err error) error {
	var sqliteError sqlite3.Error
	if errors.As(err, &sqliteError) && (sqliteError.ExtendedCode == sqlite3.ErrConstraintUnique || sqliteError.ExtendedCode == sqlite3.ErrConstraintPrimaryKey) {
		return auth.ErrConflict
	}
	return err
}

// Older stores can retain a case-sensitive handle index. Keep historical
// handles intact and apply the same availability rule to every new account and
// activation, within the immediate write transaction.
func checkAccountHandle(ctx context.Context, tx *sql.Tx, handle, id string) error {
	var taken bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM accounts WHERE lower(handle)=lower(?) AND id<>?)", handle, id).Scan(&taken)
	if err == nil && taken {
		return auth.ErrConflict
	}
	return err
}

func (s *Store) Accounts(ctx context.Context, query string, now time.Time) ([]auth.Account, error) {
	if len(query) > 120 {
		return nil, auth.ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	query = strings.ToLower(strings.TrimSpace(query))
	rows, err := tx.QueryContext(ctx, "SELECT "+accountColumns+" FROM accounts WHERE ?='' OR instr(lower(email),?)>0 OR instr(lower(handle),?)>0 ORDER BY created_at DESC,id LIMIT 500", query, query, query)
	if err != nil {
		return nil, err
	}
	accounts := []auth.Account{}
	for rows.Next() {
		value, e := scanAccount(rows)
		if e != nil {
			rows.Close()
			return nil, e
		}
		accounts = append(accounts, value)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range accounts {
		accounts[i], err = accountSnapshot(ctx, tx, accounts[i].AccountID, now)
		if err != nil {
			return nil, err
		}
	}
	return accounts, nil
}

func revokeAccountSecrets(ctx context.Context, tx *sql.Tx, id string, now time.Time, all bool) error {
	at := now.UTC().Format(sqlTimeLayout)
	statements := []string{
		"UPDATE account_sessions SET revoked_at=? WHERE account_id=? AND revoked_at IS NULL",
		"UPDATE account_login_codes SET consumed_at=? WHERE account_id=? AND consumed_at IS NULL",
	}
	if all {
		statements = append(statements, "UPDATE account_password_resets SET revoked_at=? WHERE account_id=? AND revoked_at IS NULL AND consumed_at IS NULL", "UPDATE account_invitations SET revoked_at=?,revision=revision+1 WHERE account_id=? AND revoked_at IS NULL AND accepted_at IS NULL")
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement, at, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) MutateAccount(ctx context.Context, actor, id, action string, revision int64, now time.Time) (auth.Account, error) {
	if revision < 1 || action != "suspend" && action != "resume" && action != "revoke_sessions" {
		return auth.Account{}, auth.ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.Account{}, err
	}
	defer tx.Rollback()
	if err = checkAccountAdmin(ctx, tx, actor); err != nil {
		return auth.Account{}, err
	}
	account, err := accountRecord(ctx, tx, id)
	if err != nil {
		return account, err
	}
	if account.Revision != revision || action == "resume" && account.Status != "suspended" {
		return account, auth.ErrConflict
	}
	if action == "suspend" && actor == id {
		return account, auth.ErrConflict
	}
	active, status := account.Active, account.Status
	var revoked any
	if action == "suspend" {
		active, status = false, "suspended"
		revoked = now.UTC().Format(sqlTimeLayout)
	}
	if action == "resume" {
		active, status = true, "active"
		if account.ActivatedAt == nil {
			active, status = false, "pending"
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE accounts SET active=?,status=?,revoked_at=?,revision=revision+1,credential_version=credential_version+1 WHERE id=? AND revision=?", active, status, revoked, id, revision); err != nil {
		return account, err
	}
	if action != "resume" {
		if err = revokeAccountSecrets(ctx, tx, id, now, action == "suspend"); err != nil {
			return account, err
		}
	}
	if err = recordAccountAction(ctx, tx, actor, id, action, now, revision+1); err != nil {
		return account, err
	}
	account, err = accountSnapshot(ctx, tx, id, now)
	if err != nil {
		return account, err
	}
	return account, tx.Commit()
}

func (s *Store) AccountActions(ctx context.Context, id string) ([]auth.AccountAction, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,actor_id,account_id,action,at,result,revision FROM account_actions WHERE ?='' OR account_id=? ORDER BY id DESC LIMIT 500", id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []auth.AccountAction{}
	for rows.Next() {
		var value auth.AccountAction
		var at string
		if err = rows.Scan(&value.ID, &value.ActorID, &value.AccountID, &value.Action, &at, &value.Result, &value.Revision); err != nil {
			return nil, err
		}
		value.At, err = time.Parse(sqlTimeLayout, at)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}
