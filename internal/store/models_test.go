package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

func modelIdentity(model, endpoint string) domain.ProviderInfo {
	return domain.ProviderInfo{Name: "openai", Mode: "generated", Model: model, Namespace: domain.Hash(endpoint)}
}

func TestModelRolesLegacyReadAndRestartDoNotRewriteRows(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "roles.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	clock := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	text, speech := modelIdentity("old-text", "https://fixture.example/v1"), domain.ProviderInfo{Name: "none", Mode: "unavailable"}
	settings, _, err := db.InitializeModelSettings(ctx, text, speech, clock)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := db.SystemSetting(ctx, ProductionModelsSetting)
	if strings.Contains(string(before.Data), "roles") {
		t.Fatal("legacy shape must remain readable")
	}
	settings, state, err := db.InitializeModelSettings(ctx, modelIdentity("new-env-text", "https://different.example/v1"), speech, clock.Add(time.Hour))
	if err != nil || settings.Text.Model != "old-text" || len(settings.Roles) != 0 {
		t.Fatal("legacy saved default was replaced", settings, err)
	}
	for _, role := range domain.TextRoles() {
		if state.Roles[role].Model != nil {
			t.Fatal("legacy role has an override", role)
		}
	}
	after, _ := db.SystemSetting(ctx, ProductionModelsSetting)
	if string(before.Data) != string(after.Data) || before.Revision != after.Revision {
		t.Fatal("startup backfilled an existing model row")
	}
	custom := domain.ModelSelection{Provider: "openai", Model: "gpt-5.6-luna"}
	state.Roles = map[domain.AIRole]domain.RoleModelSettings{domain.RoleMatcher: {Model: &custom, AdditionalInstructions: "Check the exact event."}}
	saved, _, err := db.SaveModelSettings(ctx, settings.Revision, state, "", true, clock.Add(2*time.Hour))
	if err != nil || saved.Roles[domain.RoleMatcher].Model.Model != custom.Model {
		t.Fatal("role settings did not persist", saved, err)
	}
	reloaded, _, err := db.ModelSettings(ctx)
	if err != nil || reloaded.Roles[domain.RoleMatcher].AdditionalInstructions != "Check the exact event." {
		t.Fatal("role additions did not reload", reloaded, err)
	}
}

func TestModelRuntimeIdentityReconciliationPreservesRestartHistoryAndSchedulingBaseline(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "model-identities.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	textA := modelIdentity("gpt-5.4-mini", "https://text-a.example/v1")
	identityA := modelIdentity("tts-a", "https://audio-a.example/v1")
	settings, state, err := db.InitializeModelSettings(ctx, textA, identityA, clock)
	if err != nil {
		t.Fatal(err)
	}
	identityB := modelIdentity("tts-b", "https://audio-b.example/v1")
	textB := modelIdentity("gpt-5.4", "https://text-b.example/v1")
	state, err = state.WithSelections(domain.ModelSelectionFromInfo(textB), domain.ModelSelectionFromInfo(identityB), identityB)
	if err != nil {
		t.Fatal(err)
	}
	settings, state, err = db.SaveModelSettings(ctx, settings.Revision, state, "", true, clock.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	identityC := modelIdentity("tts-b", "https://audio-c.example/v1")
	settings, state, err = db.InitializeModelSettings(ctx, textA, identityC, clock.Add(2*time.Minute))
	if err != nil || settings.Revision != 2 || settings.Text != domain.ModelSelectionFromInfo(textB) || settings.Speech != domain.ModelSelectionFromInfo(identityB) {
		t.Fatal("restart replaced persisted selections", settings, err)
	}
	settings, state, err = db.ReconcileModelIdentity(ctx, settings.Revision, identityC, clock.Add(2*time.Minute))
	wantIdentities := []domain.ProviderInfo{identityA, identityB, identityC}
	if err != nil || settings.Revision != 3 || state.SchedulingText != textA || !reflect.DeepEqual(state.SpeechIdentities, wantIdentities) || settings.Text != domain.ModelSelectionFromInfo(textB) || settings.Speech != domain.ModelSelectionFromInfo(identityB) {
		t.Fatal("startup lost exact history or changed scheduling", settings, state, err)
	}
	// An existing identity must not canonicalize or otherwise mutate stored JSON.
	record, err := db.SystemSetting(ctx, ProductionModelsSetting)
	if err != nil {
		t.Fatal(err)
	}
	var encoded map[string]any
	if err := json.Unmarshal(record.Data, &encoded); err != nil {
		t.Fatal(err)
	}
	pretty, err := json.MarshalIndent(encoded, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, "UPDATE system_settings SET data=? WHERE key=?", string(pretty), ProductionModelsSetting); err != nil {
		t.Fatal(err)
	}
	settings, state, err = db.ReconcileModelIdentity(ctx, settings.Revision, identityC, clock.Add(3*time.Minute))
	if err != nil || settings.Revision != 3 || !settings.UpdatedAt.Equal(clock.Add(2*time.Minute)) || !reflect.DeepEqual(state.SpeechIdentities, wantIdentities) {
		t.Fatal("duplicate startup identity created another edit", settings, state, err)
	}
	unchanged, err := db.SystemSetting(ctx, ProductionModelsSetting)
	if err != nil || string(unchanged.Data) != string(pretty) {
		t.Fatal("identity no-op rewrote persisted data", unchanged, err)
	}
	history, err := db.SystemSettingsRevisions(ctx, ProductionModelsSetting, 50)
	if err != nil || len(history) != 2 || history[0].ActorID != "system-startup" || history[0].Action != "runtime-identity" || history[0].Revision != 3 || history[1].ActorID != "local-admin" || history[1].Action != "update" {
		t.Fatal("startup audit impersonated administration or duplicated a no-op", history, err)
	}
	for _, revision := range history {
		if strings.Contains(string(revision.Data), "https://") || strings.Contains(string(revision.Data), "private-key") {
			t.Fatal("runtime audit persisted endpoint or credential content")
		}
	}
}

func TestModelRuntimeIdentityReconciliationIsBoundedAtomicAndCannotBeSpoofedThroughAdminSave(t *testing.T) {
	db, _, _, clock := enrollmentFixture(t)
	ctx := context.Background()
	text := domain.ProviderInfo{Name: "preview", Mode: "preview"}
	identity := modelIdentity("tts-a", "https://audio-0.example/v1")
	settings, _, err := db.InitializeModelSettings(ctx, text, identity, *clock)
	if err != nil {
		t.Fatal(err)
	}
	identityB := modelIdentity("tts-a", "https://audio-1.example/v1")
	if _, err := db.db.ExecContext(ctx, `CREATE TRIGGER reject_runtime_audit BEFORE INSERT ON system_settings_revisions
BEGIN SELECT RAISE(ABORT,'fixture runtime audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.ReconcileModelIdentity(ctx, settings.Revision, identityB, *clock); err == nil {
		t.Fatal("startup identity succeeded without its audit snapshot")
	}
	if _, err := db.db.ExecContext(ctx, "DROP TRIGGER reject_runtime_audit"); err != nil {
		t.Fatal(err)
	}
	for index := 1; index < domain.MaxSpeechIdentities; index++ {
		identity = modelIdentity("tts-a", fmt.Sprintf("https://audio-%d.example/v1", index))
		settings, _, err = db.ReconcileModelIdentity(ctx, settings.Revision, identity, clock.Add(time.Duration(index)*time.Minute))
		if err != nil || settings.Revision != int64(index+1) {
			t.Fatal("identity history lost an exact entry", index, settings, err)
		}
	}
	before, err := db.SystemSetting(ctx, ProductionModelsSetting)
	if err != nil {
		t.Fatal(err)
	}
	next := modelIdentity("tts-a", "https://one-too-many.example/v1")
	if _, _, err := db.ReconcileModelIdentity(ctx, settings.Revision, next, *clock); !errors.Is(err, domain.ErrModelHistoryFull) {
		t.Fatal("identity inventory evicted history or exceeded the safety bound", err)
	}
	if _, _, err := db.ReconcileModelIdentity(ctx, settings.Revision-1, identity, *clock); !errors.Is(err, ErrConflict) {
		t.Fatal("stale startup snapshot bypassed revision validation", err)
	}
	settings, state, err := db.ReconcileModelIdentity(ctx, settings.Revision, identity, clock.Add(time.Hour))
	if err != nil || settings.Revision != domain.MaxSpeechIdentities || len(state.SpeechIdentities) != domain.MaxSpeechIdentities {
		t.Fatal("existing identity was refused at the inventory limit", settings, state, err)
	}
	unsafe := []domain.ProviderInfo{
		{Name: "openai", Mode: "generated", Model: "tts-a", Namespace: "https://private-key.example/v1"},
		{Name: "openai", Mode: "generated", Model: "private-key=secret"},
		{Name: "openai", Mode: "generated", Model: "a-different-selection", Namespace: domain.Hash("https://other.example/v1")},
	}
	for _, identity := range unsafe {
		if _, _, err := db.ReconcileModelIdentity(ctx, settings.Revision, identity, *clock); !errors.Is(err, domain.ErrUnsupportedModel) || strings.Contains(err.Error(), "private-key") {
			t.Fatal("startup accepted unsafe or mismatched identity, or echoed private data", err)
		}
	}
	for _, trustedLocal := range []bool{false, true} {
		if _, err := db.SaveSystemSettings(ctx, ProductionModelsSetting, settings.Revision, before.Data, "system-startup", trustedLocal, *clock); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("public settings save accepted system authority", trustedLocal, err)
		}
		if _, _, err := db.SaveModelSettings(ctx, settings.Revision, state, "system-startup", trustedLocal, *clock); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("administrator model save accepted system authority", trustedLocal, err)
		}
	}
	after, err := db.SystemSetting(ctx, ProductionModelsSetting)
	if err != nil || after.Revision != before.Revision || !after.UpdatedAt.Equal(before.UpdatedAt) || string(after.Data) != string(before.Data) {
		t.Fatal("refused or no-op startup changed the durable policy", after, err)
	}
	var count int
	if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM system_settings_revisions WHERE key=?", ProductionModelsSetting).Scan(&count); err != nil || count != domain.MaxSpeechIdentities-1 {
		t.Fatal("refused or duplicate identities created accepted audit events", count, err)
	}
}
