package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

func TestProviderEntryAuthorityCASAuditAndLegacyKeyPreservation(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	rows, err := db.ProviderEntries(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatal("startup wrote provider entries", rows, err)
	}
	listener, err := service.CreateAccount(ctx, "entry-listener", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"id":"deepseek","name":"DeepSeek","api_type":"openai-compatible","base_url":"https://api.deepseek.com","limits":{"max_attempts":3,"max_retry_wait_seconds":60}}`)
	for _, actor := range []string{"", listener.AccountID, auth.OperatorID} {
		if _, err := db.SaveProviderEntry(ctx, "deepseek", 0, raw, false, actor, false, *clock); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("unprivileged provider save", actor, err)
		}
	}
	if _, err := db.SaveProviderEntry(ctx, "deepseek", 0, raw, false, listener.AccountID, true, *clock); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("local flag bypassed current account role", err)
	}
	row, err := db.SaveProviderEntry(ctx, "deepseek", 0, raw, false, admin.AccountID, false, *clock)
	if err != nil || row.Revision != 1 || !bytes.Equal(row.Definition, raw) {
		t.Fatal("provider entry missing", row, err)
	}
	if _, err := db.SaveProviderEntry(ctx, "deepseek", 0, raw, false, admin.AccountID, false, *clock); !errors.Is(err, ErrConflict) {
		t.Fatal("stale provider save accepted", err)
	}
	unchanged, err := db.SaveProviderEntry(ctx, "deepseek", 1, raw, false, admin.AccountID, false, *clock)
	if err != nil || unchanged.Revision != 1 {
		t.Fatal("identical entry wrote revision", unchanged, err)
	}
	if _, err := db.db.ExecContext(ctx, "UPDATE accounts SET role='listener' WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveProviderEntry(ctx, "deepseek", 1, raw, true, admin.AccountID, false, *clock); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("revoked admin removed provider", err)
	}
	if _, err := db.db.ExecContext(ctx, "UPDATE accounts SET role='admin' WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	removed, err := db.SaveProviderEntry(ctx, "deepseek", 1, raw, true, admin.AccountID, false, *clock)
	if err != nil || removed.Revision != 2 || !removed.Removed {
		t.Fatal("provider tombstone missing", removed, err)
	}
	var audits int
	if err := db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM provider_entry_revisions WHERE id='deepseek' AND actor_id=?", admin.AccountID).Scan(&audits); err != nil || audits != 2 {
		t.Fatal("entry audit missing", audits, err)
	}
	old := retiredProviderCredential(t, db, "openai", *clock)
	legacyJSON := json.RawMessage(`{"id":"openai","name":"OpenAI"}`)
	if _, err := db.SaveProviderEntry(ctx, "openai", 0, legacyJSON, false, admin.AccountID, false, *clock); !errors.Is(err, ErrConflict) {
		t.Fatal("entry overwrote legacy revision", err)
	}
	upgraded, err := db.SaveProviderEntry(ctx, "openai", 1, legacyJSON, false, admin.AccountID, false, *clock)
	if err != nil || upgraded.Revision != 2 {
		t.Fatal("legacy revision not continued", upgraded, err)
	}
	var legacy []byte
	if err := db.db.QueryRowContext(ctx, "SELECT ciphertext FROM provider_credentials WHERE provider='openai'").Scan(&legacy); err != nil || !bytes.Equal(legacy, old) {
		t.Fatal("entry edited retired legacy table", err)
	}

}

func TestProviderEntrySpeechIdentityCommitsAtomicallyAndHonorsHistoryLimit(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	preview := domain.ProviderInfo{Name: "preview", Mode: "preview"}
	a := domain.ProviderInfo{Name: "gemini", Model: "gemini-fixture-tts", Mode: "generated", Namespace: domain.Hash("https://endpoint-a.invalid")}
	settings, state, err := db.InitializeModelSettings(ctx, preview, a, *clock)
	if err != nil {
		t.Fatal(err)
	}
	b := a
	b.Namespace = domain.Hash("https://endpoint-b.invalid")
	raw := json.RawMessage(`{"id":"gemini","name":"Gemini"}`)
	// A stale model CAS must roll back the provider row and its audit together.
	if _, err := db.SaveProviderEntry(ctx, "gemini", 0, raw, false, admin.AccountID, false, *clock, ProviderEntryIdentity{Revision: settings.Revision + 1, Identity: b}); !errors.Is(err, ErrConflict) {
		t.Fatal("stale speech history accepted", err)
	}
	rows, err := db.ProviderEntries(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatal("model conflict left provider row", rows, err)
	}
	saved, err := db.SaveProviderEntry(ctx, "gemini", 0, raw, false, admin.AccountID, false, *clock, ProviderEntryIdentity{Revision: settings.Revision, Identity: b})
	if err != nil || saved.ModelSettings.Revision != settings.Revision+1 || len(saved.ModelState.SpeechIdentities) != 2 || saved.ModelState.SpeechIdentities[1] != b {
		t.Fatal("speech identity not saved with provider", saved, err)
	}
	settings, state, err = db.ModelSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for len(state.SpeechIdentities) < domain.MaxSpeechIdentities {
		identity := a
		identity.Namespace = domain.Hash(fmt.Sprint(len(state.SpeechIdentities)))
		state.SpeechIdentities = append(state.SpeechIdentities, identity)
	}
	settings, state, err = db.SaveModelSettings(ctx, settings.Revision, state, admin.AccountID, false, *clock)
	if err != nil {
		t.Fatal(err)
	}
	c := a
	c.Namespace = domain.Hash("https://endpoint-c.invalid")
	if _, err := db.SaveProviderEntry(ctx, "gemini", 1, raw, false, admin.AccountID, false, *clock, ProviderEntryIdentity{Revision: settings.Revision, Identity: c}); !errors.Is(err, domain.ErrModelHistoryFull) {
		t.Fatal("full history permitted new speech endpoint", err)
	}
	rows, err = db.ProviderEntries(ctx)
	if err != nil || len(rows) != 1 || rows[0].Revision != 1 || !bytes.Equal(rows[0].Definition, raw) {
		t.Fatal("failed speech history write changed provider", rows, err)
	}
	unchanged, _, err := db.ModelSettings(ctx)
	if err != nil || unchanged.Revision != settings.Revision {
		t.Fatal("failed endpoint changed model revision", unchanged, err)
	}
}

func TestProviderMetadataSavePreservesRetiredCiphertext(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	definition := json.RawMessage(`{"id":"custom","name":"Original"}`)
	sealed := bytes.Repeat([]byte{19}, 60)
	if _, err := db.db.ExecContext(ctx, "INSERT INTO provider_entries(id,revision,definition_json,ciphertext,removed,updated_at) VALUES('custom',1,?,?,0,?)", string(definition), sealed, clock.Format(sqlTimeLayout)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, "INSERT INTO provider_entry_revisions(id,revision,definition_json,ciphertext,removed,actor_id,at) VALUES('custom',1,?,?,0,?,?)", string(definition), sealed, admin.AccountID, clock.Format(sqlTimeLayout)); err != nil {
		t.Fatal(err)
	}
	changed := json.RawMessage(`{"id":"custom","name":"Updated"}`)
	if _, err := db.SaveProviderEntry(ctx, "custom", 1, changed, false, admin.AccountID, false, *clock); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"SELECT ciphertext FROM provider_entries WHERE id='custom'", "SELECT ciphertext FROM provider_entry_revisions WHERE id='custom' AND revision=1"} {
		var unchanged []byte
		if err := db.db.QueryRowContext(ctx, query).Scan(&unchanged); err != nil || !bytes.Equal(unchanged, sealed) {
			t.Fatal("metadata save changed retired ciphertext", err)
		}
	}
	var privateRevision bool
	if err := db.db.QueryRowContext(ctx, "SELECT ciphertext IS NULL FROM provider_entry_revisions WHERE id='custom' AND revision=2").Scan(&privateRevision); err != nil || !privateRevision {
		t.Fatal("metadata revision copied a retired credential", err)
	}
}
