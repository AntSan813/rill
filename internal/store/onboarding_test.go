package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/plans"
)

var onboardingNow = time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)

func onboardingStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "onboarding.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func onboardingAccount(t *testing.T, s *Store, id string, tier plans.Tier, role string) auth.Account {
	t.Helper()
	value := auth.Account{Principal: auth.Principal{AccountID: "account-" + id, ListenerID: "listener-" + id, Handle: id, Role: role}, BaseTier: tier, Active: true, CreatedAt: onboardingNow}
	if err := s.CreateAccount(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestOnboardingReadDoesNotInferUseAndSavedFlowsSurviveReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "persistent.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	hosts := domain.DefaultChannel().Hosts
	station := domain.DefaultChannel()
	station.ID, station.OwnerID, station.Visibility = "existing", "local-listener", "private"
	station.PublicationMode, station.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	station, err = s.CreateChannel(ctx, station)
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Onboarding(ctx, "local-listener", hosts)
	if err != nil || first.Listening.Status != domain.OnboardingNotStarted || first.Creation.Status != domain.OnboardingNotStarted {
		t.Fatal("existing work was treated as an onboarding event", first, err)
	}
	var rows int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM onboarding_progress").Scan(&rows); err != nil || rows != 0 {
		t.Fatal("reading default guidance inserted a row", rows, err)
	}
	listening, err := s.SaveOnboarding(ctx, "local-listener", "", "listening", domain.OnboardingUpdate{Action: "start"}, hosts, onboardingNow)
	if err != nil {
		t.Fatal(err)
	}
	listening, err = s.SaveOnboarding(ctx, "local-listener", "", "listening", domain.OnboardingUpdate{Revision: 1, Action: "complete", Listening: &domain.ListeningOnboardingChoices{StationID: station.ID}}, hosts, onboardingNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.SaveOnboarding(ctx, "local-listener", "", "creation", domain.OnboardingUpdate{Action: "start"}, hosts, onboardingNow.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	choices := saved.Creation.Choices
	choices.Name, choices.Purpose = "A station in progress", "Explain my work"
	saved, err = s.SaveOnboarding(ctx, "local-listener", "", "creation", domain.OnboardingUpdate{Revision: 1, Action: "save", Creation: &choices}, hosts, onboardingNow.Add(3*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	saved, err = s.SaveOnboarding(ctx, "local-listener", "", "creation", domain.OnboardingUpdate{Revision: 2, Action: "dismiss"}, hosts, onboardingNow.Add(4*time.Minute))
	if err != nil || domain.JSONHash(saved.Listening) != domain.JSONHash(listening.Listening) {
		t.Fatal("creation altered completed listening", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := s.Onboarding(ctx, "local-listener", domain.DefaultChannel().Hosts)
	if err != nil || domain.JSONHash(reopened) != domain.JSONHash(saved) {
		t.Fatal("reopening lost independent progress", reopened, err)
	}
	untouched, err := s.Channel(ctx, station.ID)
	if err != nil || domain.JSONHash(untouched) != domain.JSONHash(station) {
		t.Fatal("onboarding rewrote existing station settings", err)
	}
	var attribution string
	var startFlag sql.NullBool
	if err = s.db.QueryRowContext(ctx, "SELECT account_id,started_test_traffic FROM onboarding_progress WHERE listener_id=? AND flow='listening'", "local-listener").Scan(&attribution, &startFlag); err != nil || attribution != "" || startFlag.Valid {
		t.Fatal("local guidance claimed authenticated attribution", attribution, startFlag, err)
	}
}

func TestOnboardingTwoDevicesRejectStaleChoicesAndKeepFlowsIndependent(t *testing.T) {
	ctx := context.Background()
	s := onboardingStore(t)
	hosts := domain.DefaultChannel().Hosts
	initial, err := s.SaveOnboarding(ctx, "same-account", "", "creation", domain.OnboardingUpdate{Action: "start"}, hosts, onboardingNow)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errorsOut := make(chan error, 2)
	for _, name := range []string{"From device one", "From device two"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			choices := initial.Creation.Choices
			choices.Name = name
			_, err := s.SaveOnboarding(ctx, "same-account", "", "creation", domain.OnboardingUpdate{Revision: 1, Action: "save", Creation: &choices}, hosts, onboardingNow.Add(time.Minute))
			errorsOut <- err
		}(name)
	}
	wg.Wait()
	close(errorsOut)
	successes, conflicts := 0, 0
	for err := range errorsOut {
		if err == nil {
			successes++
		} else if errors.Is(err, domain.ErrOnboardingChanged) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatal("two devices overwrote each other", successes, conflicts)
	}
	value, err := s.SaveOnboarding(ctx, "same-account", "", "listening", domain.OnboardingUpdate{Action: "start"}, hosts, onboardingNow.Add(2*time.Minute))
	if err != nil || value.Listening.Revision != 1 || value.Creation.Revision != 2 || value.Creation.Choices.Name == "" {
		t.Fatal("one flow's revision blocked or reset the other", value, err)
	}
}

func TestOnboardingPlanExpiryPreservesStateAndRequiresOwnedReferences(t *testing.T) {
	ctx := context.Background()
	s := onboardingStore(t)
	hosts := domain.DefaultChannel().Hosts
	admin := onboardingAccount(t, s, "operator", plans.Studio, "admin")
	owner := onboardingAccount(t, s, "owner", plans.Free, "listener")
	other := onboardingAccount(t, s, "other", plans.Studio, "listener")
	freeAdmin := onboardingAccount(t, s, "free-admin", plans.Free, "admin")
	for _, account := range []auth.Account{owner, freeAdmin} {
		if _, err := s.SaveOnboarding(ctx, account.ListenerID, account.AccountID, "creation", domain.OnboardingUpdate{Action: "start"}, hosts, onboardingNow); !errors.Is(err, ErrOnboardingPlanRequired) {
			t.Fatal("a role substituted for station-creation capability", err)
		}
	}
	if _, err := s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "listening", domain.OnboardingUpdate{Action: "start"}, hosts, onboardingNow); err != nil {
		t.Fatal("Free listening guidance failed", err)
	}
	if _, err := s.ChangeAccountGrant(ctx, admin.AccountID, owner.AccountID, "assign", 0, plans.Creator, time.Hour, "onboarding-grant", onboardingNow); err != nil {
		t.Fatal(err)
	}
	started, err := s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "creation", domain.OnboardingUpdate{Action: "start"}, hosts, onboardingNow)
	if err != nil {
		t.Fatal(err)
	}
	station := domain.DefaultChannel()
	station.ID, station.OwnerID, station.Visibility = "owned-onboarding", owner.ListenerID, "private"
	station.SourceMode, station.PublicationMode = domain.SourcesOriginalOnly, domain.PublicationManual
	station, err = s.CreateChannel(ctx, station)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := s.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "owned-onboarding-draft", StationID: station.ID, Content: domain.CreatorContent{Title: "First saved draft"}}, owner.ListenerID, false, onboardingNow)
	if err != nil {
		t.Fatal(err)
	}
	choices := started.Creation.Choices
	choices.Name, choices.Purpose, choices.StationID, choices.DraftID = "A guided station", "First private draft", station.ID, draft.ID
	saved, err := s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "creation", domain.OnboardingUpdate{Revision: 1, Action: "save", Creation: &choices}, hosts, onboardingNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveOnboarding(ctx, other.ListenerID, owner.AccountID, "creation", domain.OnboardingUpdate{Action: "start"}, hosts, onboardingNow); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("an account wrote another listener's guidance", err)
	}
	if _, err := s.SaveOnboarding(ctx, other.ListenerID, other.AccountID, "creation", domain.OnboardingUpdate{Action: "start", Creation: &choices}, hosts, onboardingNow); !errors.Is(err, ErrNotFound) {
		t.Fatal("another owner attached the private first draft", err)
	}
	if _, err := s.SaveOnboarding(ctx, admin.ListenerID, admin.AccountID, "creation", domain.OnboardingUpdate{Action: "start", Creation: &choices}, hosts, onboardingNow); !errors.Is(err, ErrNotFound) {
		t.Fatal("operator authority attached another owner's private work to personal setup", err)
	}
	for _, action := range []string{"save", "resume", "complete", "start"} {
		if _, err := s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "creation", domain.OnboardingUpdate{Revision: saved.Creation.Revision, Action: action}, hosts, onboardingNow.Add(time.Hour)); !errors.Is(err, ErrOnboardingPlanRequired) {
			t.Fatal("an expired creator grant admitted onboarding work", action, err)
		}
	}
	read, err := s.Onboarding(ctx, owner.ListenerID, hosts)
	if err != nil || domain.JSONHash(read.Creation) != domain.JSONHash(saved.Creation) {
		t.Fatal("grant expiry destroyed saved creator progress", err)
	}
	dismissed, err := s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "creation", domain.OnboardingUpdate{Revision: saved.Creation.Revision, Action: "dismiss"}, hosts, onboardingNow.Add(time.Hour))
	if err != nil || dismissed.Creation.Status != domain.OnboardingDismissed || domain.JSONHash(dismissed.Creation.Choices) != domain.JSONHash(choices) {
		t.Fatal("downgraded users could not dismiss saved guidance", dismissed, err)
	}
}

func TestOnboardingAvailableSelectionsAndFirstEventTrafficSnapshots(t *testing.T) {
	ctx := context.Background()
	s := onboardingStore(t)
	owner := onboardingAccount(t, s, "measured", plans.Studio, "listener")
	hosts := domain.DefaultChannel().Hosts
	station, err := s.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.EnsureCatalog(ctx, []feeds.Feed{{Name: "Fixture news", URL: "https://fixture.example/feed"}}, 2, onboardingNow); err != nil {
		t.Fatal(err)
	}
	sources, _ := s.Sources(ctx)
	topics, _ := s.Topics(ctx)
	started, err := s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "listening", domain.OnboardingUpdate{Action: "start"}, hosts, onboardingNow)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []domain.ListeningOnboardingChoices{{TopicIDs: []string{"made-up"}}, {StationID: "missing-station"}} {
		if _, err = s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "listening", domain.OnboardingUpdate{Revision: 1, Action: "save", Listening: &invalid}, hosts, onboardingNow); err == nil {
			t.Fatal("unavailable setup choices were persisted")
		}
	}
	if err = s.SetAccountTestTraffic(ctx, owner.AccountID, true); err != nil {
		t.Fatal(err)
	}
	completed, err := s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "listening", domain.OnboardingUpdate{Revision: started.Listening.Revision, Action: "complete", Listening: &domain.ListeningOnboardingChoices{TopicIDs: []string{topics[0].ID}, StationID: station.ID}}, hosts, onboardingNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetAccountTestTraffic(ctx, owner.AccountID, false); err != nil {
		t.Fatal(err)
	}
	retry, err := s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "listening", domain.OnboardingUpdate{Revision: started.Listening.Revision, Action: "complete"}, hosts, onboardingNow.Add(2*time.Minute))
	if err != nil || domain.JSONHash(retry) != domain.JSONHash(completed) {
		t.Fatal("completion retry changed first events", err)
	}
	var startFlag, completionFlag sql.NullBool
	var rows int
	err = s.db.QueryRowContext(ctx, "SELECT started_test_traffic,completed_test_traffic FROM onboarding_progress WHERE account_id=? AND flow='listening'", owner.AccountID).Scan(&startFlag, &completionFlag)
	if err != nil || !startFlag.Valid || startFlag.Bool || !completionFlag.Valid || !completionFlag.Bool {
		t.Fatal("first event cohorts were rewritten by later operator flags", startFlag, completionFlag, err)
	}
	if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM onboarding_progress WHERE account_id=? AND flow='listening'", owner.AccountID).Scan(&rows); err != nil || rows != 1 {
		t.Fatal("completion retry duplicated the funnel record", rows, err)
	}
	creation := domain.DefaultOnboarding(hosts).Creation.Choices
	creation.SourceMode, creation.SourceIDs, creation.TopicIDs = domain.SourcesCatalog, []string{sources[0].ID}, []string{topics[0].ID}
	if _, err = s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "creation", domain.OnboardingUpdate{Action: "start", Creation: &creation}, hosts, onboardingNow); err != nil {
		t.Fatal("real catalog selections failed", err)
	}
	private := sources[0]
	private.ID, private.OwnerID, private.Version = "private-source", "other-listener", 0
	private, err = s.SaveSource(ctx, private, 0, onboardingNow)
	if err != nil {
		t.Fatal(err)
	}
	creation.SourceIDs = []string{private.ID}
	if _, err = s.SaveOnboarding(ctx, owner.ListenerID, owner.AccountID, "creation", domain.OnboardingUpdate{Revision: 1, Action: "save", Creation: &creation}, hosts, onboardingNow); !errors.Is(err, domain.ErrOnboardingInvalid) {
		t.Fatal("another owner's source entered creator setup", err)
	}
}
