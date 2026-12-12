package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/analytics"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func analyticsPublish(t *testing.T, db *store.Store, station domain.Channel, id string, at time.Time) store.CreatorPublishResult {
	t.Helper()
	draft, err := db.CreateCreatorDraft(context.Background(), domain.CreatorDraft{ID: id, StationID: station.ID, Content: creatorContent()}, station.OwnerID, false, at)
	if err != nil {
		t.Fatal(err)
	}
	value, err := db.PublishCreatorDraft(context.Background(), station.ID, draft.ID, station.OwnerID, "fixture-owner", false, store.CreatorPublishRequest{Revision: draft.Revision, SettingsVersion: station.SettingsVersion, RequestID: id, ChangeKind: "style"}, at)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestAnalyticsStoreReconcilesBoundedPeriodsPinnedCohortsImmutablePerformanceAndCosts(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if err := db.EnsureListenerSchema(ctx, now.AddDate(0, 0, -90)); err != nil {
		t.Fatal(err)
	}
	station := creatorStationFixture(t, db, "analytics-owner")
	published := analyticsPublish(t, db, station, "analytics-publication", now.AddDate(0, 0, -2))
	service := &auth.Service{Repository: db, Now: func() time.Time { return now }}
	accounts := map[string]auth.Account{}
	for _, listener := range []string{"alice", "bob", "qa"} {
		account, err := service.CreateAccount(ctx, "analytics-"+listener, "listener", listener)
		if err != nil {
			t.Fatal(err)
		}
		accounts[listener] = account
	}
	record := func(listener, session string, at time.Time, ms int64) {
		t.Helper()
		input := heartbeat(station.ID, published.Segment.ID, 0, false)
		input.AuthenticatedAccountID = accounts[listener].AccountID
		if _, err := db.RecordListening(ctx, listener, session, input, at); err != nil {
			t.Fatal(err)
		}
		input.ListenedMS, input.Segments[0].ListenedMS = ms, ms
		for range 2 {
			if _, err := db.RecordListening(ctx, listener, session, input, at.Add(time.Duration(ms)*time.Millisecond)); err != nil {
				t.Fatal(err)
			}
		}
	}
	record("bob", "previous-date", now.AddDate(0, 0, -1).Add(-time.Hour), 60000)
	record("bob", "today", now.Add(-time.Hour), 60000)
	record("alice", "self", now.Add(-time.Minute), 5000)
	record("unclaimed", "legacy", now.Add(-time.Minute), 7000)
	if err := db.SetAccountTestTraffic(ctx, accounts["qa"].AccountID, true); err != nil {
		t.Fatal(err)
	}
	record("qa", "pinned-qa", now.Add(-time.Minute), 10000)
	if err := db.SetAccountTestTraffic(ctx, accounts["qa"].AccountID, false); err != nil {
		t.Fatal(err)
	}
	completion := domain.ExactCompletion{CompletionID: "analytics-completion", StationID: station.ID, PublicationID: published.Publication.ID, SegmentID: published.Segment.ID, Coverage: published.Publication.Coverage(), AuthenticatedAccountID: accounts["bob"].AccountID}
	for range 2 {
		if _, err := db.CompletePublication(ctx, "bob", "bob", false, completion, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.SubmitFeedback(ctx, station.ID, "account:"+accounts["bob"].AccountID, "bob", false, domain.FeedbackInput{RequestID: "analytics-report", SegmentID: published.Segment.ID, Category: "audio", Text: "PRIVATE FEEDBACK DESCRIPTION"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.WithdrawPublication(ctx, station.ID, published.Publication.ID, "alice", false, now); err != nil {
		t.Fatal(err)
	}
	for _, days := range []int{7, 30, 90} {
		value, err := db.OwnerAnalytics(ctx, station.ID, "alice", false, days, now)
		if err != nil || value.AuthenticatedListeners != 1 || value.ReturningListeners != 1 || value.ListenedMS != 120000 || value.ListeningMinutes != 2 || value.PublishedTreatments == nil || *value.PublishedTreatments != 1 || value.AudienceAttributionComplete || len(value.Daily) != days || value.Feedback.Reports != 1 || len(value.Publications) != 1 {
			t.Fatal("bounded owner aggregate", value, err)
		}
		if value.Publications[0].Title != published.Segment.Title || value.Publications[0].ListenedMS != value.ListenedMS || value.Publications[0].CompletedOccurrences != 1 || value.Publications[0].FeedbackReports != 1 {
			t.Fatal("exact immutable performance", value)
		}
		var dailyMS int64
		for _, day := range value.Daily {
			dailyMS += day.ListenedMS
		}
		data, _ := json.Marshal(value)
		if dailyMS != value.ListenedMS || !value.AsOf.Equal(now) || strings.Contains(string(data), "PRIVATE AUTHOR CONTEXT") || strings.Contains(string(data), "PRIVATE FEEDBACK DESCRIPTION") || strings.Contains(string(data), accounts["bob"].AccountID) {
			t.Fatal("daily reconciliation/privacy", value)
		}
	}
	if _, err := db.OwnerAnalytics(ctx, station.ID, "bob", false, 7, now); !errors.Is(err, store.ErrOwnerRequired) {
		t.Fatal("visible station exposed owner aggregate", err)
	}
	if _, err := db.OwnerAnalytics(ctx, station.ID, "alice", false, 365, now); !errors.Is(err, analytics.ErrPeriod) {
		t.Fatal("unbounded period", err)
	}
	pricing, err := db.PricingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pricing.Rates = []usage.Rate{{Provider: "fixture", Model: "priced", Namespace: "local", InputPerMillion: "0.25", Source: "Explicit fictional fixture rate"}}
	if _, err = db.SavePricing(ctx, pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	for _, event := range []usage.Event{
		{Operation: usage.Operation{Provider: "fixture", Model: "priced", Namespace: "local", StationID: station.ID, Stage: "dialogue"}, At: now.Add(-time.Hour), Attempt: 1, Outcome: "response", Tokens: &usage.Tokens{Input: 1000000}},
		{Operation: usage.Operation{Provider: "fixture", Model: "unpriced", Namespace: "local", StationID: station.ID, Stage: "speech"}, At: now, Attempt: 2, Outcome: "canceled"},
	} {
		if err = db.RecordUsage(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.RecordPipelineEvent(ctx, domain.PipelineEvent{At: now, Kind: "edition_failed", Message: "PRIVATE PROVIDER ERROR https://private.example/token"}); err != nil {
		t.Fatal(err)
	}
	system, err := db.SystemAnalytics(ctx, 7, now)
	if err != nil || system.Audience.Real.ListenedMS != 120000 || system.Audience.Real.ReturningListeners != 1 || system.Audience.SyntheticQA.ListenedMS != 10000 || system.Audience.OwnerSelf.ListenedMS != 5000 || system.Audience.UnknownListenedMS != 7000 || system.Audience.TotalMeasuredMS != 142000 || system.Usage.Total.Requests != 2 || system.Usage.Total.UnpricedRequests != 1 || system.Usage.Total.EstimatedUSD != .25 || len(system.Operational.RecentFailures) != 1 {
		t.Fatal("system cohort/all-attempt reconciliation", system, err)
	}
	data, _ := json.Marshal(system)
	for _, forbidden := range []string{"PRIVATE", published.Segment.Title, "private.example", "listener_id", accounts["bob"].AccountID} {
		if strings.Contains(string(data), forbidden) {
			t.Fatal("system response copied private data", forbidden, string(data))
		}
	}
}

func TestAnalyticsStoreAccountEventsDoNotInventOnboardingOrInvitationConversion(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if err := db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	service := &auth.Service{Repository: db, Origin: "https://fixture.example", Now: func() time.Time { return now }}
	operator, err := service.CreateAccount(ctx, "analytics-operator", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	issued, err := service.IssueInvitation(ctx, operator.AccountID, auth.InvitationRequest{Email: "accepted@example.test", Tier: plans.Studio, DurationDays: 30, ExpiresInHours: 24, Delivery: "copy"})
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimPrefix(issued.AcceptanceURL, service.Origin+"/#invite=")
	if _, _, err = service.Accept(ctx, token, "analytics-participant", "a fixture passphrase of sufficient length"); err != nil {
		t.Fatal(err)
	}
	if _, err = service.IssueInvitation(ctx, operator.AccountID, auth.InvitationRequest{Email: "pending@example.test", Tier: plans.Creator, DurationDays: 7, ExpiresInHours: 24, Delivery: "copy"}); err != nil {
		t.Fatal(err)
	}
	account, err := db.Account(ctx, issued.Account.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := service.ChangeGrant(ctx, operator.AccountID, account.AccountID, "assign", 1, plans.Creator, 7)
	if err != nil {
		t.Fatal(err)
	}
	grant, err = service.ChangeGrant(ctx, operator.AccountID, account.AccountID, "extend", grant.Revision, "", 7)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.ChangeGrant(ctx, operator.AccountID, account.AccountID, "revoke", grant.Revision, "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err = db.MutateAccount(ctx, operator.AccountID, account.AccountID, "suspend", account.Revision, now); err != nil {
		t.Fatal(err)
	}
	value, err := db.SystemAnalytics(ctx, 7, now)
	if err != nil || value.Accounts.Total != 3 || value.Accounts.Active != 1 || value.Accounts.Pending != 1 || value.Accounts.Suspended != 1 || value.Accounts.InvitationsIssued != 2 || value.Accounts.InvitationActivations != 1 || value.Accounts.RevokedGrants != 1 || value.Accounts.ActiveGrants != 0 || value.Accounts.GrantsAssigned != 1 || value.Accounts.GrantsExtended != 1 || value.Accounts.GrantsRevoked != 1 || value.Accounts.SyntheticQACurrent != 0 || value.Onboarding[0].Starts != 0 {
		t.Fatal("state/events conflated invitation, plan or onboarding", value, err)
	}
}

func TestAnalyticsStoreOnboardingKeepsIndependentFirstEventDatesAndCohorts(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if err := db.EnsureListenerSchema(ctx, now.AddDate(0, 0, -30)); err != nil {
		t.Fatal(err)
	}
	service := &auth.Service{Repository: db, Now: func() time.Time { return now.AddDate(0, 0, -20) }}
	account, err := service.CreateAccount(ctx, "analytics-onboarding-owner", "listener", "alice")
	if err != nil {
		t.Fatal(err)
	}
	station := creatorStationFixture(t, db, "onboarding-analytics")
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "onboarding-analytics-draft", StationID: station.ID, Content: domain.CreatorContent{Title: "A private first draft"}}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	hosts := domain.DefaultChannel().Hosts
	if _, err = db.Onboarding(ctx, "alice", hosts); err != nil {
		t.Fatal(err)
	}
	initial, err := db.SystemAnalytics(ctx, 7, now)
	if err != nil || initial.Onboarding[0].Starts != 0 || initial.Onboarding[1].Starts != 0 {
		t.Fatal("reading guidance invented funnel events", initial.Onboarding, err)
	}
	listening, err := db.SaveOnboarding(ctx, "alice", account.AccountID, "listening", domain.OnboardingUpdate{Action: "start"}, hosts, now.AddDate(0, 0, -10))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetAccountTestTraffic(ctx, account.AccountID, true); err != nil {
		t.Fatal(err)
	}
	completed, err := db.SaveOnboarding(ctx, "alice", account.AccountID, "listening", domain.OnboardingUpdate{Revision: listening.Listening.Revision, Action: "complete", Listening: &domain.ListeningOnboardingChoices{StationID: station.ID}}, hosts, now.Add(-2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	creation, err := db.SaveOnboarding(ctx, "alice", account.AccountID, "creation", domain.OnboardingUpdate{Action: "start"}, hosts, now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetAccountTestTraffic(ctx, account.AccountID, false); err != nil {
		t.Fatal(err)
	}
	choices := creation.Creation.Choices
	choices.StationID, choices.DraftID = station.ID, draft.ID
	creation, err = db.SaveOnboarding(ctx, "alice", account.AccountID, "creation", domain.OnboardingUpdate{Revision: creation.Creation.Revision, Action: "complete", Creation: &choices}, hosts, now)
	if err != nil {
		t.Fatal(err)
	}
	// A lost response and a later page revisit cannot restamp the first
	// completion or its QA snapshot with the account's current classification.
	if _, err = db.SaveOnboarding(ctx, "alice", account.AccountID, "listening", domain.OnboardingUpdate{Revision: listening.Listening.Revision, Action: "complete"}, hosts, now); err != nil {
		t.Fatal(err)
	}
	if _, err = db.SaveOnboarding(ctx, "alice", account.AccountID, "listening", domain.OnboardingUpdate{Revision: completed.Listening.Revision, Action: "start"}, hosts, now); err != nil {
		t.Fatal(err)
	}
	if _, err = db.SaveOnboarding(ctx, "local-unknown", "", "listening", domain.OnboardingUpdate{Action: "start"}, hosts, now); err != nil {
		t.Fatal(err)
	}
	for _, days := range []int{7, 30, 90} {
		value, err := db.SystemAnalytics(ctx, days, now)
		if err != nil {
			t.Fatal(err)
		}
		listen, create := value.Onboarding[0], value.Onboarding[1]
		starts := 1
		if days == 7 {
			starts = 0
		}
		if listen.Flow != "listening" || listen.Starts != starts || listen.Completions != 0 || listen.SyntheticQAStarts != 0 || listen.SyntheticQACompletions != 1 || listen.UnknownStarts != 1 || listen.UnknownCompletions != 0 || create.Flow != "creation" || create.Starts != 0 || create.Completions != 1 || create.SyntheticQAStarts != 1 || create.SyntheticQACompletions != 0 {
			t.Fatal("persisted funnel restamped dates, inferred local attribution or merged flows", value.Onboarding)
		}
	}
	current, err := db.Onboarding(ctx, "alice", hosts)
	if err != nil || domain.JSONHash(current) != domain.JSONHash(creation) {
		t.Fatal("analytics changed account progress", err)
	}
}

func TestAnalyticsStoreLegacyHistoryAndCurrentStyleKeepIntroductionCountsUnknown(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if err := db.EnsureListenerSchema(ctx, now.AddDate(0, 0, -50)); err != nil {
		t.Fatal(err)
	}
	station := creatorStationFixture(t, db, "legacy-style-analytics")
	oldAt := now.AddDate(0, 0, -40)
	report := article("https://example.com/analytics-legacy-style", "An old fictional research story")
	report.PublishedAt = oldAt.Add(-time.Hour)
	if _, err := db.Import(ctx, []domain.Article{report}, oldAt); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal("missing legacy story", err)
	}
	story := stories[0]
	legacy := domain.Segment{ID: "analytics-legacy-segment", CacheKey: "analytics-legacy-cache", StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: story.Development(), Title: "Private legacy publication label", Sources: story.Sources, CreatedAt: oldAt}
	publishCoverage(t, db, station.ID, legacy, nil, oldAt, "legacy-old")
	prior, err := db.StationCoverage(ctx, station.ID, legacy.ID)
	if err != nil || prior.Provenance != domain.CoverageLegacy {
		t.Fatal("legacy fixture unexpectedly had verified lineage", prior, err)
	}
	style := legacy
	style.ID, style.CacheKey, style.Title, style.CreatedAt = "analytics-current-style", "analytics-current-style-cache", "Private current style label", now.Add(-time.Hour)
	coverage := domain.AutomaticCoverage(station.ID, story.ID, "recap", &prior, now)
	publishCoverage(t, db, station.ID, style, &coverage, style.CreatedAt, "current-style")
	service := &auth.Service{Repository: db, Now: func() time.Time { return now.AddDate(0, 0, -50) }}
	if _, err := service.CreateAccount(ctx, "legacy-style-owner", "listener", "alice"); err != nil {
		t.Fatal(err)
	}
	listener, err := service.CreateAccount(ctx, "legacy-style-listener", "listener", "bob")
	if err != nil {
		t.Fatal(err)
	}
	input := authenticatedHeartbeat(listener, station.ID, style.ID, 0)
	if _, err = db.RecordListening(ctx, "bob", "style-session", input, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	input.ListenedMS, input.Segments[0].ListenedMS, input.Ended = 60000, 60000, true
	if _, err = db.RecordListening(ctx, "bob", "style-session", input, now); err != nil {
		t.Fatal(err)
	}
	mapped, err := db.StationCoverage(ctx, station.ID, style.ID)
	if err != nil {
		t.Fatal(err)
	}
	completion := exactRequest(mapped, "style-completion")
	completion.AuthenticatedAccountID = listener.AccountID
	if _, err = db.CompletePublication(ctx, "bob", "bob", false, completion, now); err != nil {
		t.Fatal(err)
	}
	owner, err := db.OwnerAnalytics(ctx, station.ID, "alice", false, 30, now)
	if err != nil || owner.PublicationLineageComplete || owner.PublishedTreatments != nil || owner.ListenedMS != 60000 || len(owner.Publications) != 1 || owner.Publications[0].Title != style.Title || owner.Publications[0].CompletedOccurrences != 1 {
		t.Fatal("unknown introductions hid measured performance or became precise", owner, err)
	}
	system, err := db.SystemAnalytics(ctx, 30, now)
	if err != nil || system.Publications.LineageComplete || system.Publications.PublishedTreatments != nil || system.Publications.Publishers != nil || system.Publications.RepeatPublishers != nil || system.Publications.UnattributedStations != nil || system.Audience.Real.ListenedMS != 60000 {
		t.Fatal("current style association invented a known introduction or publisher", system, err)
	}
}
