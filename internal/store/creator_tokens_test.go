package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
)

func tokenFixture(t *testing.T) (*Store, domain.Channel, auth.Account, time.Time) {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "creator.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	at := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	account := auth.Account{Principal: auth.Principal{AccountID: "owner-account", ListenerID: "owner-listener", Handle: "owner", Role: "listener"}, Email: "owner@fixture.example", Active: true, Status: "active", BaseTier: plans.Creator, CreatedAt: at}
	if err := db.CreateAccount(context.Background(), account); err != nil {
		t.Fatal(err)
	}
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "creator-station", account.ListenerID, "private"
	channel.PublicationMode, channel.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	channel, err = db.EnsureChannel(context.Background(), channel)
	if err != nil {
		t.Fatal(err)
	}
	return db, channel, account, at
}

func TestCreatorTokensHashedBoundedRevocationAndExpiry(t *testing.T) {
	db, channel, account, at := tokenFixture(t)
	ctx := context.Background()
	var first domain.CreatorToken
	var secret string
	for i := 0; i < domain.CreatorTokenActiveLimit; i++ {
		metadata, token, err := db.IssueCreatorToken(ctx, channel.ID, account.AccountID, domain.CreatorTokenRequest{Name: "Local reviewed pipeline", ExpiresInDays: 1}, at)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first, secret = metadata, token
		}
	}
	if _, _, err := db.IssueCreatorToken(ctx, channel.ID, account.AccountID, domain.CreatorTokenRequest{Name: "Sixth"}, at); !errors.Is(err, ErrCreatorTokenLimit) {
		t.Fatal("active token limit was not enforced", err)
	}
	var hash, persistedName string
	if err := db.db.QueryRowContext(ctx, "SELECT token_hash,name FROM creator_station_tokens WHERE id=?", first.ID).Scan(&hash, &persistedName); err != nil {
		t.Fatal(err)
	}
	if hash == secret || hash != auth.HashSecret(secret) || strings.Contains(persistedName, secret) {
		t.Fatal("credential was not hashed at rest")
	}
	if _, _, err := db.AuthorizeCreatorToken(ctx, channel.ID, secret, plans.WriteScripts, at.Add(24*time.Hour)); !errors.Is(err, ErrCreatorCredential) {
		t.Fatal("exclusive expiry did not reject credential", err)
	}
	expired, err := db.CreatorTokens(ctx, channel.ID, account.AccountID, at.Add(24*time.Hour))
	if err != nil || len(expired) != domain.CreatorTokenActiveLimit || expired[0].Status != domain.CreatorTokenExpired {
		t.Fatal("exclusive expiry was not reflected in safe metadata", err)
	}
	value, err := db.RevokeCreatorToken(ctx, channel.ID, first.ID, account.AccountID, 1, at.Add(time.Minute))
	if err != nil || value.Revision != 2 || value.RevokedAt == nil || value.Status != domain.CreatorTokenRevoked {
		t.Fatal("revocation did not persist", err)
	}
	retry, err := db.RevokeCreatorToken(ctx, channel.ID, first.ID, account.AccountID, 1, at.Add(2*time.Minute))
	if err != nil || domain.JSONHash(retry) != domain.JSONHash(value) {
		t.Fatal("revocation retry changed the exact metadata", err)
	}
	if _, _, err := db.AuthorizeCreatorToken(ctx, channel.ID, secret, "", at); !errors.Is(err, ErrCreatorCredential) {
		t.Fatal("revoked token still granted reads", err)
	}
	if _, _, err := db.IssueCreatorToken(ctx, channel.ID, account.AccountID, domain.CreatorTokenRequest{Name: "Replacement"}, at); err != nil {
		t.Fatal("revocation did not release bounded slot", err)
	}
	if _, err := db.RevokeCreatorToken(ctx, channel.ID, first.ID, account.AccountID, 7, at); !errors.Is(err, ErrCreatorTokenChanged) {
		t.Fatal("stale revocation accepted", err)
	}
	for _, request := range []domain.CreatorTokenRequest{{Name: ""}, {Name: "bad\nname"}, {Name: "Bounded", ExpiresInDays: 91}, {Name: "Bounded", ExpiresInDays: -1}} {
		if _, _, err := db.IssueCreatorToken(ctx, channel.ID, account.AccountID, request, at); !errors.Is(err, ErrCreatorTokenInvalid) {
			t.Fatal("invalid lifetime/name was accepted", err)
		}
	}
}

func TestCreatorTokensPasswordRecoveryListsInvalidatedAndAllowsReplacement(t *testing.T) {
	db, channel, account, at := tokenFixture(t)
	ctx := context.Background()
	secrets := []string{}
	for i := 0; i < domain.CreatorTokenActiveLimit; i++ {
		value, token, err := db.IssueCreatorToken(ctx, channel.ID, account.AccountID, domain.CreatorTokenRequest{Name: "Before account recovery"}, at)
		if err != nil || value.Status != domain.CreatorTokenActive {
			t.Fatal("current credential was not reported active", err)
		}
		secrets = append(secrets, token)
	}
	recoverySecret := strings.Repeat("A", 43)
	if _, err := db.SavePasswordReset(ctx, auth.HashSecret(recoverySecret), account.AccountID, 1, at, at.Add(time.Hour), "", 0); err != nil {
		t.Fatal(err)
	}
	service, err := auth.New(db, "https://fixture.example")
	if err != nil {
		t.Fatal(err)
	}
	service.Now = func() time.Time { return at }
	t.Cleanup(service.Close)
	if err := service.Reset(ctx, recoverySecret, "a renewed fixture recovery password"); err != nil {
		t.Fatal(err)
	}
	values, err := db.CreatorTokens(ctx, channel.ID, account.AccountID, at)
	if err != nil || len(values) != domain.CreatorTokenActiveLimit {
		t.Fatal("recovery lost credential metadata", err)
	}
	for _, value := range values {
		if value.Status != domain.CreatorTokenInvalidated || value.RevokedAt != nil || value.Revision != 1 || !at.Before(value.ExpiresAt) {
			t.Fatal("prior account credentials remained active or history was fabricated", value.Status)
		}
	}
	for _, token := range secrets {
		if _, _, err := db.AuthorizeCreatorToken(ctx, channel.ID, token, "", at); !errors.Is(err, ErrCreatorCredential) {
			t.Fatal("password recovery retained old machine authority", err)
		}
	}
	newCredential, newSecret, err := db.IssueCreatorToken(ctx, channel.ID, account.AccountID, domain.CreatorTokenRequest{Name: "Replacement after recovery"}, at)
	if err != nil || newCredential.Status != domain.CreatorTokenActive {
		t.Fatal("invalidated credentials incorrectly consumed the current active limit", err)
	}
	values, err = db.CreatorTokens(ctx, channel.ID, account.AccountID, at)
	if err != nil {
		t.Fatal(err)
	}
	active, invalidated := 0, 0
	for _, value := range values {
		if value.Status == domain.CreatorTokenActive {
			active++
		}
		if value.Status == domain.CreatorTokenInvalidated {
			invalidated++
		}
	}
	if active != 1 || invalidated != domain.CreatorTokenActiveLimit {
		t.Fatal("metadata did not distinguish current and recovered credentials", active, invalidated)
	}
	raw, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range append(secrets, newSecret, "token_hash", "credential_version", account.AccountID) {
		if strings.Contains(string(raw), forbidden) {
			t.Fatal("credential status metadata exposed a secret or internal identity")
		}
	}
}

func TestCreatorTokensRecheckOwnerAccountGrantAndTransactionalScope(t *testing.T) {
	db, channel, account, at := tokenFixture(t)
	ctx := context.Background()
	admin := auth.Account{Principal: auth.Principal{AccountID: "admin-account", ListenerID: "admin-listener", Handle: "admin", Role: "admin"}, Active: true, Status: "active", BaseTier: plans.Free, CreatedAt: at}
	if err := db.CreateAccount(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.IssueCreatorToken(ctx, channel.ID, admin.AccountID, domain.CreatorTokenRequest{Name: "Other owner's station"}, at); !errors.Is(err, ErrNotFound) {
		t.Fatal("administrator issued a token for another owner's station", err)
	}
	adminStation := channel
	adminStation.ID, adminStation.OwnerID = "admin-station", admin.ListenerID
	if _, err := db.EnsureChannel(ctx, adminStation); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.IssueCreatorToken(ctx, adminStation.ID, admin.AccountID, domain.CreatorTokenRequest{Name: "No admin plan bypass"}, at); err == nil {
		t.Fatal("admin role bypassed owner plan")
	}
	if _, err := db.db.ExecContext(ctx, "UPDATE accounts SET base_tier='free' WHERE id=?", account.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ChangeAccountGrant(ctx, admin.AccountID, account.AccountID, "assign", 0, plans.Creator, time.Hour, "timed-grant", at); err != nil {
		t.Fatal(err)
	}
	_, secret, err := db.IssueCreatorToken(ctx, channel.ID, account.AccountID, domain.CreatorTokenRequest{Name: "Timed owner"}, at)
	if err != nil {
		t.Fatal(err)
	}
	principal, credential, err := db.AuthorizeCreatorToken(ctx, channel.ID, secret, plans.WriteScripts, at)
	if err != nil || principal.AccountID != account.AccountID || principal.IsAdmin() {
		t.Fatal("wrong machine principal", err)
	}
	if _, _, err := db.AuthorizeCreatorToken(ctx, channel.ID, secret, "", at.Add(time.Hour)); err != nil {
		t.Fatal("grant expiry removed saved-work read access", err)
	}
	if _, _, err := db.AuthorizeCreatorToken(ctx, channel.ID, secret, plans.WriteScripts, at.Add(time.Hour)); err == nil {
		t.Fatal("grant expiry retained write permission")
	} else if denied, ok := usage.Blocked(err); !ok || denied.Code != "plan_required" {
		t.Fatal("grant expiry has wrong failure", err)
	}
	other := channel
	other.ID = "second-owned-station"
	if _, err := db.EnsureChannel(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.AuthorizeCreatorToken(ctx, other.ID, secret, "", at); !errors.Is(err, ErrCreatorCredentialScope) {
		t.Fatal("token crossed between one owner's stations", err)
	}
	machineCtx := auth.WithCreatorCredential(ctx, credential)
	if err := db.RevokeAccount(ctx, account.AccountID, at); err != nil {
		t.Fatal(err)
	}
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkCreatorCredential(machineCtx, tx, channel.ID, plans.WriteScripts, at); !errors.Is(err, ErrCreatorCredential) {
		t.Fatal("transaction used authorization from before account revocation", err)
	}
	tx.Rollback()
	if _, err := db.db.ExecContext(ctx, "UPDATE accounts SET active=1,status='active' WHERE id=?", account.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.AuthorizeCreatorToken(ctx, channel.ID, secret, "", at); !errors.Is(err, ErrCreatorCredential) {
		t.Fatal("account reactivation revived revoked credentials", err)
	}
}
