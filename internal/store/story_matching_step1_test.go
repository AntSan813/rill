package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
)

func matchingStep1Operation(station string) usage.Operation {
	return usage.Operation{
		Provider: "fixture", Model: "matching-model", Namespace: "fixture-endpoint",
		StationID: station, ResourceID: "matching-report", Stage: "story_matching",
		RequestTokens: &usage.Tokens{Output: 1},
	}
}

func configureMatchingStep1Pricing(t *testing.T, db *Store) {
	t.Helper()
	settings, err := db.PricingSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings.Rates = []usage.Rate{{Provider: "fixture", Model: "matching-model", Namespace: "fixture-endpoint", InputPerMillion: "1", OutputPerMillion: "1", Source: "local matching fixture"}}
	if _, err = db.SavePricing(context.Background(), settings, settings.Version); err != nil {
		t.Fatal(err)
	}
}

func TestStoryMatchingWeeklyAttemptsUseSharedBudgetAndKeepStationAudit(t *testing.T) {
	db, owned, account, at := tokenFixture(t)
	ctx := context.Background()
	if _, err := db.EnsureChannel(ctx, domain.DefaultChannel()); err != nil {
		t.Fatal(err)
	}
	configureMatchingStep1Pricing(t, db)
	zero := usage.MicroUSD(0)
	policy, err := db.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Stopped = false
	policy.Limits = &usage.ProductionLimits{
		ConcurrentAttempts: 4, ConcurrentJobs: 4,
		Payers: []usage.PayerAllowance{
			{PayerID: "platform", BudgetMicroUSD: &zero, ConcurrentAttempts: 2, ConcurrentJobs: 2},
			{PayerID: account.AccountID, BudgetMicroUSD: &zero, ConcurrentAttempts: 2, ConcurrentJobs: 2},
		},
	}
	policy.Weekly = &usage.WeeklyLimits{
		Timezone: "UTC", DefaultStationMicroUSD: 0, SharedMicroUSD: 2,
		Stations: []usage.WeeklyStationLimit{
			{StationID: domain.DefaultChannel().ID, AdminMicroUSD: 0},
			{StationID: owned.ID, AdminMicroUSD: 0, OwnerMicroUSD: &zero},
		},
	}
	if _, err = db.SaveProductionPolicyAt(ctx, policy, policy.Version, at); err != nil {
		t.Fatal(err)
	}

	for _, origin := range []struct{ station, payer string }{
		{domain.DefaultChannel().ID, "platform"},
		{owned.ID, account.AccountID},
	} {
		event, reserveErr := db.ReserveAttempt(ctx, matchingStep1Operation(origin.station), 1, at, true, usage.Running{})
		if reserveErr != nil {
			t.Fatalf("shared story matching for %s was charged to station/owner limits: %v", origin.station, reserveErr)
		}
		if event.StationID != origin.station || event.Stage != "story_matching" || event.Admission == nil || event.Admission.PayerID != origin.payer {
			t.Fatalf("matching lost persisted payer or station audit identity: %+v", event)
		}
	}
	state, err := db.AdmissionState(usage.WithScope(ctx, owned.ID, "matching-report", "story_matching"), owned.ID, at, true)
	if err != nil || state.PayerID != account.AccountID || state.SharedUsed != 2 || state.StationUsed != 0 {
		t.Fatalf("matching did not consume only the shared pool: %+v %v", state, err)
	}
	_, err = db.ReserveAttempt(ctx, matchingStep1Operation(owned.ID), 2, at, true, usage.Running{})
	var blocked *usage.AdmissionError
	if !errors.As(err, &blocked) || blocked.Code != "shared_budget_exhausted" {
		t.Fatalf("next matching call did not block on the shared allowance: %v", err)
	}
}

func TestStoryMatchingSharedFundingStillRequiresOwnerProductionAccess(t *testing.T) {
	db, _, _, at := tokenFixture(t)
	account := auth.Account{Principal: auth.Principal{AccountID: "free-owner-account", ListenerID: "free-owner-listener", Handle: "free-owner", Role: "listener"}, Active: true, Status: "active", BaseTier: plans.Free, CreatedAt: at}
	if err := db.CreateAccount(context.Background(), account); err != nil {
		t.Fatal(err)
	}
	owned := domain.DefaultChannel()
	owned.ID, owned.OwnerID, owned.Visibility = "free-owner-station", account.ListenerID, "private"
	if _, err := db.EnsureChannel(context.Background(), owned); err != nil {
		t.Fatal(err)
	}
	ctx := usage.WithScope(context.Background(), owned.ID, "matching-report", "story_matching")
	_, err := db.AdmissionState(ctx, owned.ID, at, true)
	var blocked *usage.AdmissionError
	if !errors.As(err, &blocked) || blocked.Code != "plan_required" {
		t.Fatalf("shared matching bypassed current owner access: %v", err)
	}
}

func TestStoryMatchEvidenceRefreshIsBoundedAndPreservesFirstAttempt(t *testing.T) {
	db, _, _, at := tokenFixture(t)
	ctx := context.Background()
	firstAttempt := at.Add(-time.Hour)
	decision := domain.StoryMatchDecision{ArticleID: "refresh-report", EvidenceKey: "evidence-0", StationID: "creator-station", Status: "pending", At: at, FirstAttemptAt: firstAttempt, Attempts: 1}
	if claimed, err := db.ClaimStoryMatch(ctx, decision); err != nil || !claimed {
		t.Fatal("initial matching claim failed", claimed, err)
	}
	for changes := 1; changes <= domain.StoryMatchEvidenceRefreshLimit; changes++ {
		decision.EvidenceKey = fmt.Sprintf("evidence-%d", changes)
		decision.EvidenceChanges = changes
		decision.Attempts = changes + 1
		if claimed, err := db.ClaimStoryMatch(ctx, decision); err != nil || !claimed {
			t.Fatalf("allowed evidence refresh %d was rejected: %v %v", changes, claimed, err)
		}
		saved, err := db.StoryMatchDecision(ctx, decision.ArticleID)
		if err != nil || saved.Attempts != decision.Attempts || saved.EvidenceChanges != changes || !saved.FirstAttemptAt.Equal(firstAttempt) {
			t.Fatalf("refresh lost retry lineage: %+v %v", saved, err)
		}
	}
	decision.EvidenceChanges = domain.StoryMatchEvidenceRefreshLimit + 1
	decision.EvidenceKey = fmt.Sprintf("evidence-%d", decision.EvidenceChanges)
	decision.Attempts = decision.EvidenceChanges + 1
	if claimed, err := db.ClaimStoryMatch(ctx, decision); err != nil || claimed {
		t.Fatalf("evidence refresh exceeded its change cap: %v %v", claimed, err)
	}
}

func TestStoryMatchEvidenceRefreshOnlyAllowsRetryableOrAppliedDecisions(t *testing.T) {
	for _, status := range []string{"none", "low_confidence", "failed-permanent"} {
		t.Run(status, func(t *testing.T) {
			db, _, _, at := tokenFixture(t)
			ctx := context.Background()
			decision := domain.StoryMatchDecision{ArticleID: "terminal-" + status, EvidenceKey: "evidence-0", StationID: "creator-station", Status: "pending", At: at, Attempts: 1}
			if claimed, err := db.ClaimStoryMatch(ctx, decision); err != nil || !claimed {
				t.Fatal("initial claim failed", claimed, err)
			}
			terminal := decision
			terminal.Status = status
			if status == "failed-permanent" {
				terminal.Status, terminal.Failure = "failed", "invalid_output"
			}
			if err := db.FinishStoryMatch(ctx, terminal); err != nil {
				t.Fatal("terminal matching result did not settle", err)
			}
			refresh := decision
			refresh.EvidenceKey, refresh.EvidenceChanges, refresh.Attempts = "evidence-1", 1, 2
			if claimed, err := db.ClaimStoryMatch(ctx, refresh); err != nil || claimed {
				t.Fatalf("terminal %s result accepted changed evidence: %v %v", status, claimed, err)
			}
		})
	}
	for _, failure := range []string{"transient", "pacing"} {
		t.Run("retryable-"+failure, func(t *testing.T) {
			db, _, _, at := tokenFixture(t)
			ctx := context.Background()
			decision := domain.StoryMatchDecision{ArticleID: "retryable-" + failure, EvidenceKey: "evidence-0", StationID: "creator-station", Status: "pending", At: at, Attempts: 1}
			if claimed, err := db.ClaimStoryMatch(ctx, decision); err != nil || !claimed {
				t.Fatal("initial claim failed", claimed, err)
			}
			failed := decision
			failed.Status, failed.Failure = "failed", failure
			if err := db.FinishStoryMatch(ctx, failed); err != nil {
				t.Fatal("retryable matching result did not settle", err)
			}
			refresh := decision
			refresh.EvidenceKey, refresh.EvidenceChanges, refresh.Attempts = "evidence-1", 1, 2
			if claimed, err := db.ClaimStoryMatch(ctx, refresh); err != nil || !claimed {
				t.Fatalf("retryable %s result rejected changed evidence: %v %v", failure, claimed, err)
			}
		})
	}
}

func TestStoryMatchFinishWithSameTimestampCannotOverwriteRefreshedEvidence(t *testing.T) {
	db, _, _, at := tokenFixture(t)
	ctx := context.Background()
	old := domain.StoryMatchDecision{ArticleID: "same-time-report", EvidenceKey: "old-evidence", StationID: "creator-station", Status: "pending", At: at, Attempts: 1}
	if claimed, err := db.ClaimStoryMatch(ctx, old); err != nil || !claimed {
		t.Fatal("initial claim failed", claimed, err)
	}
	refreshed := old
	refreshed.EvidenceKey, refreshed.EvidenceChanges, refreshed.Attempts = "new-evidence", 1, 2
	if claimed, err := db.ClaimStoryMatch(ctx, refreshed); err != nil || !claimed {
		t.Fatal("same-time evidence refresh failed", claimed, err)
	}
	old.Status, old.StoryID = "matched", "stale-story"
	if err := db.FinishStoryMatch(ctx, old); err != nil {
		t.Fatal("stale finish failed", err)
	}
	saved, err := db.StoryMatchDecision(ctx, old.ArticleID)
	if err != nil || saved.EvidenceKey != "new-evidence" || saved.Status != "pending" || saved.StoryID != "" {
		t.Fatalf("old result overwrote refreshed receipt sharing its timestamp: %+v %v", saved, err)
	}
}

func TestAttachedStoryMatchCannotBeClaimedForEvidenceRefresh(t *testing.T) {
	db, _, _, at := tokenFixture(t)
	ctx := context.Background()
	report, err := domain.NormalizeArticle(domain.Article{URL: "https://matching.example/attached", Publisher: "Fixture", Title: "A Nighthawk report", Excerpt: "Nighthawk robotics report", PublishedAt: at}, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Import(ctx, []domain.Article{report}, at); err != nil {
		t.Fatal(err)
	}
	var storyID string
	if err = db.db.QueryRowContext(ctx, "SELECT story_id FROM story_reports WHERE report_id=?", report.ID).Scan(&storyID); err != nil {
		t.Fatal(err)
	}
	decision := domain.StoryMatchDecision{ArticleID: report.ID, EvidenceKey: "old-evidence", AcquisitionScope: report.AcquisitionScope, StationID: "creator-station", CandidateIDs: []string{storyID}, Status: "pending", At: at, Attempts: 1}
	if claimed, claimErr := db.ClaimStoryMatch(ctx, decision); claimErr != nil || !claimed {
		t.Fatal("initial claim failed", claimed, claimErr)
	}
	decision.Status, decision.StoryID = "matched", storyID
	if err = db.replaceStoryMatch(ctx, decision); err != nil {
		t.Fatal(err)
	}
	decision.EvidenceKey, decision.EvidenceChanges, decision.Attempts, decision.Status = "new-evidence", 1, 2, "pending"
	if claimed, claimErr := db.ClaimStoryMatch(ctx, decision); claimErr != nil || claimed {
		t.Fatalf("already attached match was reopened for evidence refresh: %v %v", claimed, claimErr)
	}
}

func TestCanRefreshEvidenceStatusAndLimit(t *testing.T) {
	for _, test := range []struct {
		status, failure string
		changes         int
		want            bool
	}{
		{"pending", "", 0, true}, {"deferred", "", domain.StoryMatchEvidenceRefreshLimit - 1, true}, {"matched", "", 1, true},
		{"failed", "transient", 0, true}, {"failed", "pacing", 0, true},
		{"none", "", 0, false}, {"low_confidence", "", 0, false},
		{"failed", "invalid_output", 0, false}, {"deferred", "", domain.StoryMatchEvidenceRefreshLimit, false},
	} {
		decision := domain.StoryMatchDecision{Status: test.status, Failure: test.failure, EvidenceChanges: test.changes}
		if got := decision.CanRefreshEvidence(); got != test.want {
			t.Errorf("CanRefreshEvidence(%+v) = %v, want %v", decision, got, test.want)
		}
	}
}
