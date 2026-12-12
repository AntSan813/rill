package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func onboardingTransition(t *testing.T, current domain.Onboarding, flow string, update domain.OnboardingUpdate, at time.Time) domain.Onboarding {
	t.Helper()
	value, err := domain.TransitionOnboarding(current, flow, update, at)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestOnboardingFlowsRetainIndependentProgressAndExplicitResume(t *testing.T) {
	at := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	current := domain.DefaultOnboarding(domain.DefaultChannel().Hosts)
	creation := onboardingTransition(t, current, "creation", domain.OnboardingUpdate{Action: "start"}, at)
	if domain.JSONHash(creation.Listening) != domain.JSONHash(current.Listening) || creation.Creation.Status != domain.OnboardingInProgress || creation.Creation.Revision != 1 {
		t.Fatal("creation started the listening flow or failed to start")
	}
	dismissed := onboardingTransition(t, creation, "creation", domain.OnboardingUpdate{Revision: 1, Action: "dismiss"}, at.Add(time.Minute))
	choices := dismissed.Creation.Choices
	choices.Name, choices.Purpose = "My first station", "Explain practical research"
	step := 1
	saved := onboardingTransition(t, dismissed, "creation", domain.OnboardingUpdate{Revision: 2, Action: "save", Step: &step, Creation: &choices}, at.Add(2*time.Minute))
	if saved.Creation.Status != domain.OnboardingDismissed || !saved.Creation.StartedAt.Equal(at) {
		t.Fatal("editing dismissed choices restarted guidance or restamped its first start")
	}
	revisited := onboardingTransition(t, saved, "creation", domain.OnboardingUpdate{Revision: 3, Action: "start"}, at.Add(3*time.Minute))
	if domain.JSONHash(revisited) != domain.JSONHash(saved) {
		t.Fatal("revisiting dismissed guidance restarted it")
	}
	resumed := onboardingTransition(t, saved, "creation", domain.OnboardingUpdate{Revision: 3, Action: "resume"}, at.Add(4*time.Minute))
	if resumed.Creation.Status != domain.OnboardingInProgress || resumed.Creation.Step != step || !resumed.Creation.StartedAt.Equal(at) {
		t.Fatal("explicit resume lost saved choices or first-use metadata")
	}
	choices.StationID, choices.DraftID = "owned-station", "saved-draft"
	complete := domain.OnboardingUpdate{Revision: 4, Action: "complete", Creation: &choices}
	completed := onboardingTransition(t, resumed, "creation", complete, at.Add(5*time.Minute))
	if completed.Creation.Status != domain.OnboardingCompleted || completed.Creation.Step != 4 || completed.Listening.Status != domain.OnboardingNotStarted {
		t.Fatal("creator completion changed listening or missed its final step")
	}
	retried := onboardingTransition(t, completed, "creation", complete, at.Add(6*time.Minute))
	if domain.JSONHash(retried) != domain.JSONHash(completed) {
		t.Fatal("completion retry changed revision or first completion")
	}
	choices.Name = "An edited name"
	edited := onboardingTransition(t, completed, "creation", domain.OnboardingUpdate{Revision: 5, Action: "save", Creation: &choices}, at.Add(7*time.Minute))
	if edited.Creation.Status != domain.OnboardingCompleted || !edited.Creation.CompletedAt.Equal(*completed.Creation.CompletedAt) {
		t.Fatal("editing completed setup resurfaced it or rewrote its completion")
	}
	listening := onboardingTransition(t, edited, "listening", domain.OnboardingUpdate{Action: "start"}, at.Add(8*time.Minute))
	listening = onboardingTransition(t, listening, "listening", domain.OnboardingUpdate{Revision: 1, Action: "complete", Listening: &domain.ListeningOnboardingChoices{StationID: "catalog-station"}}, at.Add(9*time.Minute))
	if listening.Listening.Status != domain.OnboardingCompleted || domain.JSONHash(listening.Creation) != domain.JSONHash(edited.Creation) {
		t.Fatal("later listening failed to complete independently")
	}
}

func TestOnboardingListeningFirstLeavesCreatorGuidanceAvailable(t *testing.T) {
	at := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	current := domain.DefaultOnboarding(domain.DefaultChannel().Hosts)
	current = onboardingTransition(t, current, "listening", domain.OnboardingUpdate{Action: "start"}, at)
	current = onboardingTransition(t, current, "listening", domain.OnboardingUpdate{Revision: 1, Action: "complete", Listening: &domain.ListeningOnboardingChoices{StationID: "station"}}, at.Add(time.Minute))
	first := current.Listening
	current = onboardingTransition(t, current, "creation", domain.OnboardingUpdate{Action: "start"}, at.Add(2*time.Minute))
	if domain.JSONHash(current.Listening) != domain.JSONHash(first) || current.Creation.Status != domain.OnboardingInProgress {
		t.Fatal("listening-first completion suppressed creation")
	}
}

func TestOnboardingStaleWritesAndInvalidTransitionsDoNotChangeState(t *testing.T) {
	at := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	initial := domain.DefaultOnboarding(domain.DefaultChannel().Hosts)
	current := onboardingTransition(t, initial, "listening", domain.OnboardingUpdate{Action: "start"}, at)
	if _, err := domain.TransitionOnboarding(current, "listening", domain.OnboardingUpdate{Revision: 0, Action: "save", Listening: &domain.ListeningOnboardingChoices{StationID: "other"}}, at); !errors.Is(err, domain.ErrOnboardingChanged) {
		t.Fatal("a stale device overwrote listening choices", err)
	}
	outOfRange := 3
	for _, input := range []domain.OnboardingUpdate{
		{Revision: 1, Action: "complete"},
		{Revision: 1, Action: "save", Step: &outOfRange},
		{Revision: 1, Action: "save", Creation: &initial.Creation.Choices},
		{Revision: 1, Action: "save", Listening: &domain.ListeningOnboardingChoices{TopicIDs: []string{"topic", "topic"}}},
		{Revision: 1, Action: "dismiss", Listening: &domain.ListeningOnboardingChoices{StationID: "other"}},
		{Revision: 1, Action: "unknown"},
	} {
		got, err := domain.TransitionOnboarding(current, "listening", input, at)
		if !errors.Is(err, domain.ErrOnboardingInvalid) || domain.JSONHash(got) != domain.JSONHash(current) {
			t.Fatalf("invalid transition changed state: %+v %+v %v", input, got, err)
		}
	}
	choices := initial.Creation.Choices
	choices.SourceIDs = []string{"source"}
	if _, err := domain.NormalizeCreationOnboarding(choices); !errors.Is(err, domain.ErrOnboardingInvalid) {
		t.Fatal("original-only setup retained acquisition selections", err)
	}
}

func TestOnboardingStarterStationsUseAvailableTopicsAndCuratedCatalog(t *testing.T) {
	topics := []domain.Topic{{ID: "ai", Name: "AI", Enabled: true}, {ID: "science", Name: "Science", Enabled: true}, {ID: "retired", Name: "Retired"}}
	channels := []domain.Channel{
		{ID: "science-station", Name: "A science station", OwnerID: "system", Visibility: "public", TopicIDs: []string{"science", "retired"}},
		{ID: "ai-station", Name: "Z AI station", OwnerID: "system", Visibility: "public", Labels: []string{"AI", "Invented"}},
		{ID: "owner-private", Name: "Secret curation", OwnerID: "alice", Visibility: "private", TopicIDs: []string{"ai"}},
		{ID: "owner-shared", Name: "Community curation", OwnerID: "alice", Visibility: "community", TopicIDs: []string{"ai"}},
	}
	values := domain.StarterStations(channels, topics, []string{"ai"})
	if len(values) != 2 || values[0].ID != "ai-station" || len(values[0].MatchedTopicIDs) != 1 || values[0].TopicIDs[0] != "ai" || len(values[1].TopicIDs) != 1 {
		t.Fatalf("catalog suggestions invented topics or exposed owner choices: %+v", values)
	}
	if domain.JSONHash(values) != domain.JSONHash(domain.StarterStations(channels, topics, []string{"ai"})) {
		t.Fatal("starter suggestions are not deterministic")
	}
}
