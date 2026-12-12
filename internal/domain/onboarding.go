package domain

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	OnboardingListening  = "listening"
	OnboardingCreation   = "creation"
	OnboardingNotStarted = "not_started"
	OnboardingInProgress = "in_progress"
	OnboardingDismissed  = "dismissed"
	OnboardingCompleted  = "completed"
)

var (
	ErrOnboardingChanged = errors.New("onboarding changed")
	ErrOnboardingInvalid = errors.New("invalid onboarding update")
)

// OnboardingProgress is account guidance, independent of listening history,
// favorites, station configuration and published content. Event dates retain
// the first occurrence even when a user edits choices or resumes guidance.
type OnboardingProgress struct {
	Revision    int        `json:"revision"`
	Status      string     `json:"status"`
	Step        int        `json:"step"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	DismissedAt *time.Time `json:"dismissed_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	UpdatedAt   *time.Time `json:"updated_at,omitempty"`
}

type ListeningOnboardingChoices struct {
	TopicIDs  []string `json:"topic_ids"`
	StationID string   `json:"station_id"`
}

type CreationOnboardingChoices struct {
	Purpose    string   `json:"purpose"`
	Name       string   `json:"name"`
	Visibility string   `json:"visibility"`
	SourceMode string   `json:"source_mode"`
	SourceIDs  []string `json:"source_ids"`
	TopicIDs   []string `json:"topic_ids"`
	Hosts      []Host   `json:"hosts"`
	StationID  string   `json:"station_id"`
	DraftID    string   `json:"draft_id"`
}

type ListeningOnboarding struct {
	OnboardingProgress
	Choices ListeningOnboardingChoices `json:"choices"`
}

type CreationOnboarding struct {
	OnboardingProgress
	Choices CreationOnboardingChoices `json:"choices"`
}

type Onboarding struct {
	Listening ListeningOnboarding `json:"listening"`
	Creation  CreationOnboarding  `json:"creation"`
}

type OnboardingUpdate struct {
	Revision  int                         `json:"revision"`
	Action    string                      `json:"action"`
	Step      *int                        `json:"step,omitempty"`
	Listening *ListeningOnboardingChoices `json:"listening,omitempty"`
	Creation  *CreationOnboardingChoices  `json:"creation,omitempty"`
}

type OnboardingStation struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	TopicIDs        []string `json:"topic_ids"`
	MatchedTopicIDs []string `json:"matched_topic_ids"`
}

// StarterStations suggests the curated public catalog through real topic IDs.
// The deterministic overlap rule is a setup aid, not a personalized ranker.
// Private owner curation and connector selections never enter this projection.
func StarterStations(channels []Channel, topics []Topic, interests []string) []OnboardingStation {
	names, available, selected := map[string]string{}, map[string]bool{}, map[string]bool{}
	for _, topic := range topics {
		if topic.Enabled {
			names[topic.Name], available[topic.ID] = topic.ID, true
		}
	}
	for _, id := range interests {
		selected[id] = true
	}
	result := []OnboardingStation{}
	for _, channel := range channels {
		if channel.OwnerID != "system" || channel.Visibility != "public" {
			continue
		}
		ids := append([]string{}, channel.TopicIDs...)
		if len(ids) == 0 {
			for _, label := range channel.Labels {
				if id := names[label]; id != "" {
					ids = append(ids, id)
				}
			}
		}
		station := OnboardingStation{ID: channel.ID, Name: channel.Name, Description: channel.Description, TopicIDs: []string{}, MatchedTopicIDs: []string{}}
		for _, id := range Unique(ids) {
			if available[id] {
				station.TopicIDs = append(station.TopicIDs, id)
				if selected[id] {
					station.MatchedTopicIDs = append(station.MatchedTopicIDs, id)
				}
			}
		}
		sort.Strings(station.TopicIDs)
		sort.Strings(station.MatchedTopicIDs)
		result = append(result, station)
	}
	sort.Slice(result, func(i, j int) bool {
		if len(result[i].MatchedTopicIDs) != len(result[j].MatchedTopicIDs) {
			return len(result[i].MatchedTopicIDs) > len(result[j].MatchedTopicIDs)
		}
		if strings.ToLower(result[i].Name) != strings.ToLower(result[j].Name) {
			return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
		}
		return result[i].ID < result[j].ID
	})
	return result
}

func DefaultOnboarding(hosts []Host) Onboarding {
	return Onboarding{
		Listening: ListeningOnboarding{OnboardingProgress: OnboardingProgress{Status: OnboardingNotStarted}, Choices: ListeningOnboardingChoices{TopicIDs: []string{}}},
		Creation: CreationOnboarding{OnboardingProgress: OnboardingProgress{Status: OnboardingNotStarted}, Choices: CreationOnboardingChoices{
			Visibility: "private", SourceMode: SourcesOriginalOnly, SourceIDs: []string{}, TopicIDs: []string{}, Hosts: append([]Host{}, hosts...),
		}},
	}
}

var onboardingIdentifier = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,160}$`)

func onboardingIDs(ids []string) ([]string, error) {
	if len(ids) > 64 || len(Unique(ids)) != len(ids) {
		return nil, fmt.Errorf("%w: choose at most 64 distinct items", ErrOnboardingInvalid)
	}
	for _, id := range ids {
		if !onboardingIdentifier.MatchString(id) {
			return nil, fmt.Errorf("%w: use valid item identifiers", ErrOnboardingInvalid)
		}
	}
	return append([]string{}, ids...), nil
}

func NormalizeListeningOnboarding(value ListeningOnboardingChoices) (ListeningOnboardingChoices, error) {
	var err error
	value.TopicIDs, err = onboardingIDs(value.TopicIDs)
	if err != nil {
		return value, err
	}
	if value.StationID != "" && !onboardingIdentifier.MatchString(value.StationID) {
		return value, fmt.Errorf("%w: use a valid station identifier", ErrOnboardingInvalid)
	}
	return value, nil
}

func NormalizeCreationOnboarding(value CreationOnboardingChoices) (CreationOnboardingChoices, error) {
	value.Purpose, value.Name = strings.TrimSpace(value.Purpose), strings.TrimSpace(value.Name)
	if len([]rune(value.Purpose)) > 800 || len([]rune(value.Name)) > 100 {
		return value, fmt.Errorf("%w: keep the purpose within 800 characters and name within 100", ErrOnboardingInvalid)
	}
	if value.Visibility != "private" && value.Visibility != "community" || value.SourceMode != SourcesOriginalOnly && value.SourceMode != SourcesCatalog {
		return value, fmt.Errorf("%w: choose private or community sharing and original-only or catalog sources", ErrOnboardingInvalid)
	}
	var err error
	value.SourceIDs, err = onboardingIDs(value.SourceIDs)
	if err != nil {
		return value, err
	}
	value.TopicIDs, err = onboardingIDs(value.TopicIDs)
	if err != nil {
		return value, err
	}
	if value.SourceMode == SourcesOriginalOnly && (len(value.SourceIDs) != 0 || len(value.TopicIDs) != 0) {
		return value, fmt.Errorf("%w: original-only stations have no source or topic selections", ErrOnboardingInvalid)
	}
	if value.StationID != "" && !onboardingIdentifier.MatchString(value.StationID) || value.DraftID != "" && (!onboardingIdentifier.MatchString(value.DraftID) || value.StationID == "") {
		return value, fmt.Errorf("%w: a draft reference needs its station", ErrOnboardingInvalid)
	}
	if len(value.Hosts) != 2 {
		return value, fmt.Errorf("%w: retain the two station hosts", ErrOnboardingInvalid)
	}
	seen := map[string]bool{}
	value.Hosts = append([]Host{}, value.Hosts...)
	for _, host := range value.Hosts {
		if !onboardingIdentifier.MatchString(host.ID) || seen[host.ID] || !onboardingIdentifier.MatchString(host.Voice) || strings.TrimSpace(host.Name) == "" || len([]rune(host.Name)) > 60 || host.Role == "" || len([]rune(host.Role)) > 60 || host.Personality == "" || len([]rune(host.Personality)) > 1600 || len([]rune(host.Delivery)) > 400 {
			return value, fmt.Errorf("%w: retain valid host identities, voices and delivery settings", ErrOnboardingInvalid)
		}
		seen[host.ID] = true
	}
	return value, nil
}

// TransitionOnboarding applies one explicit action with a supplied clock. It
// does not select a station, create a draft or produce content. Resource and
// capability validation belong to the transaction that persists the result.
func TransitionOnboarding(current Onboarding, flow string, input OnboardingUpdate, now time.Time) (Onboarding, error) {
	next := current
	var progress *OnboardingProgress
	maxStep := 2
	choicesChanged := false
	switch flow {
	case OnboardingListening:
		if input.Creation != nil {
			return current, fmt.Errorf("%w: submit only listening choices", ErrOnboardingInvalid)
		}
		progress = &next.Listening.OnboardingProgress
		if input.Listening != nil {
			value, err := NormalizeListeningOnboarding(*input.Listening)
			if err != nil {
				return current, err
			}
			choicesChanged = JSONHash(value) != JSONHash(current.Listening.Choices)
			next.Listening.Choices = value
		}
	case OnboardingCreation:
		if input.Listening != nil {
			return current, fmt.Errorf("%w: submit only creation choices", ErrOnboardingInvalid)
		}
		progress, maxStep = &next.Creation.OnboardingProgress, 4
		if input.Creation != nil {
			value, err := NormalizeCreationOnboarding(*input.Creation)
			if err != nil {
				return current, err
			}
			choicesChanged = JSONHash(value) != JSONHash(current.Creation.Choices)
			next.Creation.Choices = value
		}
	default:
		return current, fmt.Errorf("%w: choose listening or creation guidance", ErrOnboardingInvalid)
	}
	if input.Revision < 0 || input.Step != nil && (*input.Step < 0 || *input.Step > maxStep) {
		return current, fmt.Errorf("%w: use the current revision and an available step", ErrOnboardingInvalid)
	}
	if input.Action == "dismiss" && (input.Step != nil || input.Listening != nil || input.Creation != nil) {
		return current, fmt.Errorf("%w: dismissal preserves the saved choices and step", ErrOnboardingInvalid)
	}
	// A lost completion response can safely be retried without rewriting any
	// state, even after another device has read the newer revision.
	if input.Action == "complete" && progress.Status == OnboardingCompleted && !choicesChanged && (input.Step == nil || *input.Step == progress.Step) {
		return current, nil
	}
	if input.Revision != progress.Revision {
		return current, ErrOnboardingChanged
	}
	switch input.Action {
	case "start":
		if progress.Status != OnboardingNotStarted {
			return current, nil
		}
		progress.Status = OnboardingInProgress
	case "save":
		if progress.Status == OnboardingNotStarted {
			return current, fmt.Errorf("%w: start guidance before saving its choices", ErrOnboardingInvalid)
		}
	case "dismiss":
		if progress.Status == OnboardingCompleted || progress.Status == OnboardingDismissed {
			return current, nil
		}
		progress.Status = OnboardingDismissed
		at := now.UTC()
		progress.DismissedAt = &at
	case "resume":
		if progress.Status == OnboardingCompleted {
			return current, nil
		}
		progress.Status = OnboardingInProgress
		progress.DismissedAt = nil
	case "complete":
		if progress.Status != OnboardingInProgress {
			return current, fmt.Errorf("%w: resume guidance before completing it", ErrOnboardingInvalid)
		}
		if flow == OnboardingListening && next.Listening.Choices.StationID == "" || flow == OnboardingCreation && (next.Creation.Choices.StationID == "" || next.Creation.Choices.DraftID == "") {
			return current, fmt.Errorf("%w: completion needs a selected station or a saved station and draft", ErrOnboardingInvalid)
		}
		progress.Status, progress.Step = OnboardingCompleted, maxStep
		if progress.CompletedAt == nil {
			at := now.UTC()
			progress.CompletedAt = &at
		}
	default:
		return current, fmt.Errorf("%w: choose start, save, dismiss, resume or complete", ErrOnboardingInvalid)
	}
	if progress.Status == OnboardingInProgress && progress.StartedAt == nil {
		at := now.UTC()
		progress.StartedAt = &at
	}
	if input.Step != nil && input.Action != "complete" {
		progress.Step = *input.Step
	}
	if JSONHash(next) == JSONHash(current) {
		return current, nil
	}
	progress.Revision++
	at := now.UTC()
	progress.UpdatedAt = &at
	return next, nil
}
