package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestOperationRetrySettingsRoundTripWithoutStartupRewrite(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "operations.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	settings, state, err := db.InitializeModelSettings(ctx, domain.ProviderInfo{Name: "preview", Mode: "preview"}, domain.ProviderInfo{Name: "none", Mode: "unavailable"}, clock)
	if err != nil {
		t.Fatal(err)
	}
	attempts, timeout := 4, 95
	state.Roles = map[domain.AIRole]domain.RoleModelSettings{domain.RoleReviewer: {Effort: "low", Retries: &domain.RetryOverrides{MaxAttempts: &attempts}}}
	state.SpeechRetries = &domain.RetryOverrides{RequestTimeoutSeconds: &timeout}
	saved, _, err := db.SaveModelSettings(ctx, settings.Revision, state, "", true, clock.Add(time.Minute))
	if err != nil || saved.Roles[domain.RoleReviewer].Retries == nil || saved.SpeechRetries == nil {
		t.Fatal("retry overrides were not persisted", saved, err)
	}
	before, _ := db.SystemSetting(ctx, ProductionModelsSetting)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	loaded, _, err := db.ModelSettings(ctx)
	after, _ := db.SystemSetting(ctx, ProductionModelsSetting)
	if err != nil || loaded.SpeechRetries == nil || *loaded.SpeechRetries.RequestTimeoutSeconds != 95 || loaded.Roles[domain.RoleReviewer].Effort != "low" || loaded.Roles[domain.RoleReviewer].Retries == nil || *loaded.Roles[domain.RoleReviewer].Retries.MaxAttempts != 4 || string(after.Data) != string(before.Data) || after.Revision != before.Revision {
		t.Fatal("reopening lost overrides or rewrote model settings", loaded, after, err)
	}
	invalid := 11
	state.SpeechRetries = &domain.RetryOverrides{MaxAttempts: &invalid}
	if _, _, err := db.SaveModelSettings(ctx, loaded.Revision, state, "", true, clock.Add(2*time.Minute)); !errors.Is(err, domain.ErrInvalidModelRetries) {
		t.Fatal("invalid speech override was saved", err)
	}
	final, _ := db.SystemSetting(ctx, ProductionModelsSetting)
	if final.Revision != after.Revision || string(final.Data) != string(after.Data) {
		t.Fatal("failed retry save changed saved settings")
	}
}
