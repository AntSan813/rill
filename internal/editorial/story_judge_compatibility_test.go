package editorial

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

// This probe can also be built before/after a judge upgrade and pointed at the
// same fixture DB, exercising the actual overlapping binaries in both orders.
func TestStoryJudgeCacheCompatibilityProbe(t *testing.T) {
	ctx := context.Background()
	path := os.Getenv("RILL_JUDGE_COMPAT_DB")
	if path == "" {
		path = filepath.Join(t.TempDir(), "overlap.sqlite")
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	channel := domain.DefaultChannel()
	channel.Brief = "Government and electoral decisions."
	channel, err = db.EnsureChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	_, err = db.Import(ctx, []domain.Article{
		{ID: "policy-report", Title: "Court rules on the election law", Publisher: "Fixture Wire", URL: "https://fixture.invalid/policy", Excerpt: "The court issued a ruling.", PublishedAt: at, RetrievedAt: at},
		{ID: "politics-report", Title: "A party announces its candidate", Publisher: "Fixture Wire", URL: "https://fixture.invalid/politics", Excerpt: "The party named its candidate.", PublishedAt: at, RetrievedAt: at},
	}, at)
	if err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 2 {
		t.Fatal("fixture stories", len(stories), err)
	}
	provider := providers.Info{Name: "fixture", Model: "overlap", Namespace: "judge-compatibility"}
	for _, story := range stories {
		key, evidence, brief := storyJudgmentIdentity(channel, story, provider)
		value, err := db.StoryJudgment(ctx, key)
		if err == nil {
			if value.CacheKey != key || value.PromptVersion != StoryJudgePromptVersion {
				t.Fatal("wrong cached contract", value)
			}
			if claimed, err := db.ClaimStoryJudgment(ctx, channel, story.ID, key, "", false); err != nil || claimed {
				t.Fatal("cache reuse allowed another paid claim", claimed, err)
			}
			t.Log("reused", StoryJudgePromptVersion, key)
			continue
		}
		if err != store.ErrNotFound {
			t.Fatal(err)
		}
		kind := "policy"
		if story.Title == "A party announces its candidate" {
			kind = "politics"
		}
		if StoryJudgePromptVersion == "station-story-judge-v5" {
			kind = "news"
		}
		value = domain.StoryJudgment{Fit: true, Weight: "segment", Kind: kind, Reason: "A substantive reported decision.", CacheKey: key, EvidenceHash: evidence, BriefHash: brief, PromptVersion: StoryJudgePromptVersion, Provider: provider.Name, Model: provider.Model, At: at}
		claimed, err := db.ClaimStoryJudgment(ctx, channel, story.ID, key, "", false)
		if err != nil || !claimed {
			t.Fatal("cannot claim fixture", claimed, err)
		}
		if err := db.SaveStoryJudgment(ctx, channel, story.ID, "", false, value); err != nil {
			t.Fatal(err)
		}
		t.Log("saved", StoryJudgePromptVersion, kind, key)
	}
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	rows, err := raw.Query("SELECT cache_key,station_id,story_id,data FROM story_judgments WHERE state='succeeded' ORDER BY cache_key")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var key, station, story, data string
		if err := rows.Scan(&key, &station, &story, &data); err != nil {
			t.Fatal(err)
		}
		var wire domain.StoryJudgment
		if err := json.Unmarshal([]byte(data), &wire); err != nil {
			t.Fatal("stored other-version judgment did not decode", err)
		}
		read, err := db.StoryJudgment(ctx, key)
		if err != nil || domain.JSONHash(read) != domain.JSONHash(wire) || read.Importance() != .65 || station != channel.ID {
			t.Fatal("stored judgment changed on read", key, read, err)
		}
		if claimed, err := db.ClaimStoryJudgment(ctx, channel, story, key, "", false); err != nil || claimed {
			t.Fatal("other-version cache claim overwritten", claimed, err)
		}
		var after string
		if err := raw.QueryRow("SELECT data FROM story_judgments WHERE cache_key=?", key).Scan(&after); err != nil || after != data {
			t.Fatal("stored bytes rewritten", key, err)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := 2
	if expected := os.Getenv("RILL_JUDGE_COMPAT_EXPECT_ROWS"); expected != "" {
		want, err = strconv.Atoi(expected)
		if err != nil {
			t.Fatal(err)
		}
	}
	if count != want {
		t.Fatalf("stored judgments: got %d, want %d", count, want)
	}
}
