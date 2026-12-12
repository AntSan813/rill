package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
)

func generationStoreInput(t *testing.T) (*Store, domain.Channel, auth.Account, domain.StoryDocument, time.Time, context.Context) {
	t.Helper()
	db, station, account, at := tokenFixture(t)
	ctx := auth.WithPrincipal(context.Background(), account.Principal)
	document, err := db.CreateStoryDocument(ctx, account.ListenerID, account.ListenerID, false, StoryDocumentCreateRequest{OriginStationID: station.ID, ExternalID: "one-authored-story", RequestID: "create-one", Content: domain.StoryDocumentContent{Title: "Owner's exact context", Markdown: "The supplied document describes a limited experiment.", Audience: "community"}}, at)
	if err != nil {
		t.Fatal(err)
	}
	return db, station, account, document, at, ctx
}

func TestCreatorGenerationGrantAccountAndCredentialEpochFencesBeforeChargeAndSave(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*testing.T, *Store, auth.Account, time.Time)
		later  time.Duration
		plan   bool
	}{
		{"grant_expired", func(t *testing.T, db *Store, account auth.Account, at time.Time) {
			if _, err := db.db.Exec("UPDATE accounts SET base_tier='free' WHERE id=?", account.AccountID); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.Exec(`INSERT INTO account_grants(id,account_id,tier,starts_at,expires_at,revision) VALUES('timed-creator',?,'creator',?,?,1)`, account.AccountID, at.Format(sqlTimeLayout), at.Add(time.Hour).Format(sqlTimeLayout)); err != nil {
				t.Fatal(err)
			}
		}, time.Hour, true},
		{"grant_revoked", func(t *testing.T, db *Store, account auth.Account, at time.Time) {
			if _, err := db.db.Exec("UPDATE accounts SET base_tier='free' WHERE id=?", account.AccountID); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.Exec(`INSERT INTO account_grants(id,account_id,tier,starts_at,expires_at,revoked_at,revision) VALUES('revoked-creator',?,'creator',?,?,?,2)`, account.AccountID, at.Format(sqlTimeLayout), at.Add(time.Hour).Format(sqlTimeLayout), at.Format(sqlTimeLayout)); err != nil {
				t.Fatal(err)
			}
		}, time.Minute, true},
		{"account_suspended", func(t *testing.T, db *Store, account auth.Account, at time.Time) {
			if err := db.RevokeAccount(context.Background(), account.AccountID, at); err != nil {
				t.Fatal(err)
			}
		}, time.Minute, false},
		{"password_recovery_epoch", func(t *testing.T, db *Store, account auth.Account, at time.Time) {
			if _, err := db.db.Exec("UPDATE accounts SET credential_version=credential_version+1 WHERE id=?", account.AccountID); err != nil {
				t.Fatal(err)
			}
		}, time.Minute, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, station, account, doc, at, ctx := generationStoreInput(t)
			limits := &usage.ProductionLimits{PeriodStart: at.Add(-time.Hour), PeriodEnd: at.Add(48 * time.Hour), BudgetMicroUSD: testBudget(12000000), ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: account.AccountID, BudgetMicroUSD: testBudget(12000000), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
			if _, err := db.SaveProductionPolicy(ctx, usage.ProductionPolicy{Limits: limits}, 1); err != nil {
				t.Fatal(err)
			}
			input, _, err := db.StartCreatorGeneration(ctx, station.ID, account.ListenerID, domain.CreatorGenerationRequest{RequestID: "guard-exact", DocumentID: doc.ID, DocumentRevision: 1, SettingsVersion: station.SettingsVersion}, at)
			if err != nil {
				t.Fatal(err)
			}
			jobCtx := auth.WithCreatorGeneration(ctx, input.Scope)
			test.change(t, db, account, at)
			op := usage.Operation{Provider: "fixture", Model: "fixture-model", Namespace: "fixture-endpoint", StationID: station.ID, Stage: "dialogue"}
			_, err = db.ReserveAttempt(jobCtx, op, 1, at.Add(test.later), true, usage.Running{})
			if test.plan {
				if blocked, ok := usage.Blocked(err); !ok || blocked.Code != "plan_required" {
					t.Fatal("grant loss allowed another charge", err)
				}
			} else if !errors.Is(err, ErrCreatorCredential) {
				t.Fatal("account/epoch loss allowed another charge", err)
			}
			var charged int
			if err := db.db.QueryRow("SELECT count(*) FROM usage_events").Scan(&charged); err != nil || charged != 0 {
				t.Fatal("denied dispatch persisted a provider charge", err)
			}
			_, err = db.CompleteCreatorGeneration(jobCtx, station.ID, input.Generation.ID, domain.CreatorContent{}, domain.ProviderInfo{Mode: "generated"}, at.Add(test.later))
			if err == nil {
				t.Fatal("access loss saved generated work")
			}
			var drafts int
			if err := db.db.QueryRow("SELECT count(*) FROM creator_drafts").Scan(&drafts); err != nil || drafts != 0 {
				t.Fatal("access-loss result created a draft", err)
			}
		})
	}
}

func TestCreatorGenerationStoreReceiptPublicationAndEditInvalidatesApproval(t *testing.T) {
	db, station, account, doc, at, ctx := generationStoreInput(t)
	request := domain.CreatorGenerationRequest{RequestID: "generate-once", DocumentID: doc.ID, DocumentRevision: 1, SettingsVersion: station.SettingsVersion}
	input, started, err := db.StartCreatorGeneration(ctx, station.ID, account.ListenerID, request, at)
	if err != nil || !started {
		t.Fatal("generation claim failed", err)
	}
	jobCtx := auth.WithCreatorGeneration(ctx, input.Scope)
	updated := doc.Content
	updated.Markdown = "A later mutable revision must not change the input."
	if _, err := db.SaveStoryDocument(ctx, account.ListenerID, doc.ID, account.ListenerID, false, StoryDocumentSaveRequest{Revision: 1, RequestID: "later-doc", Content: updated}, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	content := domain.CreatorContent{Title: doc.Content.Title, Turns: []domain.Turn{{HostID: station.Hosts[0].ID, Text: "The document describes a limited experiment.", Kind: "fact", SourceIDs: []string{doc.ID}}, {HostID: station.Hosts[1].ID, Text: "Its limitations remain important.", Kind: "commentary", SourceIDs: []string{doc.ID}}}}
	writer := domain.ProviderInfo{Name: "fixture-writer", Model: "local", Mode: "generated"}
	completed, err := db.CompleteCreatorGeneration(jobCtx, station.ID, input.Generation.ID, content, writer, at.Add(2*time.Minute))
	if err != nil || completed.Status != "succeeded" || completed.Draft == nil {
		t.Fatal("generation completion failed", err)
	}
	draft := *completed.Draft
	if draft.Review != "model-reviewed" || draft.SourceReview != "creator-authored-unverified" || draft.Content.StoryReferences[0].Revision != 1 || len(draft.Evidence) != 0 {
		t.Fatal("approval, pinned authored evidence or provenance lost")
	}
	publication, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, account.ListenerID, account.Handle, false, CreatorPublishRequest{Revision: 1, SettingsVersion: station.SettingsVersion, RequestID: "publish-generated", ChangeKind: "style", Audience: "community"}, at.Add(3*time.Minute))
	if err != nil || publication.Segment.Review != "model-reviewed" || publication.Segment.Writer != writer.Name || publication.Publication.SourceReview != "creator-authored-unverified" {
		t.Fatal("publication lost actual generation review/provenance", err)
	}
	if len(publication.Segment.StoryReferences) != 1 || publication.Segment.StoryReferences[0].Markdown != doc.Content.Markdown || publication.Segment.Turns[0].SourceIDs[0] != publication.Segment.StoryReferences[0].ID {
		t.Fatal("document citation did not resolve to exact immutable snapshot")
	}
	content.Turns[0].Text = "The owner deliberately edited this sentence."
	saved, err := db.SaveCreatorDraft(ctx, station.ID, draft.ID, account.ListenerID, false, 1, content, at.Add(4*time.Minute))
	if err != nil || saved.Review == "model-reviewed" {
		t.Fatal("creator edit retained model approval", err)
	}
	retry, fresh, err := db.StartCreatorGeneration(ctx, station.ID, account.ListenerID, request, at.Add(5*time.Minute))
	if err != nil || fresh || retry.Generation.Draft.Revision != 1 || retry.Generation.Draft.Content.Turns[0].Text == saved.Content.Turns[0].Text {
		t.Fatal("exact generation retry changed its immutable original receipt", err)
	}
	current, err := db.CreatorDraft(ctx, station.ID, draft.ID, account.ListenerID, false)
	if err != nil || current.Revision != 2 || current.Content.Turns[0].Text != saved.Content.Turns[0].Text {
		t.Fatal("retry overwrote the current edited draft", err)
	}
	request.DocumentRevision = 2
	if _, _, err := db.StartCreatorGeneration(ctx, station.ID, account.ListenerID, request, at); !errors.Is(err, ErrCreatorGenerationChanged) {
		t.Fatal("changed request ID payload accepted", err)
	}
}

func TestCreatorGenerationSecondOpenPreservesActiveOperationAndStartupRecoveryDoesNotRetry(t *testing.T) {
	db, station, account, doc, at, ctx := generationStoreInput(t)
	var path string
	rows, err := db.db.Query("PRAGMA database_list")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var sequence int
		var name, filename string
		if err = rows.Scan(&sequence, &name, &filename); err != nil {
			t.Fatal(err)
		}
		if name == "main" {
			path = filename
		}
	}
	rows.Close()
	request := domain.CreatorGenerationRequest{RequestID: "interrupted-once", DocumentID: doc.ID, DocumentRevision: 1, SettingsVersion: station.SettingsVersion}
	input, _, err := db.StartCreatorGeneration(ctx, station.ID, account.ListenerID, request, at)
	if err != nil {
		t.Fatal(err)
	}
	operator, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer operator.Close()
	active, err := operator.CreatorGeneration(ctx, station.ID, input.Generation.ID, account.ListenerID, at)
	if err != nil || active.Status != "running" {
		t.Fatal("opening the live database invalidated admitted work", err)
	}
	if err = operator.RecoverCreatorGenerations(ctx, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	input, started, err := db.StartCreatorGeneration(ctx, station.ID, account.ListenerID, request, at.Add(time.Minute))
	if err != nil || started || input.Generation.Status != "failed" || input.Generation.Error.Code != "generation_interrupted" || input.Generation.Draft != nil {
		t.Fatal("startup recovery lost uncertain receipt or implicitly retried work", err)
	}
}

func TestCreatorTokenGenerationPermissionIsExplicitAndOldSchemaMigratesDisabled(t *testing.T) {
	db, station, account, at := tokenFixture(t)
	ctx := context.Background()
	_, old, err := db.IssueCreatorToken(ctx, station.ID, account.AccountID, domain.CreatorTokenRequest{Name: "Original read/write token"}, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.AuthorizeCreatorToken(ctx, station.ID, old, plans.NewProduction, at); !errors.Is(err, ErrCreatorGenerationPermission) {
		t.Fatal("default token silently gained paid authority", err)
	}
	value, paid, err := db.IssueCreatorToken(ctx, station.ID, account.AccountID, domain.CreatorTokenRequest{Name: "Explicit generated draft", AllowGeneration: true}, at)
	if err != nil || !value.AllowGeneration {
		t.Fatal("explicit generation permission not represented", err)
	}
	if _, _, err = db.AuthorizeCreatorToken(ctx, station.ID, paid, plans.NewProduction, at); err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(t.TempDir(), "legacy-tokens.sqlite")
	legacy, err := Open(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	// Empty prototype schema models the precise pre-extension token table.
	if _, err = legacy.db.Exec("DROP TABLE creator_station_tokens"); err != nil {
		t.Fatal(err)
	}
	if _, err = legacy.db.Exec(`CREATE TABLE creator_station_tokens(id TEXT PRIMARY KEY,station_id TEXT NOT NULL,account_id TEXT NOT NULL,credential_version INTEGER NOT NULL,token_hash TEXT UNIQUE NOT NULL,name TEXT NOT NULL,revision INTEGER NOT NULL,created_at TEXT NOT NULL,expires_at TEXT NOT NULL,revoked_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err = legacy.db.Exec(`INSERT INTO creator_station_tokens VALUES('prior','station','account',1,'hash','Existing credential',1,?, ?,NULL)`, at.Format(sqlTimeLayout), at.Add(time.Hour).Format(sqlTimeLayout)); err != nil {
		t.Fatal(err)
	}
	legacy.Close()
	legacy, err = Open(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	var enabled bool
	if err = legacy.db.QueryRow("SELECT allow_generation FROM creator_station_tokens WHERE id='prior'").Scan(&enabled); err != nil || enabled {
		t.Fatal("old token schema migration widened paid privileges", err)
	}
}

func testBudget(value int64) *usage.MicroUSD { amount := usage.MicroUSD(value); return &amount }
