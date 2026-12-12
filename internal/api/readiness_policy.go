package api

import (
	"context"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
)

// Policy and measurements share one projection between the loop and owner API.
// They remain outside Channel and the immutable recording identity.
type readinessState struct {
	Revision   store.ReadinessRevision
	Sessions   []domain.ReadinessSession
	Stage      domain.ReadinessStage
	Target     int
	Hour       *int
	Zone       *time.Location
	Enabled    bool
	Stopped    bool
	Budget     domain.ReadinessBudget
	ShareUsed  *float64
	NextFillAt *time.Time
	CanFill    bool
}

type readinessPreparationKey struct{}

func storeReadinessPreparation(state readinessState, candidate editorial.ListeningCandidate, now time.Time) store.ReadinessPreparation {
	return store.ReadinessPreparation{StationID: candidate.Coverage.StationID, StoryID: candidate.StoryID, CoverageID: candidate.CoverageID, Stage: state.Stage, Target: state.Target, StartedAt: now}
}

func (s *Server) recordReadinessPreparation(ctx context.Context, operation string) error {
	value, ok := ctx.Value(readinessPreparationKey{}).(store.ReadinessPreparation)
	if !ok {
		return nil
	}
	value.OperationID = operation
	return s.Store.RecordReadinessPreparation(ctx, value)
}

func (s *Server) readinessPolicyState(ctx context.Context, station string, now time.Time) (readinessState, error) {
	var value readinessState
	var err error
	value.Revision, err = s.Store.StationReadiness(ctx, station)
	if err != nil {
		return value, err
	}
	value.Sessions, err = s.Store.ReadinessSessions(ctx, station, now)
	if err != nil {
		return value, err
	}
	policy, err := s.Store.ProductionPolicy(ctx)
	if err != nil {
		return value, err
	}
	developer, err := s.Store.DeveloperSettings(ctx)
	if err != nil {
		return value, err
	}
	value.Zone, value.Stopped = time.UTC, policy.Stopped
	value.Enabled = developer.PrepareStories == "ahead_of_time"
	if policy.Weekly != nil {
		value.Zone, err = time.LoadLocation(policy.Weekly.ZoneAt(now))
		if err != nil {
			return value, err
		}
	}
	value.Stage = domain.ReadinessStageFor(value.Revision.Readiness, value.Sessions, now)
	value.Hour = domain.UsualTuneInHour(value.Sessions, now, value.Zone)
	value.Target = domain.ReadinessTarget(value.Revision.Readiness, value.Stage, now, value.Hour, value.Zone)
	if policy.Weekly != nil {
		weekStart, weekEnd := policy.Weekly.Window(now)
		dayStart, dayEnd := domain.ReadinessDayWindow(now, value.Zone)
		spend, err := s.Store.ReadinessAheadSpend(ctx, station, weekStart, weekEnd, dayStart, dayEnd)
		if err != nil {
			return value, err
		}
		limit := policy.Weekly.Effective(station)
		value.Budget = domain.ReadinessAheadBudget(value.Revision.Readiness, int64(limit), int64(spend.WeekMicroUSD), int64(spend.DayMicroUSD))
		if limit > 0 && spend.WeekUnknownCharges == 0 {
			used := float64(spend.WeekMicroUSD) / float64(limit)
			value.ShareUsed = &used
		}
		// Unknown attempts cannot be assumed free. Admission's weekly limit
		// remains authoritative; optional work waits for a known allowance.
		if !value.Budget.CanPrepare || spend.WeekUnknownCharges > 0 || spend.DayUnknownCharges > 0 {
			value.Budget.CanPrepare = false
			value.NextFillAt = &dayEnd
		}
	}
	value.CanFill = value.Enabled && !value.Stopped && value.Target > 0 && value.Budget.CanPrepare
	if !value.Enabled || value.Stopped || value.Target == 0 {
		value.NextFillAt = nil
	}
	return value, nil
}

// The idle cadence is checked once before a fill, so all missing slots belong
// to that fill. Per-story permission checks must not throttle their own batch.
func (s *Server) readinessFillTime(ctx context.Context, station string, state *readinessState, now time.Time) error {
	if !state.CanFill {
		return nil
	}
	if state.Stage == domain.ReadinessIdle && state.Revision.Readiness.Preset != domain.ReadinessAlwaysReady {
		last, err := s.Store.LastReadinessPreparation(ctx, station)
		if err != nil {
			return err
		}
		if next := last.Add(domain.IdleRefresh); !last.IsZero() && now.Before(next) {
			state.NextFillAt, state.CanFill = &next, false
			return nil
		}
	}
	state.NextFillAt = &now
	return nil
}

var errReadinessPreempted = errors.New("background readiness policy stopped preparation")

func readinessPreemptedOperation(operation domain.WorkflowOperation) bool {
	return domain.WorkflowStatusClosed(operation.Status) && operation.Code == "background_preempted"
}

func (s *Server) recheckBackgroundReadiness(ctx context.Context, station string) error {
	if !usage.IsBackground(ctx) {
		return nil
	}
	state, err := s.readinessPolicyState(ctx, station, s.now())
	if err != nil {
		return err
	}
	if !state.Enabled || state.Target == 0 {
		return errReadinessPreempted
	}
	return nil
}

// Retirement uses the same atomic check as readiness preemption: listener
// promotion after this read must retain the original operation.
func (s *Server) retireObsoleteReadinessWorkflows(ctx context.Context, channel domain.Channel, operations []domain.WorkflowOperation) error {
	for _, operation := range operations {
		// A concurrent save can create a newer operation after this snapshot.
		if operation.Background && operation.SettingsVersion < channel.SettingsVersion {
			preempted, err := s.Store.PreemptBackgroundWorkflow(ctx, operation.ID, s.now())
			if err != nil {
				return err
			}
			if preempted {
				if _, err := s.finishProductionWorkflow(ctx, workflows.FinishRef{OperationRef: workflows.OperationRef{ID: operation.ID}, State: domain.WorkflowStatusCanceled, Code: "background_preempted"}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *Server) readinessWorkflowCurrent(ctx context.Context, producer *editorial.Producer, operation domain.WorkflowOperation, pool []editorial.ListeningCandidate) bool {
	if operation.SettingsVersion != producer.SnapshotChannel().SettingsVersion {
		return false
	}
	// Work outside the bounded fresh pool still occupies optional capacity
	// while its station settings are current. Within the pool, only the exact
	// recording identity can satisfy a candidate's preparation.
	matchedStory := false
	for _, candidate := range pool {
		if operation.ResourceID == candidate.StoryID {
			matchedStory = true
			if operation.BaseID == s.stationWorkflowID(ctx, producer, candidate) {
				return true
			}
		}
	}
	return !matchedStory
}

// Only the bounded fresh pool reaches these per-story recording/workflow reads.
func (s *Server) readinessCandidates(ctx context.Context, producer *editorial.Producer, state readinessState, actor string) ([]editorial.ListeningCandidate, int, int, error) {
	channel, now := producer.SnapshotChannel(), s.now()
	heard, err := s.Store.RegularsHeardCoverage(ctx, channel.ID, state.Sessions, now)
	if err != nil {
		return nil, 0, 0, err
	}
	// The regulars' intersection suppresses exact coverage below; it must not
	// personalize the shared frame variant or diverge from dispatch's empty
	// listening history. A new listener still needs the full explanation.
	pool, err := producer.ReadinessPool(ctx, actor, false, now, nil)
	if err != nil {
		return nil, 0, 0, err
	}
	operations, err := s.Store.ReadinessWorkflows(ctx, channel.ID, now)
	if err != nil {
		return nil, 0, 0, err
	}
	inProgress := map[string]bool{}
	jobs := map[string]bool{}
	current := operations[:0]
	for _, operation := range operations {
		if !s.readinessWorkflowCurrent(ctx, producer, operation, pool) {
			continue
		}
		current = append(current, operation)
		if operation.Background {
			inProgress[operation.ID] = true
		}
	}
	operations = current
	if !s.durableWorkflowsEnabled() && s.Audio != nil {
		jobs = s.Audio.StationPreparationJobs(channel.ID)
		for identity, background := range jobs {
			if background {
				inProgress[identity] = true
			}
		}
	}
	for i := range pool {
		candidate := &pool[i]
		if s.durableWorkflowsEnabled() {
			operation, err := s.Store.LatestWorkflow(ctx, s.stationWorkflowID(ctx, producer, *candidate))
			if err == nil {
				candidate.Preparation, err = s.workflowPreparationProjection(ctx, operation)
			}
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, 0, 0, err
			}
		}
		if candidate.ScriptReady && s.Audio != nil && s.Audio.SpeechProvider(ctx) != nil {
			segment, err := s.Store.Segment(ctx, candidate.SegmentID)
			if err != nil {
				return nil, 0, 0, err
			}
			_, err = s.Audio.SegmentAssetContext(ctx, segment, s.segmentCast(segment), "")
			if err != nil && !errors.Is(err, audio.ErrNotReady) {
				return nil, 0, 0, err
			}
			candidate.AudioReady = err == nil
		}
		// Developments replace idle recordings only when the owner explicitly
		// chose immediate updates. The prior immutable audience still applies.
		if !candidate.AudioReady && state.Stage != domain.ReadinessListeningNow && domain.EffectiveReadinessPolicy(state.Revision.Readiness).UpdateWhen == domain.ReadinessUpdateWhenListening {
			if err := s.readinessEarlierRecording(ctx, producer, candidate, actor); err != nil {
				return nil, 0, 0, err
			}
		}
	}
	selection := editorial.SelectListening(channel, pool, editorial.ListeningOptions{RankForProduction: true, Heard: heard}, now)
	ordered := selection.Upcoming
	if selection.Selected != nil {
		ordered = append([]editorial.ListeningCandidate{*selection.Selected}, ordered...)
	}
	// SelectListening's display batch is deliberately bounded. Readiness needs
	// the full production ranking, including its 2N ready-count margin.
	ready := 0
	for i, candidate := range ordered {
		if candidate.AudioReady && i < domain.ReadinessReadyMargin*state.Target {
			ready++
		}
		if !candidate.AudioReady {
			identity := s.stationWorkflowID(ctx, producer, candidate)
			for _, operation := range operations {
				if operation.BaseID == identity {
					inProgress[operation.ID] = true
				}
			}
			recordingIdentity := s.stationRecordingIdentity(ctx, channel, producer, candidate)
			if _, ok := jobs[recordingIdentity]; ok {
				inProgress[recordingIdentity] = true
			}
		}
	}
	return ordered, ready, len(inProgress), nil
}

func (s *Server) readinessEarlierRecording(ctx context.Context, producer *editorial.Producer, candidate *editorial.ListeningCandidate, actor string) error {
	if s.Audio == nil || s.Audio.SpeechProvider(ctx) == nil {
		return nil
	}
	channel := producer.SnapshotChannel()
	segment, err := s.Store.LastPublishedSegment(ctx, candidate.StoryID, channel.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	coverage, err := s.Store.StationCoverage(ctx, channel.ID, segment.ID)
	if err != nil {
		return err
	}
	usable, err := producer.ReadinessRecordingUsable(ctx, candidate.Story, segment)
	if err != nil || !usable {
		return err
	}
	allowed, err := s.canReadStationSegment(ctx, channel.ID, segment.ID, actor, false)
	if err != nil || !allowed {
		return err
	}
	_, err = s.Audio.SegmentAssetContext(ctx, segment, s.segmentCast(segment), "")
	if errors.Is(err, audio.ErrNotReady) {
		return nil
	}
	if err != nil {
		return err
	}
	candidate.Coverage, candidate.CoverageID = coverage.Coverage, coverage.CoverageID
	candidate.SegmentID, candidate.PublicationID = segment.ID, coverage.PublicationID
	candidate.ScriptReady, candidate.AudioReady = true, true
	return nil
}
