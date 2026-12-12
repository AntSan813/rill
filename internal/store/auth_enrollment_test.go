package store

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
)

const enrollmentPassword = "a careful fixture password phrase"

func enrollmentFixture(t *testing.T) (*Store, *auth.Service, auth.Account, *time.Time) {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	service, err := auth.New(db, "https://finalfm.example")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	service.Now = func() time.Time { return now }
	t.Cleanup(func() { service.Close(); db.Close() })
	admin, err := service.CreateAccount(context.Background(), "operator", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	return db, service, admin, &now
}
func issueEnrollment(t *testing.T, service *auth.Service, admin auth.Account, email string) auth.InvitationDelivery {
	t.Helper()
	result, err := service.IssueInvitation(context.Background(), admin.AccountID, auth.InvitationRequest{Email: email, DurationDays: 30, ExpiresInHours: 24, Delivery: "copy"})
	if err != nil {
		t.Fatal(err)
	}
	return result
}
func inviteToken(value auth.InvitationDelivery) string {
	return strings.TrimPrefix(value.AcceptanceURL, "https://finalfm.example/#invite=")
}
func sessionRequest(cookie *http.Cookie) *http.Request {
	r := httptest.NewRequest("GET", "https://finalfm.example/v1/channels", nil)
	r.AddCookie(cookie)
	return r
}

func TestInvitationCreatesDurablePendingAccountAndActivationStartsGrant(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	first := issueEnrollment(t, service, admin, " Alice@Example.com ")
	if first.Account.Active || first.Account.Status != "pending" || first.Account.Email != "alice@example.com" || first.Account.BaseTier != plans.Free || first.Account.Access.EffectiveTier != plans.Free {
		t.Fatal("invitation did not provision a pending Free account", first.Account)
	}
	if _, _, err := service.SignIn(ctx, "alice@example.com", enrollmentPassword); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("pending account signed in", err)
	}
	*clock = clock.Add(time.Hour)
	second := issueEnrollment(t, service, admin, "alice@example.com")
	if first.Account.AccountID != second.Account.AccountID || !first.Account.CreatedAt.Equal(second.Account.CreatedAt) {
		t.Fatal("repeat invitation replaced the account")
	}
	if _, _, err := service.Accept(ctx, inviteToken(first), "alice", enrollmentPassword); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("superseded invitation remained valid", err)
	}
	session, cookie, err := service.Accept(ctx, inviteToken(second), "alice", enrollmentPassword)
	if err != nil {
		t.Fatal(err)
	}
	if session.Principal.AccountID != first.Account.AccountID || session.Principal.Role != "listener" || !cookie.Secure || !cookie.HttpOnly {
		t.Fatal("acceptance changed identity/role/cookie contract")
	}
	account, err := db.Account(ctx, session.Principal.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	access, err := db.AccountAccess(ctx, account.AccountID, *clock)
	if err != nil {
		t.Fatal(err)
	}
	if !account.Active || account.Status != "active" || account.ActivatedAt == nil || !account.ActivatedAt.Equal(*clock) || access.EffectiveTier != plans.Studio || !access.Grant.StartsAt.Equal(*clock) || !access.Grant.ExpiresAt.Equal(clock.Add(30*24*time.Hour)) {
		t.Fatal("grant did not start exactly at activation", account, access)
	}
	var hash, passwordHash string
	if err := db.db.QueryRowContext(ctx, "SELECT token_hash FROM account_invitations WHERE id=?", second.Invitation.ID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if err := db.db.QueryRowContext(ctx, "SELECT password_hash FROM accounts WHERE id=?", account.AccountID).Scan(&passwordHash); err != nil {
		t.Fatal(err)
	}
	if hash != auth.HashSecret(inviteToken(second)) || hash == inviteToken(second) || !strings.HasPrefix(passwordHash, "$argon2id$v=19$m=19456,t=2,p=1$") || strings.Contains(passwordHash, enrollmentPassword) {
		t.Fatal("secret storage lost hashing")
	}
	*clock = clock.Add(time.Hour)
	if _, _, err := service.Accept(ctx, inviteToken(second), "alice", enrollmentPassword); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("accepted invitation was reused", err)
	}
	expiry := access.Grant.ExpiresAt
	after, err := db.AccountAccess(ctx, account.AccountID, expiry)
	if err != nil || after.EffectiveTier != plans.Free || after.GrantActive {
		t.Fatal("expiry did not fall back to Free", after, err)
	}
	preserved, _ := db.Account(ctx, account.AccountID)
	if !preserved.Active || preserved.Principal != account.Principal || preserved.Revision != account.Revision {
		t.Fatal("expiry mutated account identity or role")
	}
}

func TestInvitationReissueRevocationAndSuspensionPreservePendingIdentity(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	invite := issueEnrollment(t, service, admin, "pending@example.com")
	*clock = invite.Invitation.ExpiresAt
	if _, _, err := service.Accept(ctx, inviteToken(invite), "pending", enrollmentPassword); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("deadline was inclusive", err)
	}
	replacement, err := service.Reissue(ctx, admin.AccountID, invite.Invitation.ID, auth.ReissueRequest{Revision: 1, Tier: plans.Creator, DurationDays: 7, ExpiresInHours: 2, Delivery: "copy"})
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Account.AccountID != invite.Account.AccountID || replacement.Invitation.ID != invite.Invitation.ID || replacement.Invitation.Revision != 2 || replacement.Invitation.Tier != plans.Creator || replacement.Invitation.DurationDays != 7 {
		t.Fatal("reissue lost account identity/configuration", replacement)
	}
	if _, err = service.Reissue(ctx, admin.AccountID, invite.Invitation.ID, auth.ReissueRequest{Revision: 1, Tier: plans.Studio, DurationDays: 7, ExpiresInHours: 2, Delivery: "copy"}); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("stale invitation revision overwrote current", err)
	}
	account, err := db.MutateAccount(ctx, admin.AccountID, invite.Account.AccountID, "suspend", replacement.Account.Revision, *clock)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Accept(ctx, inviteToken(replacement), "pending", enrollmentPassword); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("suspended pending account activated", err)
	}
	account, err = db.MutateAccount(ctx, admin.AccountID, account.AccountID, "resume", account.Revision, *clock)
	if err != nil || account.Active || account.Status != "pending" {
		t.Fatal("resuming pending account bypassed activation", account, err)
	}
	invitations, err := db.Invitations(ctx, *clock)
	if err != nil {
		t.Fatal(err)
	}
	replacement, err = service.Reissue(ctx, admin.AccountID, invite.Invitation.ID, auth.ReissueRequest{Revision: invitations[0].Revision, Tier: plans.Creator, DurationDays: 7, ExpiresInHours: 2, Delivery: "copy"})
	if err != nil {
		t.Fatal(err)
	}
	revoked, err := db.RevokeInvitation(ctx, admin.AccountID, invite.Invitation.ID, replacement.Invitation.Revision, *clock)
	if err != nil || revoked.Status != "revoked" {
		t.Fatal("invitation revoke failed", err)
	}
	if _, _, err := service.Accept(ctx, inviteToken(replacement), "pending", enrollmentPassword); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("revoked invitation activated", err)
	}
}

func TestConcurrentInvitationAcceptanceMintsOneActivationAndGrant(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	invite := issueEnrollment(t, service, admin, "concurrent@example.com")
	ctx := context.Background()
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := db.AcceptInvitation(ctx, auth.HashSecret(inviteToken(invite)), "one-activation", "fixture-hash", auth.HashSecret(string(rune('a'+i))), *clock, clock.Add(time.Hour))
			if err == nil {
				successes.Add(1)
			} else if !errors.Is(err, auth.ErrUnauthorized) {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("invitation created %d activations", successes.Load())
	}
	for _, table := range []string{"account_sessions", "account_grants", "account_grant_revisions"} {
		var count int
		if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM "+table+" WHERE account_id=?", invite.Account.AccountID).Scan(&count); err != nil || count != 1 {
			t.Fatalf("%s has %d records: %v", table, count, err)
		}
	}
}

func TestHandleConflictDoesNotConsumeInvitationOrCreateAccess(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	// Preserve an older case-sensitive index and a historical pair that could
	// already coexist. New accounts/activations still use the shared rule.
	if _, err := db.db.ExecContext(ctx, "DROP INDEX account_handle; CREATE UNIQUE INDEX account_handle ON accounts(handle)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, "INSERT INTO accounts(id,listener_id,handle,role,active,created_at) VALUES('old-a','old-a','History','listener',1,?),('old-b','old-b','history','listener',1,?)", clock.Format(sqlTimeLayout), clock.Format(sqlTimeLayout)); err != nil {
		t.Fatal(err)
	}
	if err := db.ensureAuthSchema(ctx); err != nil {
		t.Fatal("historical handle pair prevented additive startup", err)
	}
	if _, err := service.CreateAccount(ctx, "HISTORY", "listener", ""); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("legacy index allowed a new case variant", err)
	}
	invite := issueEnrollment(t, service, admin, "handle-conflict@example.com")
	if _, _, err := service.Accept(ctx, inviteToken(invite), "HiStOrY", enrollmentPassword); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("activation accepted an unavailable case-folded handle", err)
	}
	account, err := db.Account(ctx, invite.Account.AccountID)
	if err != nil || account.Active || account.Status != "pending" || account.Revision != invite.Account.Revision {
		t.Fatal("handle conflict partially activated account", account, err)
	}
	value, err := invitationRecord(ctx, db.db, invite.Invitation.ID, *clock)
	if err != nil || value.AcceptedAt != nil || value.Revision != invite.Invitation.Revision {
		t.Fatal("handle conflict consumed invitation", value, err)
	}
	grant, err := accountGrant(ctx, db.db, account.AccountID)
	if err != nil || grant != nil {
		t.Fatal("handle conflict published a grant", grant, err)
	}
	session, _, err := service.Accept(ctx, inviteToken(invite), "available-handle", enrollmentPassword)
	if err != nil || session.Principal.AccountID != account.AccountID {
		t.Fatal("conflicted invitation could not be retried", err)
	}
}

func TestExpiredAndConcurrentPasswordResetTokensActivateOnlyOnce(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	invite := issueEnrollment(t, service, admin, "reset-once@example.com")
	session, cookie, err := service.Accept(ctx, inviteToken(invite), "reset-once", enrollmentPassword)
	if err != nil {
		t.Fatal(err)
	}
	account, _ := db.Account(ctx, session.Principal.AccountID)
	first, err := service.IssueReset(ctx, admin.AccountID, account.AccountID, account.Revision, "copy")
	if err != nil {
		t.Fatal(err)
	}
	*clock = first.ExpiresAt
	token := strings.TrimPrefix(first.ResetURL, "https://finalfm.example/#reset=")
	if err := service.Reset(ctx, token, "a renewed fixture password phrase"); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("expired reset token remained valid", err)
	}
	if _, err := service.Resolve(sessionRequest(cookie)); err != nil {
		t.Fatal("expired reset changed a valid session", err)
	}
	account, _ = db.Account(ctx, account.AccountID)
	second, err := service.IssueReset(ctx, admin.AccountID, account.AccountID, account.Revision, "copy")
	if err != nil {
		t.Fatal(err)
	}
	token = strings.TrimPrefix(second.ResetURL, "https://finalfm.example/#reset=")
	newPassword := "a renewed fixture password phrase"
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := service.Reset(ctx, token, newPassword)
			if err == nil {
				successes.Add(1)
			} else if !errors.Is(err, auth.ErrUnauthorized) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal("reset token created multiple credential updates", successes.Load())
	}
	current, _, err := service.SignIn(ctx, account.Email, newPassword)
	if err != nil || current.Principal != session.Principal {
		t.Fatal("concurrent reset changed identity/role", err)
	}
	var resets int
	if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM account_actions WHERE account_id=? AND action='password_reset'", account.AccountID).Scan(&resets); err != nil || resets != 1 {
		t.Fatal("concurrent reset created duplicate actions", resets, err)
	}
}

type blockingAccountDelivery struct {
	started  chan auth.DeliveryMessage
	canceled chan struct{}
}

func (delivery blockingAccountDelivery) Send(ctx context.Context, message auth.DeliveryMessage) error {
	delivery.started <- message
	<-ctx.Done()
	delivery.canceled <- struct{}{}
	return ctx.Err()
}
func TestRecoveryDeliverySaturationAndShutdownAreBounded(t *testing.T) {
	_, service, admin, _ := enrollmentFixture(t)
	ctx := context.Background()
	invite := issueEnrollment(t, service, admin, "bounded@example.com")
	if _, _, err := service.Accept(ctx, inviteToken(invite), "bounded-recovery", enrollmentPassword); err != nil {
		t.Fatal(err)
	}
	delivery := blockingAccountDelivery{started: make(chan auth.DeliveryMessage, 2), canceled: make(chan struct{}, 2)}
	service.Delivery = delivery
	for range 2 {
		if err := service.Forgot(ctx, invite.Account.Email); err != nil {
			t.Fatal(err)
		}
		select {
		case <-delivery.started:
		case <-time.After(2 * time.Second):
			t.Fatal("recovery did not reach bounded delivery")
		}
	}
	if err := service.Forgot(ctx, "unknown@example.com"); !errors.Is(err, auth.ErrBusy) {
		t.Fatal("recovery capacity was not checked before account lookup", err)
	}
	closed := make(chan struct{})
	go func() { service.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not cancel and drain recovery work")
	}
	if len(delivery.canceled) != 2 {
		t.Fatal("Close returned before both recovery sends exited")
	}
	if err := service.Forgot(ctx, invite.Account.Email); !errors.Is(err, auth.ErrBusy) {
		t.Fatal("closed service admitted a new recovery send", err)
	}
}

func TestPasswordRecoveryInvalidatesOldCredentialsSessionsAndCodes(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	invite := issueEnrollment(t, service, admin, "recover@example.com")
	session, first, err := service.Accept(ctx, inviteToken(invite), "recover", enrollmentPassword)
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := service.SignIn(ctx, "RECOVER@example.com", enrollmentPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Resolve(sessionRequest(first)); err != nil {
		t.Fatal("new login revoked independent session", err)
	}
	credential, err := db.PasswordCredential(ctx, "recover@example.com")
	if err != nil {
		t.Fatal(err)
	}
	account, _ := db.Account(ctx, session.Principal.AccountID)
	reset, err := service.IssueReset(ctx, admin.AccountID, account.AccountID, account.Revision, "copy")
	if err != nil {
		t.Fatal(err)
	}
	oldCode, _, err := service.IssueCode(ctx, account.AccountID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimPrefix(reset.ResetURL, "https://finalfm.example/#reset=")
	newPassword := "a new careful fixture password"
	if err := service.Reset(ctx, token, newPassword); err != nil {
		t.Fatal(err)
	}
	if err := service.Reset(ctx, token, newPassword); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("reset token reused", err)
	}
	for _, cookie := range []*http.Cookie{first, second} {
		if _, err := service.Resolve(sessionRequest(cookie)); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("reset retained an old session", err)
		}
	}
	if _, _, err := service.Exchange(ctx, oldCode); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("reset retained an unused operator code", err)
	}
	if _, err := db.CreatePasswordSession(ctx, account.AccountID, credential.Version, auth.HashSecret("raced signin"), *clock, clock.Add(time.Hour)); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("stale password check minted a session after reset", err)
	}
	if _, _, err := service.SignIn(ctx, "recover@example.com", enrollmentPassword); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("old password signed in", err)
	}
	current, third, err := service.SignIn(ctx, "recover@example.com", newPassword)
	if err != nil || current.Principal != session.Principal {
		t.Fatal("reset changed the durable account", err)
	}
	_, fourth, err := service.SignIn(ctx, "recover@example.com", newPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Logout(sessionRequest(third)); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Resolve(sessionRequest(fourth)); err != nil {
		t.Fatal("logout revoked another browser session", err)
	}
	access, _ := db.AccountAccess(ctx, account.AccountID, *clock)
	if access.EffectiveTier != plans.Studio || !access.Grant.StartsAt.Equal(invite.Account.CreatedAt) {
		t.Fatal("reset changed product access", access)
	}
	if _, err := service.IssueReset(ctx, admin.AccountID, admin.AccountID, admin.Revision, "copy"); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("email-less legacy account received an unusable password flow", err)
	}
}

func TestGrantChangesAreOptimisticAuditedAndPreserveRole(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	invite := issueEnrollment(t, service, admin, "grant@example.com")
	session, _, err := service.Accept(ctx, inviteToken(invite), "grant-owner", enrollmentPassword)
	if err != nil {
		t.Fatal(err)
	}
	account, _ := db.Account(ctx, session.Principal.AccountID)
	grant, err := service.ChangeGrant(ctx, admin.AccountID, account.AccountID, "assign", 1, plans.Creator, 7)
	if err != nil {
		t.Fatal(err)
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := service.ChangeGrant(ctx, admin.AccountID, account.AccountID, "extend", grant.Revision, "", 3)
			if err == nil {
				successes.Add(1)
			} else if !errors.Is(err, auth.ErrConflict) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal("concurrent grant extension did not reject stale revisions", successes.Load())
	}
	current, _ := accountGrant(ctx, db.db, account.AccountID)
	if !current.ExpiresAt.Equal(clock.Add(10*24*time.Hour)) || current.Revision != 3 {
		t.Fatal("grant extension lost time/revision", current)
	}
	revoked, err := service.ChangeGrant(ctx, admin.AccountID, account.AccountID, "revoke", current.Revision, "", 0)
	if err != nil || revoked.RevokedAt == nil {
		t.Fatal("grant revoke failed", err)
	}
	access, _ := db.AccountAccess(ctx, account.AccountID, *clock)
	if access.EffectiveTier != plans.Free || access.GrantActive {
		t.Fatal("revoked grant kept access", access)
	}
	after, _ := db.Account(ctx, account.AccountID)
	if after.Principal != account.Principal || after.Revision != account.Revision {
		t.Fatal("grant change mutated role/account")
	}
	var history int
	if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM account_grant_revisions WHERE account_id=?", account.AccountID).Scan(&history); err != nil || history != 4 {
		t.Fatal("grant revisions were not preserved", history, err)
	}
	actions, err := db.AccountActions(ctx, account.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range actions {
		if action.Result != "success" || action.AccountID != account.AccountID || strings.HasPrefix(action.Action, "grant_") && action.ActorID != admin.AccountID {
			t.Fatal("admin audit lost actor/target/result", action)
		}
	}
}

func TestLegacyAccountMigrationPinsStudioWithoutChangingCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	legacy, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC).Format(sqlTimeLayout)
	_, err = legacy.Exec(`CREATE TABLE accounts(id TEXT PRIMARY KEY,listener_id TEXT UNIQUE NOT NULL,handle TEXT NOT NULL,role TEXT NOT NULL,active INTEGER NOT NULL,created_at TEXT NOT NULL,revoked_at TEXT);
CREATE TABLE account_login_codes(code_hash TEXT PRIMARY KEY,account_id TEXT NOT NULL,created_at TEXT NOT NULL,expires_at TEXT NOT NULL,consumed_at TEXT);
INSERT INTO accounts VALUES('legacy-account','legacy-listener','legacy-handle','admin',1,'` + at + `',NULL);
INSERT INTO account_login_codes VALUES('existing-code-hash','legacy-account','` + at + `','` + at + `',NULL);`)
	legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	account, err := db.Account(context.Background(), "legacy-account")
	if err != nil || account.BaseTier != plans.Studio || account.ListenerID != "legacy-listener" || account.Role != "admin" || account.ActivatedAt == nil {
		t.Fatal("legacy account migration changed capability/identity", account, err)
	}
	if err := db.ensureAuthSchema(context.Background()); err != nil {
		t.Fatal("schema migration was not idempotent", err)
	}
	var code string
	if err := db.db.QueryRow("SELECT code_hash FROM account_login_codes WHERE account_id='legacy-account'").Scan(&code); err != nil || code != "existing-code-hash" {
		t.Fatal("migration rewrote old code identity", err)
	}
}
