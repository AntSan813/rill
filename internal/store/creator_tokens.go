package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
)

var (
	ErrCreatorCredential           = errors.New("creator credential required")
	ErrCreatorCredentialScope      = errors.New("creator credential station scope")
	ErrCreatorTokenLimit           = errors.New("too many active creator tokens")
	ErrCreatorTokenChanged         = errors.New("creator token changed")
	ErrCreatorTokenInvalid         = errors.New("invalid creator token metadata")
	ErrCreatorGenerationPermission = errors.New("creator credential lacks generation permission")
)

func (s *Store) ensureCreatorTokenSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS creator_station_tokens(
id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id),
account_id TEXT NOT NULL REFERENCES accounts(id), credential_version INTEGER NOT NULL,
token_hash TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
revision INTEGER NOT NULL CHECK(revision>=1), created_at TEXT NOT NULL,
expires_at TEXT NOT NULL, revoked_at TEXT, allow_generation INTEGER NOT NULL DEFAULT 0 CHECK(allow_generation IN (0,1)));
CREATE INDEX IF NOT EXISTS creator_token_station ON creator_station_tokens(station_id,created_at);`)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, "PRAGMA table_info(creator_station_tokens)")
	if err != nil {
		return err
	}
	allowGeneration := false
	for rows.Next() {
		var cid, notNull, primary int
		var name, kind string
		var defaultValue any
		if err = rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primary); err != nil {
			rows.Close()
			return err
		}
		allowGeneration = allowGeneration || name == "allow_generation"
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !allowGeneration {
		_, err = s.db.ExecContext(ctx, "ALTER TABLE creator_station_tokens ADD COLUMN allow_generation INTEGER NOT NULL DEFAULT 0 CHECK(allow_generation IN (0,1))")
	}
	return err
}

// creatorTokenOwner requires the exact current account/station owner. An
// administrator cannot issue a credential for someone else's station, and no
// administrative role bypasses the owner's current product capabilities.
func creatorTokenOwner(ctx context.Context, q querier, station, accountID string, capability plans.Capability, now time.Time) (auth.Account, int, error) {
	account, err := accountRecord(ctx, q, accountID)
	if errors.Is(err, auth.ErrAccountNotFound) {
		return account, 0, ErrCreatorCredential
	}
	if err != nil {
		return account, 0, err
	}
	if !account.Active || account.Status != "active" || account.Role != "listener" && account.Role != "admin" {
		return account, 0, ErrCreatorCredential
	}
	channel, err := one[domain.Channel](q.QueryRowContext(ctx, "SELECT data FROM channels WHERE id=?", station))
	if err != nil {
		return account, 0, err
	}
	if channel.OwnerID == "" || channel.OwnerID == "system" || channel.OwnerID != account.ListenerID {
		return account, 0, ErrNotFound
	}
	if capability != "" {
		access, err := accountAccess(ctx, q, accountID, now)
		if err != nil {
			return account, 0, err
		}
		if !access.Allows(capability) {
			return account, 0, usage.Denied("plan_required")
		}
	}
	var version int
	err = q.QueryRowContext(ctx, "SELECT credential_version FROM accounts WHERE id=?", accountID).Scan(&version)
	return account, version, err
}

func (s *Store) IssueCreatorToken(ctx context.Context, station, accountID string, request domain.CreatorTokenRequest, now time.Time) (domain.CreatorToken, string, error) {
	request.Name = strings.TrimSpace(request.Name)
	if request.ExpiresInDays == 0 {
		request.ExpiresInDays = domain.CreatorTokenDefaultDays
	}
	if request.Name == "" || len([]rune(request.Name)) > 80 || strings.ContainsAny(request.Name, "\r\n\x00") || request.ExpiresInDays < 1 || request.ExpiresInDays > domain.CreatorTokenMaximumDays {
		return domain.CreatorToken{}, "", ErrCreatorTokenInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.CreatorToken{}, "", err
	}
	defer tx.Rollback()
	_, version, err := creatorTokenOwner(ctx, tx, station, accountID, plans.WriteScripts, now)
	if err != nil {
		return domain.CreatorToken{}, "", err
	}
	if request.AllowGeneration {
		if _, _, err = creatorTokenOwner(ctx, tx, station, accountID, plans.NewProduction, now); err != nil {
			return domain.CreatorToken{}, "", err
		}
	}
	var active int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM creator_station_tokens
WHERE station_id=? AND account_id=? AND credential_version=? AND revoked_at IS NULL AND expires_at>?`, station, accountID, version, now.UTC().Format(sqlTimeLayout)).Scan(&active); err != nil {
		return domain.CreatorToken{}, "", err
	}
	if active >= domain.CreatorTokenActiveLimit {
		return domain.CreatorToken{}, "", ErrCreatorTokenLimit
	}
	var nonce [32]byte
	var identity [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return domain.CreatorToken{}, "", err
	}
	if _, err = rand.Read(identity[:]); err != nil {
		return domain.CreatorToken{}, "", err
	}
	token := "ffcreator_" + base64.RawURLEncoding.EncodeToString(nonce[:])
	value := domain.CreatorToken{ID: "creator-token-" + hex.EncodeToString(identity[:]), StationID: station, Name: request.Name, Revision: 1, Status: domain.CreatorTokenActive, CreatedAt: now.UTC(), ExpiresAt: now.UTC().Add(time.Duration(request.ExpiresInDays) * 24 * time.Hour)}
	value.AllowGeneration = request.AllowGeneration
	_, err = tx.ExecContext(ctx, `INSERT INTO creator_station_tokens(id,station_id,account_id,credential_version,token_hash,name,revision,created_at,expires_at,allow_generation)
VALUES(?,?,?,?,?,?,?,?,?,?)`, value.ID, station, accountID, version, auth.HashSecret(token), value.Name, value.Revision, value.CreatedAt.Format(sqlTimeLayout), value.ExpiresAt.Format(sqlTimeLayout), value.AllowGeneration)
	if err != nil {
		return domain.CreatorToken{}, "", err
	}
	return value, token, tx.Commit()
}

func creatorTokenState(value domain.CreatorToken, currentCredential bool, now time.Time) domain.CreatorTokenStatus {
	if value.RevokedAt != nil {
		return domain.CreatorTokenRevoked
	}
	if !currentCredential {
		return domain.CreatorTokenInvalidated
	}
	if !now.Before(value.ExpiresAt) {
		return domain.CreatorTokenExpired
	}
	return domain.CreatorTokenActive
}

func scanCreatorToken(row interface{ Scan(...any) error }, currentVersion int, now time.Time) (domain.CreatorToken, error) {
	var value domain.CreatorToken
	var created, expires string
	var revoked sql.NullString
	var credentialVersion int
	err := row.Scan(&value.ID, &value.StationID, &value.Name, &value.Revision, &created, &expires, &revoked, &credentialVersion, &value.AllowGeneration)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	value.CreatedAt, err = time.Parse(sqlTimeLayout, created)
	if err == nil {
		value.ExpiresAt, err = time.Parse(sqlTimeLayout, expires)
	}
	if err == nil && revoked.Valid {
		var at time.Time
		at, err = time.Parse(sqlTimeLayout, revoked.String)
		value.RevokedAt = &at
	}
	if err == nil {
		value.Status = creatorTokenState(value, credentialVersion == currentVersion, now)
	}
	return value, err
}

const creatorTokenColumns = "id,station_id,name,revision,created_at,expires_at,revoked_at,credential_version,allow_generation"

func (s *Store) CreatorTokens(ctx context.Context, station, accountID string, now time.Time) ([]domain.CreatorToken, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, currentVersion, err := creatorTokenOwner(ctx, tx, station, accountID, "", now)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+creatorTokenColumns+" FROM creator_station_tokens WHERE station_id=? AND account_id=? ORDER BY created_at DESC,id LIMIT 100", station, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []domain.CreatorToken{}
	for rows.Next() {
		value, err := scanCreatorToken(rows, currentVersion, now)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func (s *Store) RevokeCreatorToken(ctx context.Context, station, id, accountID string, expected int, now time.Time) (domain.CreatorToken, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.CreatorToken{}, err
	}
	defer tx.Rollback()
	_, currentVersion, err := creatorTokenOwner(ctx, tx, station, accountID, "", now)
	if err != nil {
		return domain.CreatorToken{}, err
	}
	value, err := scanCreatorToken(tx.QueryRowContext(ctx, "SELECT "+creatorTokenColumns+" FROM creator_station_tokens WHERE station_id=? AND id=? AND account_id=?", station, id, accountID), currentVersion, now)
	if err != nil {
		return value, err
	}
	if expected < 1 || value.Revision != expected && !(value.RevokedAt != nil && value.Revision == expected+1) {
		return value, ErrCreatorTokenChanged
	}
	if value.RevokedAt != nil {
		return value, nil
	}
	at := now.UTC()
	value.RevokedAt, value.Revision, value.Status = &at, value.Revision+1, domain.CreatorTokenRevoked
	_, err = tx.ExecContext(ctx, "UPDATE creator_station_tokens SET revision=?,revoked_at=? WHERE id=?", value.Revision, at.Format(sqlTimeLayout), id)
	if err != nil {
		return value, err
	}
	return value, tx.Commit()
}

func creatorCredential(ctx context.Context, q querier, station, tokenHash string, capability plans.Capability, now time.Time) (auth.Principal, auth.CreatorCredential, error) {
	var scope auth.CreatorCredential
	var version int
	var expires string
	var revoked sql.NullString
	var allowGeneration bool
	err := q.QueryRowContext(ctx, `SELECT id,station_id,account_id,credential_version,token_hash,expires_at,revoked_at,allow_generation
FROM creator_station_tokens WHERE token_hash=?`, tokenHash).Scan(&scope.TokenID, &scope.StationID, &scope.AccountID, &version, &scope.Hash, &expires, &revoked, &allowGeneration)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.Principal{}, scope, ErrCreatorCredential
	}
	if err != nil {
		return auth.Principal{}, scope, err
	}
	expiry, err := time.Parse(sqlTimeLayout, expires)
	if err != nil {
		return auth.Principal{}, scope, err
	}
	if revoked.Valid || !now.Before(expiry) || subtle.ConstantTimeCompare([]byte(scope.Hash), []byte(tokenHash)) != 1 {
		return auth.Principal{}, scope, ErrCreatorCredential
	}
	if scope.StationID != station {
		return auth.Principal{}, scope, ErrCreatorCredentialScope
	}
	if capability == plans.NewProduction && !allowGeneration {
		return auth.Principal{}, scope, ErrCreatorGenerationPermission
	}
	account, currentVersion, err := creatorTokenOwner(ctx, q, station, scope.AccountID, capability, now)
	if errors.Is(err, ErrNotFound) {
		return auth.Principal{}, scope, ErrCreatorCredential
	}
	if err != nil {
		return auth.Principal{}, scope, err
	}
	if version != currentVersion {
		return auth.Principal{}, scope, ErrCreatorCredential
	}
	principal := account.Principal
	principal.Role = "listener"
	return principal, scope, nil
}

func validCreatorSecret(token string) bool {
	if !strings.HasPrefix(token, "ffcreator_") || len(token) != len("ffcreator_")+43 {
		return false
	}
	value, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, "ffcreator_"))
	return err == nil && len(value) == 32
}

func (s *Store) AuthorizeCreatorToken(ctx context.Context, station, token string, capability plans.Capability, now time.Time) (auth.Principal, auth.CreatorCredential, error) {
	if !validCreatorSecret(token) {
		return auth.Principal{}, auth.CreatorCredential{}, ErrCreatorCredential
	}
	return creatorCredential(ctx, s.db, station, auth.HashSecret(token), capability, now)
}

// checkCreatorCredential fences each machine mutation and idempotent receipt
// lookup within its transaction. Session callers retain existing authorization.
func checkCreatorCredential(ctx context.Context, q querier, station string, capability plans.Capability, now time.Time) error {
	scope, ok := auth.CreatorCredentialFromContext(ctx)
	if !ok {
		return nil
	}
	if scope.StationID != station {
		return ErrCreatorCredentialScope
	}
	_, current, err := creatorCredential(ctx, q, station, scope.Hash, capability, now)
	if err == nil && (current.TokenID != scope.TokenID || current.AccountID != scope.AccountID) {
		return ErrCreatorCredential
	}
	return err
}

// An account owner can deliberately reuse documents across their stations in
// the app. A machine credential sees only documents created for its station.
func checkCreatorDocumentScope(ctx context.Context, q querier, station string, refs []domain.StoryDocumentReference) error {
	credential, ok := auth.CreatorCredentialFromContext(ctx)
	if !ok {
		return nil
	}
	if credential.StationID != station {
		return ErrCreatorCredentialScope
	}
	for _, ref := range refs {
		var origin string
		err := q.QueryRowContext(ctx, "SELECT origin_station_id FROM creator_story_documents WHERE id=?", ref.DocumentID).Scan(&origin)
		if errors.Is(err, sql.ErrNoRows) || err == nil && origin != station {
			return ErrCreatorCredentialScope
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ValidateCreatorReferenceScope(ctx context.Context, station string, refs []domain.StoryDocumentReference) error {
	return checkCreatorDocumentScope(ctx, s.db, station, refs)
}
