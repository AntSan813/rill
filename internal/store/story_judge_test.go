package store_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestStoryJudgmentsPersistWithoutRewritingExistingSchemaOrRows(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "judge.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Import(ctx, []domain.Article{article("https://example.com/one", "Atlas releases a model")}, now); err != nil {
		t.Fatal(err)
	}
	all, _ := db.Stories(ctx)
	story := all[0]
	claimed, err := db.ClaimStoryJudgment(ctx, channel, story.ID, "exact-judgment", "", false)
	if err != nil || !claimed {
		t.Fatal("could not claim", claimed, err)
	}
	if claimed, err = db.ClaimStoryJudgment(ctx, channel, story.ID, "exact-judgment", "", false); err != nil || claimed {
		t.Fatal("same judgment allowed duplicate spend", claimed, err)
	}
	value := domain.StoryJudgment{Fit: true, Weight: "mention", Kind: "tips", Reason: "A short useful explanation.", CacheKey: "exact-judgment", Model: "fake-model", PromptVersion: "fixture-v1", At: now}
	if err = db.SaveStoryJudgment(ctx, channel, story.ID, "", false, value); err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	snapshot := func() map[string]string {
		result := map[string]string{}
		rows, err := raw.Query("SELECT name,sql FROM sqlite_master WHERE type='table' ORDER BY name")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var name, definition string
			if err := rows.Scan(&name, &definition); err != nil {
				t.Fatal(err)
			}
			result["schema:"+name] = definition
		}
		rows.Close()
		for _, table := range []string{"channels", "stories", "production_policy"} {
			rows, err := raw.Query("SELECT data FROM " + table + " ORDER BY rowid")
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var data string
				rows.Scan(&data)
				result["rows:"+table] += data
			}
			rows.Close()
		}
		return result
	}
	before := snapshot()
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after := snapshot()
	if domain.JSONHash(before) != domain.JSONHash(after) {
		t.Fatal("reopen changed existing table SQL or stored rows")
	}
	read, err := reopened.StoryJudgment(ctx, "exact-judgment")
	if err != nil || domain.JSONHash(read) != domain.JSONHash(value) {
		t.Fatal("cached judgment lost", read, err)
	}
	if claimed, err = reopened.ClaimStoryJudgment(ctx, channel, story.ID, "exact-judgment", "", false); err != nil || claimed {
		t.Fatal("restart allowed another judgment", claimed, err)
	}
}

func TestStoryJudgmentRejectsStaleSettingsAndSwitchOff(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	channel, _ := db.EnsureChannel(ctx, domain.DefaultChannel())
	db.Import(ctx, []domain.Article{article("https://example.com/one", "Atlas releases a model")}, now)
	stories, _ := db.Stories(ctx)
	saved, err := db.SaveChannel(ctx, channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ClaimStoryJudgment(ctx, channel, stories[0].ID, "stale-key", "", false); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale dispatch admitted", err)
	}
	policy, _ := db.ProductionPolicy(ctx)
	off := false
	policy.AIStoryJudge = &off
	if _, err = db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	if claimed, err := db.ClaimStoryJudgment(ctx, saved, stories[0].ID, "off-key", "", false); err != nil || claimed {
		t.Fatal("disabled judge admitted", claimed, err)
	}
}

func TestStoryJudgeChargedReceiptCannotBeReleased(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	channel, _ := db.EnsureChannel(ctx, domain.DefaultChannel())
	db.Import(ctx, []domain.Article{article("https://example.com/paid", "Atlas releases a model")}, now)
	all, _ := db.Stories(ctx)
	claimed, err := db.ClaimStoryJudgment(ctx, channel, all[0].ID, "paid-key", "", false)
	if err != nil || !claimed {
		t.Fatal(err)
	}
	if err = db.RecordUsage(ctx, usage.Event{Operation: usage.Operation{StationID: channel.ID, ResourceID: all[0].ID, Stage: "story_judge"}, At: now, Outcome: "unknown"}); err != nil {
		t.Fatal(err)
	}
	if err = db.ReleaseUnchargedStoryJudgment(ctx, "paid-key", channel.ID, all[0].ID); err != nil {
		t.Fatal(err)
	}
	if claimed, err = db.ClaimStoryJudgment(ctx, channel, all[0].ID, "paid-key", "", false); err != nil || claimed {
		t.Fatal("dispatched unknown attempt receipt released", claimed, err)
	}
}
