package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
)

func TestSystemSettingsPersistSeparateSeedsAndAtomicAdministratorRevisions(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	seed := json.RawMessage(`{"text":{"provider":"fixture","model":"initial"},"speech":{"provider":"fixture","model":"initial"}}`)
	if err := db.SeedSystemSettings(ctx, ProductionModelsSetting, seed, *clock); err != nil {
		t.Fatal(err)
	}
	if err := db.SeedSystemSettings(ctx, ProductionModelsSetting, json.RawMessage(`{"changed":true}`), clock.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	initial, err := db.SystemSetting(ctx, ProductionModelsSetting)
	if err != nil || initial.Revision != 1 || string(initial.Data) != string(seed) || !initial.UpdatedAt.Equal(*clock) {
		t.Fatal("startup replaced a persisted seed", initial, err)
	}
	before, err := db.AdvertisingSettings(ctx)
	if err != nil || before.Revision != 1 || before.Enabled || before.Basis != advertising.Unconfigured || before.UpdatedAt.IsZero() {
		t.Fatal("ads acquired an implicit commercial default", before, err)
	}
	listener, err := service.CreateAccount(ctx, "ordinary-settings-listener", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	change := json.RawMessage(`{"text":{"provider":"fixture","model":"changed"},"speech":{"provider":"fixture","model":"initial"}}`)
	for _, actor := range []string{"", listener.AccountID} {
		if _, err := db.SaveSystemSettings(ctx, ProductionModelsSetting, 1, change, actor, false, *clock); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("unprivileged account changed a system policy", actor, err)
		}
	}
	if _, err := db.SaveSystemSettings(ctx, ProductionModelsSetting, 1, change, listener.AccountID, true, *clock); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("local flag exempted supplied invited identity", err)
	}
	if _, err := db.SaveSystemSettings(ctx, "arbitrary_plan_editor", 1, change, admin.AccountID, false, *clock); !errors.Is(err, auth.ErrInvalidInput) {
		t.Fatal("settings primitive created arbitrary policies", err)
	}
	var wg sync.WaitGroup
	errorsSeen := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.SaveSystemSettings(ctx, ProductionModelsSetting, 1, change, admin.AccountID, false, clock.Add(time.Minute))
			errorsSeen <- err
		}()
	}
	wg.Wait()
	close(errorsSeen)
	success, conflict := 0, 0
	for err := range errorsSeen {
		switch {
		case err == nil:
			success++
		case errors.Is(err, ErrConflict):
			conflict++
		default:
			t.Fatal("unexpected concurrent save", err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal("two devices overwrote one revision", success, conflict)
	}
	current, err := db.SaveSystemSettings(ctx, ProductionModelsSetting, 2, change, admin.AccountID, false, clock.Add(2*time.Minute))
	if err != nil || current.Revision != 2 || !current.UpdatedAt.Equal(clock.Add(time.Minute)) {
		t.Fatal("no-op invented another edit", current, err)
	}
	history, err := db.SystemSettingsRevisions(ctx, ProductionModelsSetting, 50)
	if err != nil || len(history) != 1 || history[0].Target != ProductionModelsSetting || history[0].Revision != 2 || history[0].ActorID != admin.AccountID || history[0].Action != "update" || history[0].Result != "success" || string(history[0].Data) != string(change) || !history[0].At.Equal(clock.Add(time.Minute)) {
		t.Fatal("accepted atomic audit changed", history, err)
	}
	unchanged, err := db.AdvertisingSettings(ctx)
	if err != nil || unchanged.Revision != before.Revision || !unchanged.UpdatedAt.Equal(before.UpdatedAt) || unchanged.Enabled {
		t.Fatal("model edit changed advertising", unchanged, err)
	}
	operator, err := service.CreateAccount(ctx, "second-settings-operator", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, "UPDATE accounts SET role='listener' WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveSystemSettings(ctx, ProductionModelsSetting, 2, seed, admin.AccountID, false, *clock); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("stale administrator identity retained a removed role", err)
	}
	if _, err := db.db.ExecContext(ctx, "UPDATE accounts SET role='admin' WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	activeAdmin, err := db.Account(ctx, admin.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.MutateAccount(ctx, operator.AccountID, admin.AccountID, "suspend", activeAdmin.Revision, *clock); err != nil {
		t.Fatal(err)
	}
	for _, data := range []json.RawMessage{seed, change} {
		if _, err := db.SaveSystemSettings(ctx, ProductionModelsSetting, 2, data, admin.AccountID, false, clock.Add(time.Hour)); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("suspended administrator retained mutation or no-op access", err)
		}
	}
	if _, err := db.SystemSettingsRevisions(ctx, ProductionModelsSetting, 51); !errors.Is(err, auth.ErrInvalidInput) {
		t.Fatal("unbounded revision query accepted", err)
	}
}

func TestSystemSettingsUnseededReadsNeverCreateDefaults(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	if _, err := db.db.ExecContext(ctx, "DELETE FROM system_settings WHERE key=?", AdvertisingSetting); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{ProductionModelsSetting, AdvertisingSetting} {
		if _, err := db.SystemSetting(ctx, key); !errors.Is(err, ErrNotFound) {
			t.Fatal("unseeded read supplied settings", key, err)
		}
		history, err := db.SystemSettingsRevisions(ctx, key, 50)
		if err != nil || len(history) != 0 {
			t.Fatal("unseeded history created a mutation", key, history, err)
		}
	}
	if _, err := db.AdvertisingSettings(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatal("typed read seeded advertising", err)
	}
	if _, err := db.ListenerAdvertisingPolicy(ctx, admin.AccountID, *clock); !errors.Is(err, ErrNotFound) {
		t.Fatal("listener read seeded advertising", err)
	}
	var count int
	if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM system_settings").Scan(&count); err != nil || count != 0 {
		t.Fatal("read created a settings row", count, err)
	}
}

func TestSystemSettingsAuditFailureRollsBackPolicyAndHistoryIsBounded(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	if _, err := db.db.ExecContext(ctx, `CREATE TRIGGER reject_settings_audit BEFORE INSERT ON system_settings_revisions
BEGIN SELECT RAISE(ABORT,'fixture audit write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveAdvertisingSettings(ctx, configuredAds(), 1, admin.AccountID, false, *clock); err == nil {
		t.Fatal("policy save succeeded without its audit snapshot")
	}
	initial, err := db.AdvertisingSettings(ctx)
	if err != nil || initial.Revision != 1 || initial.Enabled {
		t.Fatal("audit failure left a partially accepted policy", initial, err)
	}
	if _, err := db.db.ExecContext(ctx, "DROP TRIGGER reject_settings_audit"); err != nil {
		t.Fatal(err)
	}
	policy := configuredAds()
	for revision := int64(1); revision <= 55; revision++ {
		policy.Enabled = revision%2 == 1
		if _, err := db.SaveAdvertisingSettings(ctx, policy, revision, admin.AccountID, false, clock.Add(time.Duration(revision)*time.Minute)); err != nil {
			t.Fatal("accepted fixture edit failed", revision, err)
		}
	}
	history, err := db.AdvertisingRevisions(ctx)
	if err != nil || len(history) != 50 || history[0].Revision != 56 || history[49].Revision != 7 {
		t.Fatal("revision view failed to return the latest fifty edits", history, err)
	}
	for index, revision := range history {
		if revision.Revision != int64(56-index) || revision.ActorID != admin.AccountID || revision.Settings.Enabled != (revision.Revision%2 == 0) {
			t.Fatal("later edits changed an immutable snapshot", revision)
		}
	}
}

func configuredAds() advertising.Policy {
	free, creator, id := int64(2), int64(4), "finalfm-house-card-v1"
	return advertising.Policy{Enabled: true, Basis: advertising.CompletedSegments, Tiers: advertising.Tiers{Free: advertising.TierPolicy{Interval: &free}, Creator: advertising.TierPolicy{Interval: &creator}, Studio: advertising.TierPolicy{AdFree: true}}, HouseCreativeID: &id}
}

func TestAdvertisingStoreReopenRetainsPolicyAndLocalAuditWithoutInventingPlan(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "advertising.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	value, err := db.SaveAdvertisingSettings(ctx, configuredAds(), 1, "", true, clock)
	if err != nil || value.Revision != 2 {
		t.Fatal(value, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reopened, err := db.AdvertisingSettings(ctx)
	if err != nil || reopened.Revision != 2 || !reopened.UpdatedAt.Equal(clock) || !reopened.Enabled || reopened.Basis != advertising.CompletedSegments || *reopened.Tiers.Creator.Interval != 4 {
		t.Fatal("reopen discarded explicit settings", reopened, err)
	}
	history, err := db.AdvertisingRevisions(ctx)
	if err != nil || len(history) != 1 || history[0].ActorID != "local-admin" || history[0].Target != AdvertisingSetting || history[0].Settings.Revision != 2 || !history[0].Settings.Enabled {
		t.Fatal("local setting lost its explicit audit", history, err)
	}
	if _, err := db.SaveAdvertisingSettings(ctx, advertising.DefaultPolicy(), 1, "", true, clock.Add(time.Hour)); !errors.Is(err, ErrConflict) {
		t.Fatal("stale local window replaced a persisted policy", err)
	}
	bad := configuredAds()
	*bad.Tiers.Creator.Interval = *bad.Tiers.Free.Interval
	if _, err := db.SaveAdvertisingSettings(ctx, bad, 2, "", true, clock.Add(time.Hour)); !errors.Is(err, advertising.ErrInvalidPolicy) {
		t.Fatal("invalid tier order was persisted", err)
	}
	var count int
	if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM system_settings_revisions WHERE key=?", AdvertisingSetting).Scan(&count); err != nil || count != 1 {
		t.Fatal("failed edits invented successful audit events", count, err)
	}
}

func TestAdvertisingStoreUsesLivePlanGrantExpiryWithoutAdministratorOrCohortExemption(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	if _, err := db.SaveAdvertisingSettings(ctx, configuredAds(), 1, admin.AccountID, false, *clock); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"listener", "admin"} {
		account := auth.Account{Principal: auth.Principal{AccountID: "free-ads-" + role, ListenerID: "free-listener-" + role, Role: role, Handle: "free-ads-" + role}, CreatedAt: *clock, Active: true, BaseTier: plans.Free}
		if err := db.CreateAccount(ctx, account); err != nil {
			t.Fatal(err)
		}
		before, err := db.ListenerAdvertisingPolicy(ctx, account.AccountID, *clock)
		if err != nil || !before.Enabled || before.AdFree || *before.EffectiveTier != plans.Free || *before.Interval != 2 {
			t.Fatal("role acquired unearned ad-free access", role, before, err)
		}
		if err := db.SetAccountTestTraffic(ctx, account.AccountID, true); err != nil {
			t.Fatal(err)
		}
		test, err := db.ListenerAdvertisingPolicy(ctx, account.AccountID, *clock)
		if err != nil || test.Enabled != before.Enabled || test.AdFree != before.AdFree || *test.Interval != *before.Interval {
			t.Fatal("analytics flag changed ad authorization", role, test, err)
		}
		grant, err := db.ChangeAccountGrant(ctx, admin.AccountID, account.AccountID, "assign", 0, plans.Studio, time.Minute, "ad-grant-"+role, *clock)
		if err != nil {
			t.Fatal(err)
		}
		notStarted, err := db.ListenerAdvertisingPolicy(ctx, account.AccountID, grant.StartsAt.Add(-time.Nanosecond))
		if err != nil || !notStarted.Enabled || notStarted.AdFree || *notStarted.EffectiveTier != plans.Free {
			t.Fatal("future grant took effect before its exact start", notStarted, err)
		}
		started, err := db.ListenerAdvertisingPolicy(ctx, account.AccountID, grant.StartsAt)
		if err != nil || started.Enabled || !started.AdFree || *started.EffectiveTier != plans.Studio {
			t.Fatal("grant did not take effect at its exact start", started, err)
		}
		active, err := db.ListenerAdvertisingPolicy(ctx, account.AccountID, grant.ExpiresAt.Add(-time.Nanosecond))
		if err != nil || active.Enabled || !active.AdFree || active.Interval != nil || *active.EffectiveTier != plans.Studio {
			t.Fatal("active Studio grant lost ad-free behavior", active, err)
		}
		expired, err := db.ListenerAdvertisingPolicy(ctx, account.AccountID, grant.ExpiresAt)
		if err != nil || !expired.Enabled || expired.AdFree || *expired.EffectiveTier != plans.Free {
			t.Fatal("grant expiry kept a stale ad plan", expired, err)
		}
		if _, err := db.ChangeAccountGrant(ctx, admin.AccountID, account.AccountID, "revoke", grant.Revision, "", 0, "", clock.Add(30*time.Second)); err != nil {
			t.Fatal(err)
		}
		revoked, err := db.ListenerAdvertisingPolicy(ctx, account.AccountID, clock.Add(30*time.Second))
		if err != nil || !revoked.Enabled || revoked.AdFree || *revoked.EffectiveTier != plans.Free {
			t.Fatal("revoked grant retained an ad-free plan", revoked, err)
		}
		if err := db.RevokeAccount(ctx, account.AccountID, *clock); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ListenerAdvertisingPolicy(ctx, account.AccountID, *clock); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("suspended account read a policy", err)
		}
	}
}
