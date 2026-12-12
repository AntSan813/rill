package store

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"
)

func retiredProviderCredential(t *testing.T, db *Store, provider string, at time.Time) []byte {
	t.Helper()
	ciphertext := bytes.Repeat([]byte{42}, 60)
	if _, err := db.db.ExecContext(context.Background(), "INSERT INTO provider_credentials(provider,revision,ciphertext,updated_at) VALUES(?,1,?,?)", provider, ciphertext, at.Format(sqlTimeLayout)); err != nil {
		t.Fatal(err)
	}
	return ciphertext
}

func TestRetiredProviderCredentialsRemainUntouchedOnReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	at := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	sealed := retiredProviderCredential(t, db, "openai", at)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	revisions, err := db.ProviderCredentialRevisions(ctx)
	if err != nil || len(revisions) != 1 || revisions["openai"] != 1 {
		t.Fatal("legacy revision disappeared", revisions, err)
	}
	var stored []byte
	if err := db.db.QueryRowContext(ctx, "SELECT ciphertext FROM provider_credentials WHERE provider='openai'").Scan(&stored); err != nil || !bytes.Equal(stored, sealed) {
		t.Fatal("retired ciphertext changed", err)
	}
}
