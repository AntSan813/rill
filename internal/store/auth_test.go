package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

func TestAccountAdditionsPreserveLegacyIdentityAndStoreOnlyHashes(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "legacy.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "legacy-station", "legacy-browser", "private"
	if _, err := db.CreateChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(ctx, []domain.Article{{URL: "https://example.com/legacy", Publisher: "Example", Title: "Historical public reporting", Excerpt: "Historical text.", PublishedAt: now.Add(-time.Hour)}}, now); err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(ctx)
	segment := domain.Segment{ID: "legacy-segment", ChannelID: channel.ID, CacheKey: "legacy-key", StoryID: stories[0].ID, StoryVersion: stories[0].Version}
	show := domain.Show{ID: "legacy-show", ChannelID: channel.ID, CreatedAt: now, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: segment.StoryID}}}
	if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkHeard(ctx, "legacy-browser", segment.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := db.ensureAuthSchema(ctx); err != nil {
		t.Fatal(err)
	}
	service := &auth.Service{Repository: db, Now: func() time.Time { return now }}
	newAccount, err := service.CreateAccount(ctx, "new-account", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	if history, _ := db.History(ctx, newAccount.ListenerID); len(history) != 0 {
		t.Fatal("new account acquired legacy listening history")
	}
	oldChannel, _ := db.Channel(ctx, channel.ID)
	oldHistory, _ := db.History(ctx, "legacy-browser")
	if oldChannel.OwnerID != "legacy-browser" || len(oldHistory) != 1 || oldHistory[0].SegmentID != segment.ID {
		t.Fatal("account schema rewrote legacy station/history")
	}
	linked, err := service.CreateAccount(ctx, "verified-owner", "listener", "legacy-browser")
	if err != nil || linked.ListenerID != "legacy-browser" {
		t.Fatal("explicit verified mapping failed", err)
	}
	if _, err := service.CreateAccount(ctx, "second-claim", "listener", "legacy-browser"); err == nil {
		t.Fatal("legacy identity was linked to two accounts")
	}
	code, _, err := service.IssueCode(ctx, linked.AccountID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var codeHash string
	if err := db.db.QueryRowContext(ctx, "SELECT code_hash FROM account_login_codes WHERE account_id=?", linked.AccountID).Scan(&codeHash); err != nil || codeHash != auth.HashSecret(code) || codeHash == code {
		t.Fatal("login code was not stored only as a hash", err)
	}
	_, cookie, err := service.Exchange(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	var sessionHash string
	if err := db.db.QueryRowContext(ctx, "SELECT session_hash FROM account_sessions WHERE account_id=?", linked.AccountID).Scan(&sessionHash); err != nil || sessionHash != auth.HashSecret(cookie.Value) || sessionHash == cookie.Value {
		t.Fatal("session token was not stored only as a hash", err)
	}
}
