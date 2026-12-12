package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

func TestDeveloperSettingsDefaultsAndStartupLeaveTablesUntouched(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "developer.sqlite")
	for range 2 {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		value, err := db.DeveloperSettings(ctx)
		want := domain.DeveloperSettings{Revision: 1, PrepareStories: "on_play", PreparationDepth: 2, StoryLength: "normal", ShowStoryDetails: true, CatalogRefreshSeconds: 120}
		if err != nil || value != want {
			t.Fatal("defaults changed existing behavior", value, err)
		}
		revisions, err := db.DeveloperSettingsRevisions(ctx)
		if err != nil || len(revisions) != 0 {
			t.Fatal("read created audit", revisions, err)
		}
		for _, table := range []string{"developer_settings", "developer_settings_revisions"} {
			var count int
			if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
				t.Fatal("startup wrote policy", table, count, err)
			}
		}
		db.Close()
	}
}

func TestDeveloperSettingsAuthorizationAtomicRevisionAndAudit(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	zero, mode, short, details := 0, "ahead_of_time", "short", false
	patch := domain.DeveloperSettingsPatch{Revision: 1, PrepareStories: &mode, PreparationDepth: &zero, StoryLength: &short, ShowStoryDetails: &details}
	listener, err := service.CreateAccount(ctx, "developer-listener", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"", listener.AccountID} {
		if _, err := db.SaveDeveloperSettings(ctx, patch, actor, false, *clock); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("non-admin saved", actor, err)
		}
	}
	if _, err := db.SaveDeveloperSettings(ctx, patch, listener.AccountID, true, *clock); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("trusted-local flag bypassed account authority", err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.SaveDeveloperSettings(ctx, patch, admin.AccountID, false, *clock)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	accepted, conflicted := 0, 0
	for err := range results {
		if err == nil {
			accepted++
		} else if errors.Is(err, ErrConflict) {
			conflicted++
		} else {
			t.Fatal(err)
		}
	}
	if accepted != 1 || conflicted != 1 {
		t.Fatal("concurrent saves overwrote one another", accepted, conflicted)
	}
	value, err := db.DeveloperSettings(ctx)
	if err != nil || value.Revision != 2 || value.PrepareStories != mode || value.PreparationDepth != 0 || value.StoryLength != short || value.ShowStoryDetails {
		t.Fatal("save lost fields", value, err)
	}
	patch.Revision = 2
	unchanged, err := db.SaveDeveloperSettings(ctx, patch, admin.AccountID, false, clock.Add(time.Hour))
	if err != nil || unchanged != value {
		t.Fatal("no-op advanced revision", unchanged, err)
	}
	history, err := db.DeveloperSettingsRevisions(ctx)
	if err != nil || len(history) != 1 || history[0].DeveloperSettings != value || history[0].ActorID != admin.AccountID || history[0].Action != "update" || history[0].Result != "success" {
		t.Fatal("audit lost accepted snapshot", history, err)
	}
	if _, err := db.db.ExecContext(ctx, "UPDATE accounts SET role='listener' WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveDeveloperSettings(ctx, patch, admin.AccountID, false, *clock); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("demoted admin saved no-op", err)
	}
}

func TestDeveloperSettingsValidationPatchPersistenceAndAuditRollback(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "settings.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	for _, patch := range []domain.DeveloperSettingsPatch{
		{Revision: 1, PrepareStories: developerValue("bad")}, {Revision: 1, StoryLength: developerValue("bad")},
		{Revision: 1, PreparationDepth: developerValue(-1)}, {Revision: 1, PreparationDepth: developerValue(3)},
	} {
		if _, err := db.SaveDeveloperSettings(ctx, patch, "", true, now); !errors.Is(err, auth.ErrInvalidInput) {
			t.Fatal("invalid policy accepted", patch, err)
		}
	}
	patch := domain.DeveloperSettingsPatch{Revision: 1, PreparationDepth: developerValue(0)}
	if _, err := db.db.ExecContext(ctx, `CREATE TRIGGER reject_developer_audit BEFORE INSERT ON developer_settings_revisions BEGIN SELECT RAISE(ABORT,'fixture audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveDeveloperSettings(ctx, patch, "", true, now); err == nil {
		t.Fatal("policy saved without audit")
	}
	initial, _ := db.DeveloperSettings(ctx)
	if initial != domain.DefaultDeveloperSettings() {
		t.Fatal("audit failure partially saved", initial)
	}
	if _, err := db.db.ExecContext(ctx, "DROP TRIGGER reject_developer_audit"); err != nil {
		t.Fatal(err)
	}
	value, err := db.SaveDeveloperSettings(ctx, patch, "", true, now)
	if err != nil || value.PreparationDepth != 0 || value.PrepareStories != "on_play" || value.StoryLength != "normal" || !value.ShowStoryDetails {
		t.Fatal("partial save lost defaults", value, err)
	}
	db.Close()
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := db.DeveloperSettings(ctx)
	if err != nil || persisted != value {
		t.Fatal("reopen lost setting", persisted, value, err)
	}
	history, err := db.DeveloperSettingsRevisions(ctx)
	if err != nil || len(history) != 1 || history[0].ActorID != "local-admin" {
		t.Fatal("audit lost local actor", history, err)
	}
}

func developerValue[T any](value T) *T { return &value }

func TestCatalogRefreshLimitEvolvesExistingDeveloperJSONWithoutStartupWrites(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-settings.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := `{"revision":7,"prepare_stories":"ahead_of_time","preparation_depth":0,"story_length":"short","show_story_details":false}`
	if _, err := db.db.ExecContext(ctx, "INSERT INTO developer_settings(id,revision,data) VALUES(1,7,?)", legacy); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	value, err := db.DeveloperSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["catalog_refresh_seconds"] != float64(120) || value.Revision != 7 || value.PreparationDepth != 0 || value.ShowStoryDetails {
		t.Fatal("legacy defaults lost fields", string(raw))
	}
	var stored string
	if err := db.db.QueryRowContext(ctx, "SELECT data FROM developer_settings WHERE id=1").Scan(&stored); err != nil || stored != legacy {
		t.Fatal("startup rewrote existing row", stored, err)
	}
	var patch domain.DeveloperSettingsPatch
	if err := json.Unmarshal([]byte(`{"revision":7,"catalog_refresh_seconds":180}`), &patch); err != nil {
		t.Fatal(err)
	}
	saved, err := db.SaveDeveloperSettings(ctx, patch, "", true, time.Now())
	if err != nil || saved.Revision != 8 {
		t.Fatal("limit did not save", saved, err)
	}
	history, err := db.DeveloperSettingsRevisions(ctx)
	if err != nil || len(history) != 1 || history[0].DeveloperSettings != saved {
		t.Fatal("limit audit lost", history, err)
	}
	db.Close()
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := db.DeveloperSettings(ctx)
	if err != nil || persisted != saved {
		t.Fatal("limit lost on reopen", persisted, err)
	}
}
