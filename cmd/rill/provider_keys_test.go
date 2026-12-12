package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func TestStartupIgnoresSealedKeysAndRequiresEnvironmentForSavedOperations(t *testing.T) {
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
	if _, err := raw.Exec("INSERT INTO provider_credentials(provider,revision,ciphertext,updated_at) VALUES('openai',1,?,?)", []byte("retired-unreadable-ciphertext"), at.Format("2006-01-02T15:04:05.000000000Z07:00")); err != nil {
		t.Fatal(err)
	}
	transport := &forbiddenModelTransport{}
	client := &http.Client{Transport: transport}
	config := providers.Config{TextProvider: "openai", SpeechProvider: "none"}
	if _, err := loadModelRuntime(ctx, db, providers.NewRegistry(), config, client, nil, at); err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") || strings.Contains(err.Error(), "retired-unreadable") {
		t.Fatal("sealed key substituted for missing environment key", err)
	}
	config.OpenAIKey = "fixture-env-key"
	runtime, err := loadModelRuntime(ctx, db, providers.NewRegistry(), config, client, nil, at)
	if err != nil || runtime.Current().Text.Info().Name != "openai" {
		t.Fatal("environment startup failed", err)
	}
	settings, state, err := db.ModelSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	selection := domain.ModelSelection{Provider: "anthropic", Model: providers.DefaultAnthropicTextModel}
	state.Text = domain.ModelSelection{Provider: "preview"}
	state.Roles = map[domain.AIRole]domain.RoleModelSettings{domain.RoleReviewer: {Model: &selection}}
	settings, _, err = db.SaveModelSettings(ctx, settings.Revision, state, "", true, at)
	if err != nil {
		t.Fatal(err)
	}
	config.TextProvider = "preview"
	if _, err := loadModelRuntime(ctx, db, providers.NewRegistry(), config, client, nil, at); !errors.Is(err, providers.ErrModelNotReady) || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatal("saved role's missing key did not block startup", err)
	}
	config.AnthropicKey = "fixture-env-anthropic"
	if _, err := loadModelRuntime(ctx, db, providers.NewRegistry(), config, client, nil, at); err != nil {
		t.Fatal("saved role did not use environment key", err)
	}
	if transport.calls != 0 {
		t.Fatal("startup dispatched provider requests", transport.calls)
	}
	var unchanged []byte
	if err := raw.QueryRow("SELECT ciphertext FROM provider_credentials WHERE provider='openai'").Scan(&unchanged); err != nil || string(unchanged) != "retired-unreadable-ciphertext" {
		t.Fatal("startup changed retired sealed key", err)
	}
}

func TestStartupLoadsCustomProviderMetadataWithoutReadingCiphertext(t *testing.T) {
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
	definition := `{"id":"my-vendor","name":"My vendor","api_type":"openai-compatible","base_url":"https://fixture.invalid/v1","limits":{"max_attempts":2,"max_retry_wait_seconds":30}}`
	if _, err := raw.Exec("INSERT INTO provider_entries(id,revision,definition_json,ciphertext,removed,updated_at) VALUES('my-vendor',1,?,?,0,?)", definition, []byte("not-a-sealed-key"), at.Format("2006-01-02T15:04:05.000000000Z07:00")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FINALFM_ALLOW_PRIVATE_COMPATIBLE_ENDPOINTS", "true")
	t.Setenv("FINALFM_TEXT_PROVIDER", "my-vendor")
	t.Setenv("FINALFM_TEXT_MODEL", "fixture-model")
	t.Setenv("FINALFM_SPEECH_PROVIDER", "none")
	t.Setenv("FINALFM_PROVIDER_KEY_MY_VENDOR", "")
	if _, err := loadModelRuntime(ctx, db, providers.NewRegistry(), providers.ConfigFromEnv(), nil, nil, at); err == nil || !strings.Contains(err.Error(), "FINALFM_PROVIDER_KEY_MY_VENDOR") {
		t.Fatal("missing custom environment key accepted", err)
	}
	t.Setenv("FINALFM_PROVIDER_KEY_MY_VENDOR", "fixture-env-custom")
	transport := &forbiddenModelTransport{}
	runtime, err := loadModelRuntime(ctx, db, providers.NewRegistry(), providers.ConfigFromEnv(), &http.Client{Transport: transport}, nil, at)
	if err != nil || runtime.Current().Text.Info().Name != "my-vendor" || transport.calls != 0 {
		t.Fatal("custom environment key/metadata failed startup", err, transport.calls)
	}
	var unchanged []byte
	if err := raw.QueryRow("SELECT ciphertext FROM provider_entries WHERE id='my-vendor'").Scan(&unchanged); err != nil || string(unchanged) != "not-a-sealed-key" {
		t.Fatal("entry ciphertext changed", err)
	}
}
