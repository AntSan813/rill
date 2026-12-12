package analytics

import (
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

// OwnerReport retains the established fixed-total fields for existing clients.
// Additional rows contain aggregates and authorized immutable story labels;
// private transcripts, authored context and evidence are absent.
type OwnerReport struct {
	domain.OwnerInsights
	AsOf                  time.Time      `json:"as_of"`
	TimeZone              string         `json:"time_zone"`
	ReturningListeners    int            `json:"returning_listeners"`
	ReturningDefinition   string         `json:"returning_definition"`
	Daily                 []Daily        `json:"daily"`
	Coverage              []Performance  `json:"coverage"`
	Publications          []Performance  `json:"publications"`
	CoverageTotal         int            `json:"coverage_total"`
	PublicationsTotal     int            `json:"publications_total"`
	PerformanceLimit      int            `json:"performance_limit"`
	UnmappedListenedMS    int64          `json:"unmapped_listened_ms"`
	Feedback              FeedbackTotals `json:"feedback"`
	PerformanceDefinition string         `json:"performance_definition"`
}

type Accounts struct {
	Total                 int `json:"total"`
	Active                int `json:"active"`
	Pending               int `json:"pending"`
	Suspended             int `json:"suspended"`
	SyntheticQACurrent    int `json:"synthetic_qa_current"`
	InvitationActivations int `json:"invitation_activations"`
	InvitationsIssued     int `json:"invitations_issued"`
	ActiveGrants          int `json:"active_grants"`
	ExpiredGrants         int `json:"expired_grants"`
	RevokedGrants         int `json:"revoked_grants"`
	GrantsAssigned        int `json:"grants_assigned"`
	GrantsExtended        int `json:"grants_extended"`
	GrantsRevoked         int `json:"grants_revoked"`
}

type OnboardingFlow struct {
	Flow                   string `json:"flow"`
	Starts                 int    `json:"starts"`
	Completions            int    `json:"completions"`
	SyntheticQAStarts      int    `json:"synthetic_qa_starts"`
	SyntheticQACompletions int    `json:"synthetic_qa_completions"`
	UnknownStarts          int    `json:"unknown_starts"`
	UnknownCompletions     int    `json:"unknown_completions"`
}

type Publishers struct {
	PublishedTreatments  *int   `json:"published_treatments"`
	LineageComplete      bool   `json:"publication_lineage_complete"`
	Publishers           *int   `json:"publishers"`
	RepeatPublishers     *int   `json:"repeat_publishers"`
	UnattributedStations *int   `json:"unattributed_stations"`
	Attribution          string `json:"attribution"`
}

type UsageDay struct {
	Day string `json:"day"`
	usage.Totals
}

type Operational struct {
	Counts                 map[string]int `json:"counts"`
	SourceFetches          int            `json:"source_fetches"`
	FailedFetches          int            `json:"failed_fetches"`
	UnfinishedFetches      int            `json:"unfinished_fetches"`
	SupersededFetches      int            `json:"superseded_fetches"`
	ConnectionsWithErrors  int            `json:"connections_with_errors"`
	OpenFeedback           int            `json:"open_feedback"`
	StationsProducing      int            `json:"stations_producing"`
	StationsWithFailures   int            `json:"stations_with_failures"`
	InFlightJobs           int            `json:"in_flight_jobs"`
	InFlightAttempts       int            `json:"in_flight_attempts"`
	ControlsEnabled        bool           `json:"controls_enabled"`
	ProductionStopped      *bool          `json:"production_stopped,omitempty"`
	UsageRecordingFailures int64          `json:"usage_recording_failures"`
	RecentFailures         []Failure      `json:"recent_failures"`
	ConcurrencyScope       string         `json:"concurrency_scope"`
}

type Failure struct {
	EventID int64     `json:"event_id"`
	At      time.Time `json:"at"`
	Code    string    `json:"code"`
}

type SystemReport struct {
	Window
	Audience                     Audience          `json:"audience"`
	ReturningDefinition          string            `json:"returning_definition"`
	Accounts                     Accounts          `json:"accounts"`
	Onboarding                   []OnboardingFlow  `json:"onboarding"`
	OnboardingDefinition         string            `json:"onboarding_definition"`
	Publications                 Publishers        `json:"publications"`
	Feedback                     FeedbackTotals    `json:"feedback"`
	Usage                        usage.Summary     `json:"usage"`
	DailyUsage                   []UsageDay        `json:"daily_usage"`
	UsageTrackingStartedAt       time.Time         `json:"usage_tracking_started_at"`
	UsageDefinition              string            `json:"usage_definition"`
	UnknownHistoricalCompletions int               `json:"unknown_historical_completions"`
	Operational                  Operational       `json:"operational"`
	References                   map[string]string `json:"references"`
}

func AggregateUsage(w Window, events []usage.Event) (usage.Summary, []UsageDay) {
	accepted := []usage.Event{}
	byDay := map[string][]usage.Event{}
	for _, event := range events {
		if !w.Contains(event.At) {
			continue
		}
		accepted = append(accepted, event)
		day := event.At.UTC().Format(time.DateOnly)
		byDay[day] = append(byDay[day], event)
	}
	days := []UsageDay{}
	for at := w.From; !at.After(w.To); at = at.AddDate(0, 0, 1) {
		day := at.Format(time.DateOnly)
		days = append(days, UsageDay{Day: day, Totals: usage.Summarize(byDay[day]).Total})
	}
	return usage.Summarize(accepted), days
}

type OnboardingEvent struct {
	Flow, ListenerID, AccountID string
	StartedAt, CompletedAt      time.Time
	StartedTest, CompletedTest  *bool
}

func AggregateOnboarding(w Window, events []OnboardingEvent) []OnboardingFlow {
	result := []OnboardingFlow{}
	for _, flow := range []string{"listening", "creation"} {
		sets := map[string]map[string]bool{}
		add := func(kind, account, listener string, test *bool) {
			key := account
			if account == "" || test == nil {
				kind, key = "unknown_"+kind, listener
			} else if *test {
				kind = "qa_" + kind
			}
			if sets[kind] == nil {
				sets[kind] = map[string]bool{}
			}
			sets[kind][key] = true
		}
		for _, event := range events {
			if event.Flow != flow {
				continue
			}
			if !event.StartedAt.IsZero() && w.Contains(event.StartedAt) {
				add("starts", event.AccountID, event.ListenerID, event.StartedTest)
			}
			if !event.CompletedAt.IsZero() && w.Contains(event.CompletedAt) {
				add("completions", event.AccountID, event.ListenerID, event.CompletedTest)
			}
		}
		result = append(result, OnboardingFlow{Flow: flow, Starts: len(sets["starts"]), Completions: len(sets["completions"]), SyntheticQAStarts: len(sets["qa_starts"]), SyntheticQACompletions: len(sets["qa_completions"]), UnknownStarts: len(sets["unknown_starts"]), UnknownCompletions: len(sets["unknown_completions"])})
	}
	return result
}

func AggregatePublishers(w Window, pubs []Publication, unknown bool, owners map[string]string) Publishers {
	intros := []domain.TreatmentIntroduction{}
	first := map[domain.CoverageKey]time.Time{}
	for _, pub := range pubs {
		verified := pub.Verified && pub.Coverage.Valid()
		intros = append(intros, domain.TreatmentIntroduction{Coverage: pub.Coverage, PublishedAt: pub.PublishedAt, Verified: verified})
		if !verified {
			continue
		}
		key := pub.Coverage
		key.CorrectionEpoch = 0
		if at, ok := first[key]; !ok || pub.PublishedAt.Before(at) {
			first[key] = pub.PublishedAt
		}
	}
	if unknown {
		intros = append(intros, domain.TreatmentIntroduction{Verified: false})
	}
	count, complete := domain.IntroducedTreatments(intros, w.From, w.To)
	value := Publishers{LineageComplete: complete, Attribution: "Current persisted station-owner accounts; repeat publishers introduced at least two verified treatments in this period. Includes all publishers because publication-time QA classification was not recorded. Introduction-derived counts remain unknown when legacy lineage is incomplete."}
	if !complete {
		return value
	}
	value.PublishedTreatments = &count
	byOwner, unknownStations := map[string]int{}, map[string]bool{}
	for key, at := range first {
		if !w.Contains(at) {
			continue
		}
		if owner := owners[key.StationID]; owner != "" {
			byOwner[owner]++
		} else {
			unknownStations[key.StationID] = true
		}
	}
	publishers, unattributed, repeat := len(byOwner), len(unknownStations), 0
	for _, count := range byOwner {
		if count >= 2 {
			repeat++
		}
	}
	value.Publishers, value.UnattributedStations, value.RepeatPublishers = &publishers, &unattributed, &repeat
	return value
}
