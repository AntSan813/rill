package api

import (
	"context"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/usage"
)

func (s *Server) wakeDeveloperPreparation() {
	s.newsMu.RLock()
	wake := s.developerPreparationWake
	s.newsMu.RUnlock()
	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (s *Server) cancelDeveloperPreparation() {
	s.developerPreparationMu.Lock()
	defer s.developerPreparationMu.Unlock()
	if s.developerPreparationCancel != nil {
		s.developerPreparationCancel()
	}
}

// A listener joins useful work for its exact target. A different target cancels
// optional work before it can occupy that station's writer mutex or dispatch
// another provider attempt.
func (s *Server) prioritizeListeningPreparation(identity string) {
	s.developerPreparationMu.Lock()
	defer s.developerPreparationMu.Unlock()
	if s.developerPreparationCancel == nil {
		return
	}
	if identity == s.developerPreparationIdentity {
		usage.PromoteBackground(s.developerPreparationContext)
	} else {
		s.developerPreparationCancel()
	}
}

func (s *Server) runDeveloperPreparation(ctx context.Context, interval time.Duration, wake <-chan struct{}) {
	for {
		s.prepareDeveloperStories(ctx)
		timer := time.NewTimer(min(interval, domain.ReadinessLoopInterval))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-wake:
			timer.Stop()
		}
	}
}

// One serial pass judges recent stories and fills policy targets through the
// same shared preparation path used by explicit listening.
func (s *Server) prepareDeveloperStories(ctx context.Context) {
	if !s.developerPreparationCycleMu.TryLock() {
		return
	}
	defer s.developerPreparationCycleMu.Unlock()
	if s.Audio == nil || ctx.Err() != nil {
		return
	}
	settings, err := s.Store.DeveloperSettings(ctx)
	if err != nil || settings.PrepareStories != "ahead_of_time" {
		return
	}
	now := s.now()
	channels, err := s.Store.RecentlyPlayedChannels(ctx, now.Add(-editorial.JudgeStationLookback))
	if err != nil {
		return
	}
	ctx = editorial.WithStoryJudgePass(ctx)
	judgeRemaining := editorial.JudgeBatchPerPass
	for _, channel := range channels {
		if ctx.Err() != nil {
			return
		}
		judged, err := s.prepareDeveloperStation(ctx, channel, judgeRemaining)
		judgeRemaining -= judged
		if err != nil && !errors.Is(err, context.Canceled) && s.Logger != nil {
			s.Logger.Debug("optional story preparation deferred", "station_id", channel.ID)
		}
		if errors.Is(err, context.Canceled) {
			return
		}
	}
}

func (s *Server) prepareDeveloperStation(ctx context.Context, channel domain.Channel, judgeLimit int) (int, error) {
	producer, err := s.channelProducer(ctx, channel.ID)
	if err != nil {
		return 0, err
	}
	actor := channel.OwnerID
	if actor == "system" {
		actor = ""
	}
	work := usage.WithBackground(s.pinModels(ctx))
	work = editorial.WithListeningHistory(work, "")
	work, err = producer.PinDeveloperSettings(work)
	if err != nil {
		return 0, err
	}
	current, err := producer.WorkflowDeveloperSettings(work)
	if err != nil || current.PrepareStories != "ahead_of_time" {
		return 0, err
	}
	if err := s.stationProductionCapability(work, channel.ID); err != nil {
		return 0, err
	}
	operations, err := s.Store.ReadinessWorkflows(work, channel.ID, s.now())
	if err != nil {
		return 0, err
	}
	if err := s.retireObsoleteReadinessWorkflows(work, producer.SnapshotChannel(), operations); err != nil {
		return 0, err
	}
	work, cancel := context.WithCancel(work)
	s.developerPreparationMu.Lock()
	s.developerPreparationCancel = cancel
	// During judging, any explicit listener target takes precedence.
	s.developerPreparationIdentity, s.developerPreparationContext = "", work
	s.developerPreparationMu.Unlock()
	s.newsMu.Lock()
	s.news.Producing = true
	s.newsMu.Unlock()
	defer func() {
		cancel()
		s.developerPreparationMu.Lock()
		s.developerPreparationCancel = nil
		s.developerPreparationIdentity, s.developerPreparationContext = "", nil
		s.developerPreparationMu.Unlock()
		s.newsMu.Lock()
		s.news.Producing = false
		s.newsMu.Unlock()
	}()
	recheck := func(jobCtx context.Context) error {
		current, err := s.Store.DeveloperSettings(jobCtx)
		if err != nil {
			return err
		}
		if usage.IsBackground(jobCtx) && current.PrepareStories != "ahead_of_time" {
			return context.Canceled
		}
		return s.stationProductionCapability(jobCtx, channel.ID)
	}
	judged, judgeErr := producer.JudgeNewStories(work, actor, false, judgeLimit, recheck)
	if work.Err() != nil {
		return judged, work.Err()
	}
	if errors.Is(judgeErr, context.Canceled) {
		return judged, judgeErr
	}
	state, err := s.readinessPolicyState(work, channel.ID, s.now())
	if err != nil {
		return judged, errors.Join(judgeErr, err)
	}
	if err := s.readinessFillTime(work, channel.ID, &state, s.now()); err != nil {
		return judged, err
	}
	if !state.CanFill {
		return judged, judgeErr
	}
	work = editorial.WithReadinessWindow(work)
	candidates, ready, progress, err := s.readinessCandidates(work, producer, state, actor)
	if err != nil {
		return judged, errors.Join(judgeErr, err)
	}
	slots := ready + progress
	for _, candidate := range candidates {
		if slots >= state.Target {
			break
		}
		if candidate.AudioReady || candidate.Preparation != nil && !domain.WorkflowStatusClosed(candidate.Preparation.State) {
			continue
		}
		// Re-read spend and policy before every new intent. The idle cadence
		// applies to this whole fill, not separately to each story in it.
		current, err := s.readinessPolicyState(work, channel.ID, s.now())
		if err != nil {
			return judged, err
		}
		if !usage.IsBackground(work) || !current.CanFill || slots >= current.Target {
			break
		}
		if s.durableWorkflowsEnabled() && !candidate.ScriptReady && !producer.ReserveBackgroundStoryJudgment(work, candidate.Story, s.now()) {
			break
		}
		s.developerPreparationMu.Lock()
		s.developerPreparationIdentity = s.stationRecordingIdentity(work, producer.SnapshotChannel(), producer, candidate)
		s.developerPreparationMu.Unlock()
		storyWork := context.WithValue(work, readinessPreparationKey{}, storeReadinessPreparation(current, candidate, s.now()))
		result, err := s.prepareStationRecording(storyWork, producer, candidate, actor, false, func(job context.Context) error {
			if err := recheck(job); err != nil {
				return err
			}
			return s.recheckBackgroundReadiness(job, channel.ID)
		})
		if work.Err() != nil {
			return judged, work.Err()
		}
		if err == nil && result.RecordingError == nil || s.durableWorkflowsEnabled() && errors.Is(err, audio.ErrNotReady) {
			slots++
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, errReadinessPreempted) {
			return judged, err
		}
		if blocked, ok := usage.Blocked(err); ok && blocked.Code == "generation_busy" {
			break
		}
		if !usage.IsBackground(work) {
			break
		}
	}
	return judged, judgeErr
}
