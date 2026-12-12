package credentials

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func TestProviderMetadataSaveKeepsLegacyRollbackKey(t *testing.T) {
	for _, id := range []string{"gemini", "anthropic", "openai", "openai-compatible"} {
		for _, initial := range []string{"legacy-only", "null-entry", "empty-entry", "unchanged-entry"} {
			t.Run(id+"/"+initial, func(t *testing.T) {
				ctx := context.Background()
				path := filepath.Join(t.TempDir(), "state.sqlite")
				db, err := store.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				raw, err := sql.Open("sqlite3", path)
				if err != nil {
					t.Fatal(err)
				}
				defer raw.Close()
				at := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
				stamp := at.Format("2006-01-02T15:04:05.000000000Z07:00")
				// The legacy cipher is AES-256-GCM with a prefixed nonce and
				// provider ID as associated data; neither table nor revision is bound.
				block, err := aes.NewCipher(bytes.Repeat([]byte{31}, 32))
				if err != nil {
					t.Fatal(err)
				}
				aead, err := cipher.NewGCM(block)
				if err != nil {
					t.Fatal(err)
				}
				const key = "rollback-key-fixture"
				nonce := bytes.Repeat([]byte{17}, aead.NonceSize())
				sealed := aead.Seal(nonce, nonce, []byte(`{"api_key":"`+key+`"}`), []byte(id))
				if _, err := raw.Exec("INSERT INTO provider_credentials(provider,revision,ciphertext,updated_at) VALUES(?,1,?,?)", id, sealed, stamp); err != nil {
					t.Fatal(err)
				}
				if legacyProviderKey(t, raw, aead, id) != key {
					t.Fatal("legacy-only fixture key is not recoverable")
				}
				definition := providers.ProviderDefinition{ID: id, Name: "Original", APIType: id,
					BaseURL: "https://fixture.invalid/v1", Limits: providers.DefaultProviderLimits()}
				original, err := json.Marshal(definition)
				if err != nil {
					t.Fatal(err)
				}
				expected := int64(1)
				if initial != "legacy-only" {
					expected = 2
					var empty []byte
					if initial == "empty-entry" {
						empty = []byte{}
					}
					if _, err := raw.Exec("INSERT INTO provider_entries(id,revision,definition_json,ciphertext,removed,updated_at) VALUES(?,2,?,?,0,?)", id, string(original), empty, stamp); err != nil {
						t.Fatal(err)
					}
				}
				if initial != "unchanged-entry" {
					definition.Name = "Updated"
					definition.Limits.MaxAttempts = 2
				}
				changed, err := json.Marshal(definition)
				if err != nil {
					t.Fatal(err)
				}
				entry, err := db.SaveProviderEntry(ctx, id, expected, changed, false, "", true, at)
				if err != nil {
					t.Fatal(err)
				}
				wantRevision := expected + 1
				if initial == "unchanged-entry" {
					wantRevision = expected
				}
				if entry.Revision != wantRevision {
					t.Fatal("metadata save changed revision semantics")
				}
				if legacyProviderKey(t, raw, aead, id) != key {
					t.Fatal("metadata save lost the key on legacy rollback")
				}
				for _, query := range []string{"SELECT ciphertext FROM provider_credentials WHERE provider=?", "SELECT ciphertext FROM provider_entries WHERE id=?"} {
					var stored []byte
					if err := raw.QueryRow(query, id).Scan(&stored); err != nil || !bytes.Equal(stored, sealed) {
						t.Fatal("metadata save did not preserve the exact legacy ciphertext", err)
					}
				}
				// Copying bytes for rollback must not restore a database key in
				// the new runtime, including after an explicit removal.
				for _, removed := range []bool{false, true} {
					if removed {
						if _, err := db.SaveProviderEntry(ctx, id, entry.Revision, changed, true, "", true, at); err != nil {
							t.Fatal(err)
						}
						if legacyProviderKey(t, raw, aead, id) != "" {
							t.Fatal("legacy loader ignored removal")
						}
					}
					entries, err := LoadProviders(ctx, db)
					if err != nil || entries[id].Removed != removed {
						t.Fatal("new loader lost entry metadata", err)
					}
					state := providers.InitialModelState(providers.Preview{}.Info(), providers.DisabledSpeech{}.Info())
					settings := providers.ModelSettings{Revision: 1, Text: state.Text, Speech: state.Speech}
					runtime, err := providers.NewRuntimeWithEntries(nil, providers.Config{TextProvider: "preview", SpeechProvider: "none"}, nil, nil, nil, settings, state, entries)
					if err != nil {
						t.Fatal(err)
					}
					for _, status := range runtime.ProviderStatuses() {
						if status.Ready || status.KeySource != "none" {
							t.Fatal("new runtime resurrected a retired database key")
						}
					}
				}
			})
		}
	}
}

// Essential per-provider behavior from origin/main's credentials.LoadProviders:
// any entry supersedes the legacy row, tombstones disable it, and empty entry
// ciphertext yields no key. Both tables open with the same provider ID and key.
func legacyProviderKey(t *testing.T, db *sql.DB, aead cipher.AEAD, id string) string {
	t.Helper()
	var sealed, definition []byte
	var removed bool
	err := db.QueryRow("SELECT ciphertext,definition_json,removed FROM provider_entries WHERE id=?", id).Scan(&sealed, &definition, &removed)
	if errors.Is(err, sql.ErrNoRows) {
		err = db.QueryRow("SELECT ciphertext FROM provider_credentials WHERE provider=?", id).Scan(&sealed)
	} else if err == nil {
		if removed {
			return ""
		}
		var value providers.ProviderDefinition
		if json.Unmarshal(definition, &value) != nil || value.ID != id {
			t.Fatal("invalid legacy entry definition")
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(sealed) == 0 {
		return ""
	}
	if len(sealed) <= aead.NonceSize()+aead.Overhead() {
		t.Fatal("invalid legacy ciphertext size")
	}
	plaintext, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], []byte(id))
	if err != nil {
		t.Fatal("legacy ciphertext cannot be opened")
	}
	var value struct {
		Key string `json:"api_key"`
	}
	if json.Unmarshal(plaintext, &value) != nil || value.Key == "" {
		t.Fatal("invalid legacy credential")
	}
	return value.Key
}
