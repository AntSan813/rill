package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
)

func accessRequestCandidate(id, email string, now time.Time) auth.AccessRequest {
	return auth.AccessRequest{ID: id, Email: email, Status: "pending", FirstRequestedAt: now, LastRequestedAt: now}
}
func recordAccessRequest(t *testing.T, db *Store, id, email string, now time.Time) auth.AccessRequestSubmission {
	t.Helper()
	result, err := db.RecordAccessRequest(context.Background(), accessRequestCandidate(id, email, now))
	if err != nil {
		t.Fatal(err)
	}
	return result
}
func accessInvitationCandidate(email, id string, now time.Time) (auth.Account, auth.Invitation) {
	account := auth.Account{Principal: auth.Principal{AccountID: "account-" + id, ListenerID: "listener-" + id, Handle: "pending-" + id, Role: "listener"}, Email: email, CreatedAt: now, Status: "pending", BaseTier: plans.Free, Revision: 1}
	invitation := auth.Invitation{ID: "invitation-" + id, Email: email, Tier: plans.Studio, DurationDays: 30, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	return account, invitation
}

func TestAccessRequestDeduplicatesPendingAndCapturesCurrentAdminMailboxes(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	for _, fixture := range []struct {
		id, email, role string
		active          bool
	}{
		{admin.AccountID, " Admin@Example.com ", "admin", true},
		{"duplicate-admin", "admin@example.com", "admin", true},
		{"no-email", "", "admin", true}, {"invalid-email", "invalid", "admin", true},
		{"suspended-admin", "suspended@example.com", "admin", false},
		{"listener-mail", "listener@example.com", "listener", true},
	} {
		if fixture.id == admin.AccountID {
			if _, err := db.db.Exec("UPDATE accounts SET email=? WHERE id=?", fixture.email, fixture.id); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := db.CreateAccount(ctx, auth.Account{Principal: auth.Principal{AccountID: fixture.id, ListenerID: fixture.id, Handle: fixture.id, Role: fixture.role}, Email: fixture.email, Active: fixture.active, CreatedAt: *clock}); err != nil {
				t.Fatal(err)
			}
		}
	}
	first := recordAccessRequest(t, db, "first", "new@example.com", *clock)
	if !first.New || first.Kind != "pending" || !reflect.DeepEqual(first.Administrators, []string{"admin@example.com"}) {
		t.Fatal("new request/administrator snapshot incorrect", first)
	}
	later := clock.Add(time.Minute)
	second := recordAccessRequest(t, db, "unused-repeat-id", "new@example.com", later)
	if second.New || second.Kind != "pending" || len(second.Administrators) != 0 || second.Request.ID != "first" || !second.Request.FirstRequestedAt.Equal(*clock) || !second.Request.LastRequestedAt.Equal(later) {
		t.Fatal("repeat lost stable request identity or notified admins", second)
	}
	recordAccessRequest(t, db, "other", "other@example.com", *clock)
	all, err := db.AccessRequests(ctx)
	if err != nil || all.Total != 2 || len(all.Requests) != 2 || all.Requests[0].ID != "first" || all.Requests[1].ID != "other" {
		t.Fatal("pending order incorrect", all, err)
	}
	if _, err = db.AccessRequest(ctx, "missing"); !errors.Is(err, auth.ErrAccountNotFound) {
		t.Fatal("unknown request did not return not found", err)
	}
}

func TestAccessRequestExistingInvitationAndActiveOrSuspendedAccountsAreNonMutating(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	issueEnrollment(t, service, admin, "invited@example.com")
	result := recordAccessRequest(t, db, "unused", "invited@example.com", *clock)
	if result.Kind != "invited" || result.New || len(result.Administrators) != 0 {
		t.Fatal("open invitation was not recognized", result)
	}
	for _, state := range []struct {
		id, status, kind string
		active           bool
	}{{"suspended", "suspended", "inactive", false}, {"active", "active", "account", true}} {
		email := state.id + "@example.com"
		if err := db.CreateAccount(ctx, auth.Account{Principal: auth.Principal{AccountID: state.id, ListenerID: state.id, Handle: state.id, Role: "listener"}, Email: email, Status: state.status, Active: state.active, CreatedAt: *clock}); err != nil {
			t.Fatal(err)
		}
		result = recordAccessRequest(t, db, "unused-"+state.id, email, *clock)
		if result.Kind != state.kind || result.New || result.Request.ID != "" || len(result.Administrators) != 0 {
			t.Fatal("account request changed state", state, result)
		}
	}
	all, err := db.AccessRequests(ctx)
	if err != nil || all.Total != 0 || len(all.Requests) != 0 {
		t.Fatal("existing account/invitation created request", all, err)
	}
}

func TestAccessRequestPendingAccountWithoutOpenInvitationCanRequestAndBeInvitedAgain(t *testing.T) {
	for _, state := range []string{"no_invitation", "expired", "revoked"} {
		t.Run(state, func(t *testing.T) {
			db, _, admin, clock := enrollmentFixture(t)
			ctx := context.Background()
			if _, err := db.db.Exec("UPDATE accounts SET email='admin@example.com' WHERE id=?", admin.AccountID); err != nil {
				t.Fatal(err)
			}
			email := state + "@example.com"
			candidate, invitation := accessInvitationCandidate(email, "original", *clock)
			var original auth.Account
			if state == "no_invitation" {
				if err := db.CreateAccount(ctx, candidate); err != nil {
					t.Fatal(err)
				}
				var err error
				original, err = db.Account(ctx, candidate.AccountID)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				first := recordAccessRequest(t, db, "original-request", email, *clock).Request
				var issued auth.Invitation
				var err error
				original, issued, err = db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, first.ID, candidate, invitation, "original-hash")
				if err != nil {
					t.Fatal(err)
				}
				if state == "expired" {
					*clock = issued.ExpiresAt
				} else {
					*clock = clock.Add(time.Minute)
					if _, err = db.RevokeInvitation(ctx, admin.AccountID, issued.ID, issued.Revision, *clock); err != nil {
						t.Fatal(err)
					}
				}
			}
			result := recordAccessRequest(t, db, "renewed-request", email, *clock)
			if result.Kind != "pending" || !result.New || result.Request.ID != "renewed-request" || result.Request.Status != "pending" || !reflect.DeepEqual(result.Administrators, []string{"admin@example.com"}) {
				t.Fatal("pending account without usable invitation could not request access", result)
			}
			repeat := recordAccessRequest(t, db, "repeat", email, clock.Add(time.Minute))
			if repeat.Kind != "pending" || repeat.New || repeat.Request.ID != result.Request.ID || len(repeat.Administrators) != 0 {
				t.Fatal("repeated pending account request created another notice or row", repeat)
			}
			unchanged, err := db.Account(ctx, original.AccountID)
			if err != nil || unchanged.Active || unchanged.Status != "pending" || unchanged.Revision != original.Revision {
				t.Fatal("request changed pending account", unchanged, err)
			}
			if state != "no_invitation" {
				first, err := db.AccessRequest(ctx, "original-request")
				if err != nil || first.Status != "invited" || first.InvitationID != invitation.ID {
					t.Fatal("request changed previous invitation decision", first, err)
				}
			}
			replacement, next := accessInvitationCandidate(email, "replacement", clock.Add(2*time.Minute))
			account, issued, err := db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, result.Request.ID, replacement, next, "replacement-hash")
			if err != nil || account.AccountID != original.AccountID || account.ListenerID != original.ListenerID || !account.CreatedAt.Equal(original.CreatedAt) || account.Active || account.Status != "pending" || issued.AccountID != original.AccountID {
				t.Fatal("renewed invitation did not reuse pending account", account, issued, err)
			}
			var count int
			if err = db.db.QueryRow("SELECT count(*) FROM accounts WHERE email=?", email).Scan(&count); err != nil || count != 1 {
				t.Fatal("renewed invitation duplicated account", count, err)
			}
			final, err := db.AccessRequest(ctx, result.Request.ID)
			if err != nil || final.Status != "invited" || final.InvitationID != issued.ID {
				t.Fatal("renewed request was not linked to invitation", final, err)
			}
		})
	}
}

func TestAccessRequestConcurrentSubmissionAndDecisionsAreAtomic(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	var created atomic.Int32
	for i := range 12 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			result, err := db.RecordAccessRequest(ctx, accessRequestCandidate(fmt.Sprint("request-", i), "concurrent@example.com", *clock))
			if err != nil {
				t.Error(err)
				return
			}
			if result.New {
				created.Add(1)
			}
		}(i)
	}
	wg.Wait()
	all, err := db.AccessRequests(ctx)
	if err != nil || all.Total != 1 || len(all.Requests) != 1 || created.Load() != 1 {
		t.Fatal("parallel submissions were not one pending request", all, created.Load(), err)
	}
	request := all.Requests[0]
	var decided atomic.Int32
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				candidate, invitation := accessInvitationCandidate(request.Email, fmt.Sprint(i), *clock)
				_, _, err = db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, request.ID, candidate, invitation, fmt.Sprint("hash-", i))
			} else {
				_, err = db.DismissAccessRequest(ctx, admin.AccountID, request.ID, *clock)
			}
			if err == nil {
				decided.Add(1)
			} else if !errors.Is(err, auth.ErrConflict) {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	final, err := db.AccessRequest(ctx, request.ID)
	if err != nil || decided.Load() != 1 || final.Status == "pending" || final.DecidedBy != admin.AccountID || final.DecidedAt == nil {
		t.Fatal("parallel decisions were not terminal once", final, decided.Load(), err)
	}
	var invites int
	if err = db.db.QueryRow("SELECT count(*) FROM account_invitations").Scan(&invites); err != nil {
		t.Fatal(err)
	}
	want := 0
	if final.Status == "invited" {
		want = 1
	}
	if invites != want {
		t.Fatal("decision created orphan/duplicate invitation", invites, final)
	}
}

func TestAccessRequestDecisionRechecksAdminAndRollsBackProvisionFailures(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	listener, err := service.CreateAccount(ctx, "listener", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	request := recordAccessRequest(t, db, "review", "review@example.com", *clock).Request
	candidate, invitation := accessInvitationCandidate(request.Email, "review", *clock)
	for _, actor := range []string{"missing", listener.AccountID} {
		if _, _, err = db.ProvisionAccessRequestInvitation(ctx, actor, request.ID, candidate, invitation, "hash"); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("non-admin provision succeeded", err)
		}
		if _, err = db.DismissAccessRequest(ctx, actor, request.ID, *clock); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("non-admin dismissal succeeded", err)
		}
	}
	if _, err = db.db.Exec("UPDATE accounts SET active=0 WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, request.ID, candidate, invitation, "hash"); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("stale admin provision succeeded", err)
	}
	if _, err = db.DismissAccessRequest(ctx, admin.AccountID, request.ID, *clock); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("stale admin dismissal succeeded", err)
	}
	if _, err = db.db.Exec("UPDATE accounts SET active=1 WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	wrong := candidate
	wrong.Email = "wrong@example.com"
	if _, _, err = db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, request.ID, wrong, invitation, "hash"); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("request email mismatch accepted", err)
	}
	// Force a failure after account creation: this handle exists already.
	candidate.Handle = listener.Handle
	if _, _, err = db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, request.ID, candidate, invitation, "hash"); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("duplicate handle provision accepted", err)
	}
	candidate.Handle = "pending-review"
	// A duplicate token fails after inserting the candidate account; all effects must roll back.
	existing := issueEnrollment(t, service, admin, "elsewhere@example.com")
	if _, _, err = db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, request.ID, candidate, invitation, auth.HashSecret(inviteToken(existing))); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("duplicate token was accepted", err)
	}
	unchanged, err := db.AccessRequest(ctx, request.ID)
	if err != nil || unchanged.Status != "pending" || unchanged.DecidedAt != nil {
		t.Fatal("failed provision decided request", unchanged, err)
	}
	if _, err = db.Account(ctx, candidate.AccountID); !errors.Is(err, auth.ErrAccountNotFound) {
		t.Fatal("failed provision leaked account", err)
	}
	account, issued, err := db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, request.ID, candidate, invitation, "unique-hash")
	if err != nil || account.Email != request.Email || account.Active || account.Status != "pending" || issued.AccountID != account.AccountID {
		t.Fatal("request provision failed", account, issued, err)
	}
	final, err := db.AccessRequest(ctx, request.ID)
	if err != nil || final.Status != "invited" || final.InvitationID != issued.ID || final.DecidedAt == nil || !final.DecidedAt.Equal(*clock) || final.DecidedBy != admin.AccountID {
		t.Fatal("invitation link/decision metadata missing", final, err)
	}
	if _, _, err = db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, request.ID, candidate, invitation, "again"); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("terminal provision was repeated", err)
	}
	if _, err = db.DismissAccessRequest(ctx, admin.AccountID, request.ID, *clock); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("invited request was dismissed", err)
	}
	all, err := db.AccessRequests(ctx)
	if err != nil || all.Total != 0 || len(all.Requests) != 0 {
		t.Fatal("decided request stayed pending", all, err)
	}
}

func TestAccessRequestInvitationReusesPendingIdentityAndRevokesPriorInvitation(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	request := recordAccessRequest(t, db, "awaiting", "awaiting@example.com", *clock).Request
	// A normal administrator invitation can arrive between request and review.
	previous := issueEnrollment(t, service, admin, request.Email)
	candidate, invitation := accessInvitationCandidate(request.Email, "replacement", clock.Add(time.Minute))
	account, issued, err := db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, request.ID, candidate, invitation, "replacement-hash")
	if err != nil || account.AccountID != previous.Account.AccountID || issued.AccountID != account.AccountID || account.Revision != previous.Account.Revision+1 {
		t.Fatal("review replaced pending identity", account, issued, err)
	}
	prior, err := invitationRecord(ctx, db.db, previous.Invitation.ID, *clock)
	if err != nil || prior.RevokedAt == nil {
		t.Fatal("prior invitation remained usable", prior, err)
	}
	var count int
	if err = db.db.QueryRow("SELECT count(*) FROM accounts WHERE email=?", request.Email).Scan(&count); err != nil || count != 1 {
		t.Fatal("review duplicated pending account", count, err)
	}
}

func TestAccessRequestDismissalAllowsLaterNewRequestAndRejectsStaleActions(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	first := recordAccessRequest(t, db, "dismissed", "retry@example.com", *clock).Request
	dismissed, err := db.DismissAccessRequest(ctx, admin.AccountID, first.ID, *clock)
	if err != nil || dismissed.Status != "dismissed" || dismissed.DecidedBy != admin.AccountID || dismissed.DecidedAt == nil {
		t.Fatal("dismiss failed", dismissed, err)
	}
	if _, err = db.DismissAccessRequest(ctx, admin.AccountID, first.ID, *clock); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("repeated dismissal succeeded", err)
	}
	candidate, invitation := accessInvitationCandidate(first.Email, "stale", *clock)
	if _, _, err = db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, first.ID, candidate, invitation, "stale"); !errors.Is(err, auth.ErrConflict) {
		t.Fatal("dismissed request was invited", err)
	}
	again := recordAccessRequest(t, db, "new-pending", first.Email, clock.Add(time.Hour))
	if !again.New || again.Request.ID == first.ID || again.Request.Status != "pending" {
		t.Fatal("dismissed address could not request again", again)
	}
}

func TestAccessRequestsListReturnsNewest100AndTotalPending(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	empty, err := db.AccessRequests(ctx)
	if err != nil || empty.Requests == nil || len(empty.Requests) != 0 || empty.Total != 0 {
		t.Fatal("empty pending list was not an empty array and zero count", empty, err)
	}
	for i := range 105 {
		recordAccessRequest(t, db, fmt.Sprintf("request-%03d", i), fmt.Sprintf("list-%03d@example.com", i), clock.Add(time.Duration(i)*time.Minute))
	}
	for i := range 2 {
		if _, err = db.DismissAccessRequest(ctx, admin.AccountID, fmt.Sprintf("request-%03d", i), *clock); err != nil {
			t.Fatal(err)
		}
	}
	list, err := db.AccessRequests(ctx)
	if err != nil || list.Total != 103 || len(list.Requests) != 100 {
		t.Fatal("pending list did not retain full count and newest-100 bound", len(list.Requests), list.Total, err)
	}
	for i, request := range list.Requests {
		if request.ID != fmt.Sprintf("request-%03d", 104-i) || request.Status != "pending" {
			t.Fatal("pending list was not ordered newest first", i, request)
		}
	}
}

func TestAccessRequestDailySubmissionCapPersistsDecisionsAndRestartAndExpires(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "admission.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	admin := auth.Account{Principal: auth.Principal{AccountID: "admin", ListenerID: "admin", Handle: "admin", Role: "admin"}, Active: true, Email: "admin@example.com", CreatedAt: now}
	if err = db.CreateAccount(ctx, admin); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		result := recordAccessRequest(t, db, fmt.Sprintf("request-%03d", i), fmt.Sprintf("cap-%03d@example.com", i), now)
		if !result.New || result.Kind != "pending" {
			t.Fatal("admission stopped before 200 new pending rows", i, result)
		}
	}
	for i := range 50 {
		if _, err = db.DismissAccessRequest(ctx, admin.AccountID, fmt.Sprintf("request-%03d", i), now); err != nil {
			t.Fatal(err)
		}
	}
	candidate, invitation := accessInvitationCandidate("cap-050@example.com", "decision", now)
	if _, _, err = db.ProvisionAccessRequestInvitation(ctx, admin.AccountID, "request-050", candidate, invitation, "decision-hash"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	limited := recordAccessRequest(t, db, "overflow", "overflow@example.com", now.Add(12*time.Hour))
	if limited.Kind != "limited" || limited.New || limited.Request.ID != "" || len(limited.Administrators) != 0 {
		t.Fatal("decisions or restart reset rolling new-request allowance", limited)
	}
	if _, err = db.AccessRequest(ctx, "overflow"); !errors.Is(err, auth.ErrAccountNotFound) {
		t.Fatal("capped admission stored a request", err)
	}
	repeated := recordAccessRequest(t, db, "unused", "cap-199@example.com", now.Add(23*time.Hour))
	if repeated.Kind != "limited" || repeated.Request.ID != "" || repeated.ReceiptAllowed || repeated.NoticeAllowed {
		t.Fatal("daily cap admitted a repeated pending request")
	}
	unchanged, err := db.AccessRequest(ctx, "request-199")
	if err != nil || !unchanged.LastRequestedAt.Equal(now) {
		t.Fatal("over-cap repeat changed its stored request", err)
	}
	if result := recordAccessRequest(t, db, "still-overflow", "overflow@example.com", now.Add(24*time.Hour-time.Nanosecond)); result.Kind != "limited" || result.New {
		t.Fatal("rolling allowance released before 24 hours", result)
	}
	allowed := recordAccessRequest(t, db, "next-window", "overflow@example.com", now.Add(24*time.Hour))
	if allowed.Kind != "pending" || !allowed.New || allowed.Request.ID != "next-window" || !reflect.DeepEqual(allowed.Administrators, []string{"admin@example.com"}) {
		t.Fatal("exact rolling deadline did not release new-request allowance", allowed)
	}
	var rows int
	if err = db.db.QueryRow("SELECT count(*) FROM access_requests").Scan(&rows); err != nil || rows != 201 {
		t.Fatal("rolling allowance removed retained request or decision history", rows, err)
	}
}

func TestAccessRequestDailySubmissionCapSerializesConcurrentSubmissions(t *testing.T) {
	db, _, _, clock := enrollmentFixture(t)
	ctx := context.Background()
	for i := range 199 {
		recordAccessRequest(t, db, fmt.Sprintf("seed-%03d", i), fmt.Sprintf("seed-%03d@example.com", i), *clock)
	}
	var wg sync.WaitGroup
	var admitted, limited atomic.Int32
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			result, err := db.RecordAccessRequest(ctx, accessRequestCandidate(fmt.Sprintf("parallel-%02d", i), fmt.Sprintf("parallel-%02d@example.com", i), *clock))
			if err != nil {
				t.Error(err)
				return
			}
			if result.New && result.Kind == "pending" {
				admitted.Add(1)
			} else if !result.New && result.Kind == "limited" && result.Request.ID == "" && len(result.Administrators) == 0 {
				limited.Add(1)
			} else {
				t.Error("unexpected concurrent admission", result)
			}
		}(i)
	}
	wg.Wait()
	list, err := db.AccessRequests(ctx)
	if err != nil || admitted.Load() != 1 || limited.Load() != 15 || list.Total != 200 {
		t.Fatal("concurrent submissions exceeded final new-request slot", admitted.Load(), limited.Load(), list.Total, err)
	}
}

func TestAccessRequestSubmissionLedgerPersistsAndExpires(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	for i := range auth.AccessSubmissionHourly + 1 {
		result := recordAccessRequest(t, db, fmt.Sprint("seed-", i), fmt.Sprintf("seed-%d@example.test", i), now)
		if !result.New || result.ReceiptAllowed != (i < auth.AccessSubmissionHourly) || result.NoticeAllowed != (i < auth.AccessNoticeHourly) {
			t.Fatal("ledger allowances did not include exactly the first hourly submissions", i)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if result := recordAccessRequest(t, db, "after-restart", "after-restart@example.test", now.Add(30*time.Minute)); result.ReceiptAllowed || result.NoticeAllowed {
		t.Fatal("restart reset hourly submission allowances")
	}
	if result := recordAccessRequest(t, db, "hour-boundary", "hour-boundary@example.test", now.Add(time.Hour)); !result.ReceiptAllowed || !result.NoticeAllowed {
		t.Fatal("exact rolling-hour boundary did not release allowances")
	}
	if result := recordAccessRequest(t, db, "day-boundary", "day-boundary@example.test", now.Add(24*time.Hour)); !result.New {
		t.Fatal("exact rolling-day boundary did not release storage")
	}
	var count, hashes, expired int
	if err = db.db.QueryRow("SELECT count(*),count(NULLIF(address_hash,'')),count(CASE WHEN attempted_at<=? THEN 1 END) FROM access_request_deliveries WHERE category='submission'", now.Format(sqlTimeLayout)).Scan(&count, &hashes, &expired); err != nil || count != 3 || hashes != 3 || expired != 0 {
		t.Fatal("ledger did not prune expired rows or retain hashes", count, hashes, expired, err)
	}
	var requests int
	if err = db.db.QueryRow("SELECT count(*) FROM access_requests").Scan(&requests); err != nil || requests != 104 {
		t.Fatal("ledger pruning removed request history", requests, err)
	}
}

func TestAccessRequestRecipientCooldownPersistsAndKeepsAdministratorMailSeparate(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "mail.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	request := recordAccessRequest(t, db, "mail", "mail@example.test", now).Request
	reserve := func(category, hash string, at time.Time) int64 {
		t.Helper()
		id, err := db.ReserveAccessRequestMail(ctx, category, hash, at)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := reserve("receipt", "hash-a", now)
	if first == 0 || reserve("receipt", "hash-a", now.Add(time.Minute)) != 0 || reserve("receipt", "hash-b", now) == 0 {
		t.Fatal("recipient cooldown affected another address")
	}
	if reserve("admin_notice", "hash-a", now) == 0 {
		t.Fatal("recipient cooldown suppressed administrator mail")
	}
	if err = db.AccessRequestMailSent(ctx, first, request.ID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	saved, err := db.AccessRequest(ctx, request.ID)
	if err != nil || saved.ReceiptSentAt == nil || !saved.ReceiptSentAt.Equal(now.Add(time.Minute)) {
		t.Fatal("receipt success not persisted", err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if reserve("receipt", "hash-a", now.Add(2*time.Hour)) != 0 || reserve("receipt", "hash-b", now.Add(2*time.Hour)) != 0 {
		t.Fatal("restart forgot failed or successful recipient attempts")
	}
	if reserve("admin_notice", "admin-only", now.Add(2*time.Hour)) == 0 || reserve("receipt", "admin-only", now.Add(3*time.Hour)) == 0 {
		t.Fatal("admin notice suppressed a separate receipt")
	}
	if reserve("receipt", "hash-a", now.Add(24*time.Hour)) != 0 || reserve("receipt", "hash-b", now.Add(24*time.Hour)) == 0 {
		t.Fatal("recipient boundary ignored the later successful-send timestamp")
	}
	if reserve("receipt", "hash-a", now.Add(24*time.Hour+time.Minute)) == 0 {
		t.Fatal("exact deadline after successful send did not release recipient")
	}
	var retained int
	if err = db.db.QueryRow("SELECT count(*) FROM access_request_deliveries WHERE category<>'submission' AND attempted_at<=?", now.Format(sqlTimeLayout)).Scan(&retained); err != nil || retained != 0 {
		t.Fatal("expired recipient reservations not pruned", retained, err)
	}
}

func TestAccessRequestHourlyLedgerAndRecipientReservationsAreAtomicUnderConcurrency(t *testing.T) {
	db, _, _, clock := enrollmentFixture(t)
	ctx := context.Background()
	for i := range auth.AccessSubmissionHourly - 3 {
		recordAccessRequest(t, db, fmt.Sprint("seed-", i), fmt.Sprintf("seed-%d@example.test", i), *clock)
	}
	var wg sync.WaitGroup
	var reserved atomic.Int32
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			result, err := db.RecordAccessRequest(ctx, accessRequestCandidate(fmt.Sprint("parallel-", i), fmt.Sprintf("parallel-%d@example.test", i), *clock))
			if err != nil {
				t.Error(err)
			} else if result.ReceiptAllowed {
				reserved.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if reserved.Load() != 3 {
		t.Fatal("concurrent submissions exceeded the hourly cap", reserved.Load())
	}
	var count, hashes int
	if err := db.db.QueryRow("SELECT count(*),count(NULLIF(address_hash,'')) FROM access_request_deliveries WHERE category='submission'").Scan(&count, &hashes); err != nil || count != 113 || hashes != 113 {
		t.Fatal("over-cap submissions were not recorded with hashes", count, hashes, err)
	}
	reserved.Store(0)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := db.ReserveAccessRequestMail(ctx, "receipt", "same-recipient", *clock)
			if err != nil {
				t.Error(err)
			} else if id != 0 {
				reserved.Add(1)
			}
		}()
	}
	wg.Wait()
	if reserved.Load() != 1 {
		t.Fatal("concurrent receipts exceeded recipient cooldown", reserved.Load())
	}
}

func TestAccessRequestDailyGatePrecedesTargetLookups(t *testing.T) {
	db, _, _, clock := enrollmentFixture(t)
	for i := range auth.AccessSubmissionDaily {
		recordAccessRequest(t, db, fmt.Sprint("repeat-", i), "repeated@example.test", *clock)
	}
	// Even the same pending address consumes every submission allowance. An
	// unavailable target-lookup table must be irrelevant past the daily gate.
	if _, err := db.db.Exec("DROP TABLE account_invitations"); err != nil {
		t.Fatal(err)
	}
	result, err := db.RecordAccessRequest(context.Background(), accessRequestCandidate("overflow", "repeated@example.test", clock.Add(time.Minute)))
	if err != nil || result.Kind != "limited" || result.ReceiptAllowed || result.NoticeAllowed {
		t.Fatal("over-cap submission read target state or admitted work", err)
	}
	var count int
	if err := db.db.QueryRow("SELECT count(*) FROM access_request_deliveries WHERE category='submission'").Scan(&count); err != nil || count != auth.AccessSubmissionDaily+1 {
		t.Fatal("over-cap repeat was not durably recorded", count, err)
	}
}

func TestAccessRequestOnlySubmissionsChangeAndPruneLedger(t *testing.T) {
	db, _, _, clock := enrollmentFixture(t)
	recordAccessRequest(t, db, "old", "old@example.test", *clock)
	next := clock.Add(24 * time.Hour)
	id, err := db.ReserveAccessRequestMail(context.Background(), "receipt", "recipient-hash", next)
	if err != nil || id == 0 {
		t.Fatal("could not reserve fixture mail", err)
	}
	if err := db.AccessRequestMailSent(context.Background(), id, "old", next); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.db.QueryRow("SELECT count(*) FROM access_request_deliveries WHERE category='submission'").Scan(&count); err != nil || count != 1 {
		t.Fatal("address-dependent delivery changed the ledger", count, err)
	}
	recordAccessRequest(t, db, "new", "new@example.test", next)
	var hash, at string
	var sent sql.NullString
	if err := db.db.QueryRow("SELECT address_hash,attempted_at,sent_at FROM access_request_deliveries WHERE category='submission'").Scan(&hash, &at, &sent); err != nil || hash != auth.HashSecret("new@example.test") || at != next.Format(sqlTimeLayout) || sent.Valid {
		t.Fatal("submission did not prune and replace expired timestamp/hash ledger data", err)
	}
	if err := db.db.QueryRow("SELECT count(*) FROM access_request_deliveries WHERE category='submission'").Scan(&count); err != nil || count != 1 {
		t.Fatal("submission retained expired ledger rows", count, err)
	}
}

// Capture every existing schema object and every table's complete ordered rows,
// matching promotion's additive-schema contract, rather than checking selected counts.
func accessRequestDatabaseSnapshot(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	result := map[string]string{}
	rows, err := db.Query("SELECT type,name,sql FROM sqlite_master ORDER BY type,name")
	if err != nil {
		t.Fatal(err)
	}
	tables := []string{}
	for rows.Next() {
		var kind, name string
		var definition sql.NullString
		if err = rows.Scan(&kind, &name, &definition); err != nil {
			t.Fatal(err)
		}
		result["schema:"+kind+":"+name] = definition.String
		if kind == "table" {
			tables = append(tables, name)
		}
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	for _, table := range tables {
		quoted := `"` + strings.ReplaceAll(table, `"`, `""`) + `"`
		rows, err = db.Query("SELECT * FROM " + quoted)
		if err != nil {
			t.Fatal(err)
		}
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		data := []string{}
		for rows.Next() {
			values, targets := make([]any, len(columns)), make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			if err = rows.Scan(targets...); err != nil {
				t.Fatal(err)
			}
			encoded, e := json.Marshal(values)
			if e != nil {
				t.Fatal(e)
			}
			data = append(data, string(encoded))
		}
		if err = rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		sort.Strings(data)
		result["rows:"+table] = strings.Join(data, "\n")
	}
	return result
}

func TestAccessRequestSchemaPreservesEveryExistingDefinitionAndRowAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "upgrade.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the immediate pre-feature schema without touching any older table.
	if _, err = db.db.Exec("DROP TABLE access_request_deliveries; DROP TABLE access_requests"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	candidate, invitation := accessInvitationCandidate("legacy@example.com", "legacy", now)
	if err = db.CreateAccount(ctx, auth.Account{Principal: auth.Principal{AccountID: "admin", ListenerID: "admin", Handle: "admin", Role: "admin"}, Active: true, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.ProvisionInvitation(ctx, "admin", candidate, invitation, "legacy-hash"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec("INSERT INTO account_sessions(session_hash,account_id,created_at,expires_at) VALUES('existing-session','admin',?,?)", now.Format(sqlTimeLayout), now.Add(time.Hour).Format(sqlTimeLayout)); err != nil {
		t.Fatal(err)
	}
	before := accessRequestDatabaseSnapshot(t, db.db)
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	approved := map[string]bool{"schema:table:access_requests": true, "schema:table:access_request_deliveries": true, "schema:index:sqlite_autoindex_access_requests_1": true, "schema:index:access_requests_pending_email": true, "schema:index:access_requests_pending_order": true, "schema:index:access_request_delivery_category_time": true, "schema:index:access_request_delivery_address_time": true, "rows:access_requests": true, "rows:access_request_deliveries": true}
	for range 2 {
		db, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		after := accessRequestDatabaseSnapshot(t, db.db)
		for key, value := range before {
			if got, ok := after[key]; !ok || got != value {
				t.Fatalf("startup changed %s: before %q after %q", key, value, got)
			}
		}
		for key, value := range after {
			if _, old := before[key]; old {
				continue
			}
			if !approved[key] {
				t.Fatalf("unapproved schema addition %s", key)
			}
			if strings.HasPrefix(key, "rows:") && value != "" {
				t.Fatalf("new table was populated at startup: %s", key)
			}
		}
		for key := range approved {
			if _, ok := after[key]; !ok {
				t.Fatal("missing schema addition", key)
			}
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("preserved all %d existing schema objects and table snapshots across migration and reopen", len(before))
}
