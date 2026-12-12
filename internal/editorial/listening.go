package editorial

import (
	"context"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

// This is a versioned working policy, not an empirical freshness guarantee.
const ListeningPolicyVersion = "station-unheard-v3-scored"
const ListeningBaselineLimit = 1000

type ListeningPreparation struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	Stage      string    `json:"stage"`
	Code       string    `json:"code,omitempty"`
	Message    string    `json:"message"`
	RetryAt    time.Time `json:"retry_at,omitempty"`
	Generation int       `json:"generation,omitempty"`
}

func failedListeningPreparation(preparation *ListeningPreparation) bool {
	if preparation == nil {
		return false
	}
	return domain.WorkflowRejected(preparation.State, preparation.Code) ||
		domain.WorkflowRetryable(preparation.State, preparation.Code) && preparation.Generation >= domain.MaxWorkflowGenerations
}

func productionPreparationUnavailable(preparation *ListeningPreparation, now time.Time) bool {
	return failedListeningPreparation(preparation) || preparation != nil &&
		domain.WorkflowWaiting(preparation.State) && (preparation.RetryAt.IsZero() || preparation.RetryAt.After(now))
}

type ListeningCandidate struct {
	PreparationID       string                `json:"preparation_id,omitempty"`
	ExplanationKind     string                `json:"explanation_kind,omitempty"`
	PublicationID       string                `json:"publication_id,omitempty"`
	SegmentID           string                `json:"segment_id,omitempty"`
	Coverage            domain.CoverageKey    `json:"coverage"`
	CoverageID          string                `json:"coverage_id"`
	CoverageProvenance  string                `json:"coverage_provenance"`
	StoryID             string                `json:"story_id"`
	Title               string                `json:"title"`
	Origin              string                `json:"origin"`
	Mode                string                `json:"mode"`
	Breaking            bool                  `json:"breaking"`
	FirstEligibleAt     time.Time             `json:"first_eligible_at"`
	Older               bool                  `json:"older,omitempty"`
	ScriptReady         bool                  `json:"script_ready"`
	AudioReady          bool                  `json:"audio_ready"`
	Preparation         *ListeningPreparation `json:"preparation,omitempty"`
	Selection           domain.Selection      `json:"selection"`
	Story               domain.Story          `json:"-"`
	ProgrammingExcluded bool                  `json:"-"`
	ProgrammingPosition *int                  `json:"-"`
	RecordingFallback   bool                  `json:"-"`
	PreparationNeeded   bool                  `json:"preparation_needed,omitempty"`
}

type ListeningOptions struct {
	ActivePublicationID  string          `json:"active_publication_id,omitempty"`
	PreparedCoverageIDs  []string        `json:"prepared_coverage_ids,omitempty"`
	PassedCoverageIDs    []string        `json:"passed_coverage_ids,omitempty"`
	CompletedCoverageIDs []string        `json:"completed_coverage_ids,omitempty"`
	KnownCoverageIDs     []string        `json:"known_coverage_ids,omitempty"`
	BaselineComplete     *bool           `json:"baseline_complete,omitempty"`
	Heard                map[string]bool `json:"-"`
	ActiveCoverageID     string          `json:"-"`
	PreparationDepth     *int            `json:"-"`
	// Optional background work uses the complete production rank without the
	// listener's ready-first fallback or display-batch truncation.
	RankForProduction bool `json:"-"`
}

type ListeningSelection struct {
	StationID              string               `json:"station_id"`
	At                     time.Time            `json:"at"`
	PreparationDepth       int                  `json:"preparation_depth"`
	PolicyVersion          string               `json:"policy_version"`
	State                  string               `json:"state"`
	Selected               *ListeningCandidate  `json:"selected,omitempty"`
	Upcoming               []ListeningCandidate `json:"upcoming"`
	ProductionTargets      []ListeningCandidate `json:"production_targets"`
	IncomingCount          *int                 `json:"incoming_count"`
	Incoming               []string             `json:"incoming"`
	KnownCoverage          []string             `json:"known_coverage"`
	BaselineComplete       bool                 `json:"baseline_complete"`
	CountUnavailableReason string               `json:"count_unavailable_reason,omitempty"`
}

type coverageReader interface {
	StationCoverage(context.Context, string, string) (domain.StationCoverage, error)
}

func (p *Producer) coverageForChoice(ctx context.Context, channel domain.Channel, choice selected) (domain.StationCoverage, error) {
	if choice.frame != nil {
		return choice.frame.StationCoverage(), nil
	}
	if choice.publication != nil {
		return domain.CreatorCoverage(*choice.publication), nil
	}
	var prior *domain.StationCoverage
	if choice.previous != nil {
		if reader, ok := p.Store.(coverageReader); ok {
			value, err := reader.StationCoverage(ctx, channel.ID, choice.previous.ID)
			if err != nil {
				return value, err
			}
			prior = &value
		} else {
			key := domain.CoverageKey{StationID: channel.ID, StoryID: choice.story.ID, Development: choice.previous.Development()}
			prior = &domain.StationCoverage{StationID: channel.ID, Coverage: key, CoverageID: key.ID(), Provenance: domain.CoverageLegacy, FirstEligibleAt: choice.story.LatestPublishedAt}
		}
	}
	return domain.AutomaticCoverage(channel.ID, choice.story.ID, choice.mode, prior, choice.story.LatestPublishedAt), nil
}

// reusableListeningChoice applies existing scoped evidence/context permissions
// to an unchanged immutable conversation. Settings-only cast/style changes do
// not require another explanation, while removing a cited source can require a
// scoped rewrite for an unheard listener without advancing heard coverage.
func (p *Producer) reusableListeningChoice(ctx context.Context, channel domain.Channel, choice selected) (bool, error) {
	if choice.previous == nil || choice.previous.Mode == "recap" {
		return false, nil
	}
	if choice.publication != nil {
		return true, nil
	}
	// A prompt-policy rollout replaces automatic model scripts once without
	// turning ordinary cast/style edits or literal previews into new reporting.
	if choice.previous.Review == "model-reviewed" && !IsCurrentScriptPolicy(choice.previous.WritingEvidenceVersion) {
		return false, nil
	}
	if choice.mode != "recap" {
		return false, nil
	}
	if !choice.replayEvidence {
		return false, nil
	}
	return p.reusableListeningMemories(ctx, channel, *choice.previous)
}

func (p *Producer) reusableListeningMemories(ctx context.Context, channel domain.Channel, previous domain.Segment) (bool, error) {
	allowed, err := p.scopeMemories(ctx, channel, previous.Memories)
	if err != nil {
		return false, err
	}
	if len(allowed) != len(previous.Memories) {
		return false, nil
	}
	for i := range allowed {
		if evidenceFingerprint(allowed[i].Sources) != evidenceFingerprint(previous.Memories[i].Sources) {
			return false, nil
		}
	}
	return true, nil
}

// ListeningFallbackUsable keeps an immutable recording eligible while
// replacement work is pending. Exact coverage and cached audio are
// checked by the caller; source/context revocation still takes effect here.
func (p *Producer) ListeningFallbackUsable(ctx context.Context, story domain.Story, previous domain.Segment) (bool, error) {
	channel := p.SnapshotChannel()
	if channel.ManualPublication() || previous.PublicationID != "" || previous.Mode == "recap" || previous.Review != "model-reviewed" {
		return false, nil
	}
	development, compatible := scopedDevelopment(story, previous)
	if development || !compatible {
		return false, nil
	}
	usable, err := p.fullerSnapshotsUsable(ctx, channel, story, previous)
	if err != nil || !usable {
		return false, err
	}
	return p.reusableListeningMemories(ctx, channel, previous)
}

// ReadinessRecordingUsable permits an idle station to retain its immutable
// recording through a new development. Every cited source and related-memory
// snapshot must still be authorized by the current station configuration.
func (p *Producer) ReadinessRecordingUsable(ctx context.Context, story domain.Story, previous domain.Segment) (bool, error) {
	channel := p.SnapshotChannel()
	if channel.ManualPublication() || previous.PublicationID != "" || previous.Mode == "recap" || previous.Review != "model-reviewed" {
		return false, nil
	}
	snapshot := domain.Story{AcquisitionScope: story.AcquisitionScope, Sources: previous.Sources}
	allowed, err := p.scopeStories(ctx, channel, []domain.Story{snapshot})
	if err != nil || len(allowed) != 1 {
		return false, err
	}
	if evidenceFingerprint(allowed[0].Sources) != evidenceFingerprint(previous.Sources) {
		return false, nil
	}
	return p.reusableListeningMemories(ctx, channel, previous)
}

// ListeningPool uses the producer's authoritative scoped eligibility and
// development rules. It performs no memory recall, writes, generation, or
// worker activation. Automatic unchanged coverage reuses its exact publication
// even if new settings would prefer another cast; listening does not regenerate
// already published coverage solely to satisfy a style preference.
func (p *Producer) ListeningPool(ctx context.Context, actor string, admin bool, now time.Time) ([]ListeningCandidate, error) {
	return p.ListeningPoolWithHistory(ctx, actor, admin, now, nil)
}

type readinessWindowKey struct{}

// WithReadinessWindow bounds optional preparation reads to fresh reporting,
// including the cache and exact-publication checks reached during dispatch.
// Ordinary listener selection retains its complete eligible story pool.
func WithReadinessWindow(ctx context.Context) context.Context {
	return context.WithValue(ctx, readinessWindowKey{}, true)
}

func readinessWindow(ctx context.Context) bool {
	value, _ := ctx.Value(readinessWindowKey{}).(bool)
	return value
}

// ReadinessPool shares listening eligibility, immutable coverage and scoring;
// only fresh, approved candidates enter optional preparation.
func (p *Producer) ReadinessPool(ctx context.Context, actor string, admin bool, now time.Time, heard map[string]bool) ([]ListeningCandidate, error) {
	return p.ListeningPoolWithHistory(WithReadinessWindow(ctx), actor, admin, now, heard)
}

func (p *Producer) ListeningPoolWithHistory(ctx context.Context, actor string, admin bool, now time.Time, heard map[string]bool) ([]ListeningCandidate, error) {
	ctx, err := p.PinDeveloperSettings(ctx)
	if err != nil {
		return nil, err
	}
	channel := p.SnapshotChannel()
	choices, _, _, err := p.candidates(ctx, channel, now)
	if err != nil {
		return nil, err
	}
	values := make([]ListeningCandidate, 0, len(choices))
	for _, choice := range choices {
		if choice.publication != nil && !domain.CanReadPublication(channel, *choice.publication, actor, admin) {
			continue
		}
		coverage, err := p.coverageForChoice(ctx, channel, choice)
		if err != nil {
			return nil, err
		}
		age := now.Sub(coverage.FirstEligibleAt)
		if readinessWindow(ctx) && (coverage.FirstEligibleAt.IsZero() || age < 0 || age >= domain.FreshWindow || heard[coverage.CoverageID]) {
			continue
		}
		breaking := choice.story.Breaking && !coverage.FirstEligibleAt.IsZero() && age >= 0 && age < domain.FreshWindow
		if breaking && choice.mode == "recap" && choice.previous != nil && choice.publication == nil {
			// Preserve the first publication's priority, without letting a later
			// editorial flag manufacture breaking status for unchanged coverage.
			_, show, err := p.Store.PublishedStationSegment(ctx, channel.ID, choice.previous.ID)
			if err != nil {
				return nil, err
			}
			breaking = false
			for _, item := range show.Items {
				if item.SegmentID == choice.previous.ID {
					breaking = item.Breaking
					break
				}
			}
		}
		value := ListeningCandidate{Coverage: coverage.Coverage, CoverageID: coverage.CoverageID, CoverageProvenance: coverage.Provenance, StoryID: choice.story.ID, Title: choice.story.Title, Origin: domain.OriginReported, Mode: choice.mode, Breaking: breaking, FirstEligibleAt: coverage.FirstEligibleAt, Selection: choice.selection, Story: choice.story}
		if choice.story.Origin == domain.OriginAgentSession {
			value.Origin = domain.OriginAgentSession
		}
		if choice.frame != nil {
			value.Origin = domain.OriginFrame
			explanation, _, preparationID, err := p.framePreparationForHistory(ctx, channel, *choice.frame, heard)
			if err != nil {
				return nil, err
			}
			value.ExplanationKind = explanation.Kind
			value.PreparationID = preparationID
			variant, err := p.Store.(storylineStore).FrameVariant(ctx, value.PreparationID)
			if err == nil {
				value.ScriptReady = true
				value.SegmentID = variant.SegmentID
				value.PublicationID = domain.AutomaticPublicationID(channel.ID, variant.SegmentID)
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			values = append(values, value)
			continue
		}
		reusable, err := p.reusableListeningChoice(ctx, channel, choice)
		if err != nil {
			return nil, err
		}
		if choice.publication != nil {
			value.PublicationID, value.SegmentID = choice.publication.ID, choice.previous.ID
			value.Origin, value.ScriptReady = choice.publication.Origin, true
		} else if reusable {
			// The exact previous conversation is eligible. Its pinned sources,
			// cast and coverage remain authoritative until a real update exists.
			value.SegmentID = choice.previous.ID
			value.PublicationID = domain.AutomaticPublicationID(channel.ID, choice.previous.ID)
			if reader, ok := p.Store.(coverageReader); ok {
				mapped, err := reader.StationCoverage(ctx, channel.ID, choice.previous.ID)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return nil, err
				}
				if err == nil {
					value.PublicationID, value.Coverage, value.CoverageID = mapped.PublicationID, mapped.Coverage, mapped.CoverageID
					value.CoverageProvenance, value.FirstEligibleAt = mapped.Provenance, mapped.FirstEligibleAt
				}
			}
			value.ScriptReady = true
		}
		values = append(values, value)
	}
	for i := range values {
		values[i] = ListeningCandidateAt(values[i], now)
	}
	return p.listeningProgramming(ctx, channel, values)
}

// ListeningCandidateAt projects age from the immutable coverage clock, including
// unchanged recaps. Selection, preparation and status share it without writes.
func ListeningCandidateAt(value ListeningCandidate, now time.Time) ListeningCandidate {
	age := now.Sub(value.FirstEligibleAt)
	value.Older = !value.FirstEligibleAt.IsZero() && age >= domain.FreshWindow
	value.Selection.AgeHours = age.Hours()
	value.Selection.Score.Freshness = selectionFreshness(age.Hours(), value.Breaking)
	value.Selection.Score.Total = selectionTotal(value.Selection.Score)
	return value
}

func coverageSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

// ListeningCandidateEligible shares persistent coverage and programming
// eligibility between ordinary selection and exact continuation checks.
// Callers choose the heard projection; active and run-local exclusions are
// additional selection concerns.
func ListeningCandidateEligible(channel domain.Channel, value ListeningCandidate, heard map[string]bool) bool {
	return (!channel.ManualPublication() || !value.ProgrammingExcluded) && !heard[value.CoverageID]
}

// SelectListening is pure. It excludes exact active publication coverage,
// durable heard coverage and this client's pending completion facts. Passed
// items are deferred for this invocation only. Arrival relative to a complete
// client baseline is distinct from immutable news age and from readiness.
// Within each readiness group, explicit owner entries lead in their running
// order, followed by shared scoring/diversity without station coverage mode.
func SelectListening(channel domain.Channel, pool []ListeningCandidate, options ListeningOptions, now time.Time) ListeningSelection {
	depth := domain.DefaultDeveloperSettings().PreparationDepth
	if options.PreparationDepth != nil {
		depth = max(0, min(2, *options.PreparationDepth))
	}
	result := ListeningSelection{StationID: channel.ID, At: now.UTC(), PolicyVersion: ListeningPolicyVersion, PreparationDepth: depth, State: "caught_up", Upcoming: []ListeningCandidate{}, ProductionTargets: []ListeningCandidate{}, Incoming: []string{}, KnownCoverage: []string{}, BaselineComplete: true}
	known, passed, completed := coverageSet(options.KnownCoverageIDs), coverageSet(options.PassedCoverageIDs), coverageSet(options.CompletedCoverageIDs)
	poolIDs, active := map[string]bool{}, map[string]bool{}
	if options.ActiveCoverageID != "" {
		active[options.ActiveCoverageID] = true
	}
	// A complete run baseline is a union, not merely the latest eligible pool.
	// Temporary source/config exclusion cannot turn the same coverage into a
	// new arrival when it returns. Overflow is explicit rather than truncation.
	if options.BaselineComplete != nil && *options.BaselineComplete {
		for _, id := range options.KnownCoverageIDs {
			if !poolIDs[id] {
				poolIDs[id] = true
				result.KnownCoverage = append(result.KnownCoverage, id)
			}
		}
	}
	for _, value := range pool {
		if !poolIDs[value.CoverageID] {
			poolIDs[value.CoverageID] = true
			result.KnownCoverage = append(result.KnownCoverage, value.CoverageID)
		}
		if value.PublicationID != "" && value.PublicationID == options.ActivePublicationID {
			active[value.CoverageID] = true
		}
	}
	if len(result.KnownCoverage) > ListeningBaselineLimit {
		result.BaselineComplete, result.KnownCoverage = false, []string{}
		result.CountUnavailableReason = "pool_exceeds_baseline_bound"
	} else if options.BaselineComplete != nil && !*options.BaselineComplete {
		result.BaselineComplete = false
		result.CountUnavailableReason = "client_baseline_incomplete"
	} else {
		zero := 0
		result.IncomingCount = &zero
	}
	arrivalBaseline := options.BaselineComplete != nil && *options.BaselineComplete && result.BaselineComplete
	choices := []selected{}
	readyChoices, pendingChoices, unavailableChoices := []selected{}, []selected{}, []selected{}
	pinned := coverageSet(options.PreparedCoverageIDs)
	eligiblePins := map[string]ListeningCandidate{}
	byCoverage := map[string]ListeningCandidate{}
	deferred, remaining := 0, 0
	for _, value := range pool {
		if !ListeningCandidateEligible(channel, value, options.Heard) || active[value.CoverageID] || completed[value.CoverageID] {
			continue
		}
		if _, exists := byCoverage[value.CoverageID]; exists {
			continue
		}
		value = ListeningCandidateAt(value, now)
		byCoverage[value.CoverageID] = value
		remaining++
		if passed[value.CoverageID] {
			deferred++
			continue
		}
		arrived := arrivalBaseline && !known[value.CoverageID]
		if arrived && result.IncomingCount != nil {
			result.Incoming = append(result.Incoming, value.CoverageID)
		}
		if !channel.ManualPublication() && pinned[value.CoverageID] {
			eligiblePins[value.CoverageID] = value
		}
		// Heard coverage owns eligibility; preparing an unheard story must not
		// lower its rank by changing the producer's station coverage mode.
		selection := value.Selection
		selection.Score.Mode = 0
		selection.Score.Total = selectionTotal(selection.Score)
		choice := selected{story: value.Story, mode: "recap", score: selection.Score.Total, selection: selection, evidenceKey: value.CoverageID}
		choices = append(choices, choice)
		if value.ScriptReady && value.AudioReady {
			readyChoices = append(readyChoices, choice)
		} else if failedListeningPreparation(value.Preparation) {
			unavailableChoices = append(unavailableChoices, choice)
		} else {
			pendingChoices = append(pendingChoices, choice)
		}
	}
	if result.IncomingCount != nil {
		*result.IncomingCount = len(result.Incoming)
	}
	policy := channel.CurationSettings()
	batchSize := max(policy.StoriesPerShow, depth)
	if options.RankForProduction {
		// Background readiness needs the full order for its 2N margin rather
		// than the listener-facing display batch.
		batchSize = len(pool)
	}
	rank := func(candidates []selected) []ListeningCandidate {
		values := []ListeningCandidate{}
		for _, choice := range selectListeningRundown(channel, candidates, byCoverage, len(candidates)) {
			value := byCoverage[choice.evidenceKey]
			value.Selection = choice.selection
			values = append(values, value)
		}
		return values
	}
	var ordered []ListeningCandidate
	if options.RankForProduction {
		ordered = rank(choices)
		available := ordered[:0]
		for _, value := range ordered {
			if !productionPreparationUnavailable(value.Preparation, now) {
				available = append(available, value)
			}
		}
		ordered = available
	} else {
		// Rank every readiness group before the display batch. Unplayed pending
		// stories cannot impose a diversity penalty on the playable lineup.
		ordered = append(rank(readyChoices), rank(pendingChoices)...)
		ordered = append(ordered, rank(unavailableChoices)...)
	}
	if len(eligiblePins) > 0 {
		// Only breaking coverage within FreshWindow can interrupt retained order.
		// Clock/score drift alone cannot discard already requested work.
		injected, rest := []ListeningCandidate{}, []ListeningCandidate{}
		for _, value := range ordered {
			if pinned[value.CoverageID] {
				continue
			}
			age := now.Sub(value.FirstEligibleAt)
			if value.Breaking && !value.FirstEligibleAt.IsZero() && age >= 0 && age < domain.FreshWindow {
				injected = append(injected, value)
			} else {
				rest = append(rest, value)
			}
		}
		ordered = injected
		for _, id := range options.PreparedCoverageIDs {
			if value, ok := eligiblePins[id]; ok {
				value.Selection.Score.Mode = 0
				value.Selection.Score.Total = selectionTotal(value.Selection.Score)
				ordered = append(ordered, value)
			}
		}
		ordered = append(ordered, rest...)
	}
	ready, pending, unavailable := []ListeningCandidate{}, []ListeningCandidate{}, []ListeningCandidate{}
	for _, value := range ordered {
		if value.ScriptReady && value.AudioReady {
			ready = append(ready, value)
		} else if failedListeningPreparation(value.Preparation) {
			unavailable = append(unavailable, value)
		} else {
			pending = append(pending, value)
			if len(result.ProductionTargets) < depth && !productionPreparationUnavailable(value.Preparation, now) {
				result.ProductionTargets = append(result.ProductionTargets, value)
			}
		}
	}
	// Readiness changes playback order, never news age, arrival counts or heard
	// coverage. Pending higher-ranked stories keep their own production window
	// and regain their ordinary priority at the next boundary once recorded.
	if !options.RankForProduction {
		ordered = append(ready, pending...)
		ordered = append(ordered, unavailable...)
	}
	if len(ordered) > batchSize {
		ordered = ordered[:batchSize]
	}
	if len(ordered) > 0 {
		result.Selected = &ordered[0]
		result.State = "preparing"
		if ordered[0].ScriptReady && ordered[0].AudioReady {
			result.State = "ready"
		}
		result.Upcoming = append(result.Upcoming, ordered[1:]...)
	} else if remaining > 0 && deferred == remaining {
		result.State = "passed_for_now"
	}
	return result
}
