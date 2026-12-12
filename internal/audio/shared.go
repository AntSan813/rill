package audio

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

type recordingJob struct {
	done    chan struct{}
	result  recordingResult
	err     error
	work    context.Context
	preempt context.CancelCauseFunc
}

var ErrBackgroundPreempted = fmt.Errorf("background recording yielded to a listener: %w", context.Canceled)

// StationPreparationJobs is a read-only view of composite jobs. Child speech
// jobs have their own stage and must not count as a second preparation.
func (m *Manager) StationPreparationJobs(station string) map[string]bool {
	m.jobsMu.Lock()
	defer m.jobsMu.Unlock()
	result := map[string]bool{}
	for key, job := range m.jobs {
		scope := usage.Scope(job.work)
		if scope.StationID == station && scope.Stage == "" {
			result[key] = usage.IsBackground(job.work)
		}
	}
	return result
}

type recordingResult struct {
	asset   Asset
	station StationRecording
}

// StartTask retains one bounded, station-owned preparation through the same
// lifecycle and shutdown drain as recordings. Callers own admission and durable
// deduplication/result receipts, so the callback must not depend on acquiring a
// second recording claim: it also owns capacity release and receipt cleanup.
func (m *Manager) StartTask(ctx context.Context, identity string, prepare func(context.Context) error) error {
	ctx = m.PinModels(ctx)
	_, err := m.startJob(ctx, identity, func(jobCtx context.Context) (recordingResult, error) {
		return recordingResult{}, prepare(jobCtx)
	})
	return err
}

// StationRecording retains the exact publication produced before speech.
// A speech failure leaves that publication available for an explicit retry.
type StationRecording struct {
	Show           domain.Show
	Segment        domain.Segment
	Story          domain.Story
	Asset          Asset
	RecordingError error
}

// PrepareRecording lets a small recording include its script preparation in
// the same station-owned lifecycle as speech. Its identity is separate from
// the final WAV key, which also includes the resulting immutable text.
func (m *Manager) PrepareRecording(ctx context.Context, identity string, prepare func(context.Context) (Asset, error)) (Asset, error) {
	ctx = m.PinModels(ctx)
	return m.sharedRecording(ctx, identity, prepare)
}

// PrepareStationRecording shares an explicitly requested, missing station
// conversation through publication and speech. Callers check the published
// cache before using this preparation identity; it is not a WAV cache key.
func (m *Manager) PrepareStationRecording(ctx context.Context, identity string, cached func(context.Context) (StationRecording, error), prepare func(context.Context) (StationRecording, error)) (StationRecording, error) {
	observedAt := time.Now().UTC()
	ctx = m.PinModels(ctx)
	if err := ctx.Err(); err != nil {
		return StationRecording{}, err
	}
	if result, err := cached(ctx); !errors.Is(err, ErrNotReady) {
		return result, err
	}
	result, err := m.sharedJobAt(ctx, identity, observedAt, func(jobCtx context.Context) (recordingResult, error) {
		station, err := prepare(jobCtx)
		return recordingResult{station: station}, err
	})
	// A job can finish between the cache read and admission. Resolve an
	// admission denial against the completed cache outside jobsMu, preserving
	// authorized cached reads under Stop and exhausted allowances.
	if _, blocked := usage.Blocked(err); blocked {
		if saved, cacheErr := cached(ctx); !errors.Is(cacheErr, ErrNotReady) {
			return saved, cacheErr
		}
	}
	return result.station, err
}

// JoinStationRecording is read-only. A published script can join a composite
// before its inner WAV job has been registered, without another admission.
func (m *Manager) JoinStationRecording(ctx context.Context, identity string) (StationRecording, bool, error) {
	if err := ctx.Err(); err != nil {
		return StationRecording{}, false, err
	}
	m.jobsMu.Lock()
	job := m.jobs[identity]
	m.jobsMu.Unlock()
	if job == nil {
		return StationRecording{}, false, nil
	}
	result, err := waitRecordingJob(ctx, job)
	return result.station, true, err
}

// A recording belongs to the station, not the browser that first requested it.
// Concurrent listeners wait on one job; leaving the station cancels that
// listener's wait while already requested work finishes into the shared cache.
func (m *Manager) sharedRecording(ctx context.Context, key string, render func(context.Context) (Asset, error)) (Asset, error) {
	observedAt := time.Now().UTC()
	if err := ctx.Err(); err != nil {
		return Asset{}, err
	}
	if asset, err := m.lookup(key); err == nil {
		return asset, nil
	} else if !errors.Is(err, ErrNotReady) {
		return Asset{}, err
	}
	result, err := m.sharedJobAt(ctx, key, observedAt, func(jobCtx context.Context) (recordingResult, error) {
		asset, err := render(jobCtx)
		return recordingResult{asset: asset}, err
	})
	return result.asset, err
}

// SharedJobLimit bounds one shared preparation job, including writing, review
// and speech, however long its first requester waits.
const SharedJobLimit = 10 * time.Minute

func (m *Manager) sharedJob(ctx context.Context, key string, prepare func(context.Context) (recordingResult, error)) (recordingResult, error) {
	return m.sharedJobAt(ctx, key, time.Now().UTC(), prepare)
}

func (m *Manager) sharedJobAt(ctx context.Context, key string, observedAt time.Time, prepare func(context.Context) (recordingResult, error)) (recordingResult, error) {
	job, err := m.startJob(ctx, key, func(jobCtx context.Context) (recordingResult, error) {
		return m.claimedJob(jobCtx, key, observedAt, prepare)
	})
	if err != nil {
		return recordingResult{}, err
	}
	return waitRecordingJob(ctx, job)
}

func (m *Manager) startJob(ctx context.Context, key string, prepare func(context.Context) (recordingResult, error)) (*recordingJob, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.jobsMu.Lock()
	job := m.jobs[key]
	if !usage.IsBackground(ctx) {
		if job != nil {
			usage.PromoteBackground(job.work)
		}
		// The composite and its recording share the same priority marker.
		// Promote the requested result first so its parent remains retained;
		// other optional jobs yield before taking a listener's capacity.
		for _, pending := range m.jobs {
			if usage.IsBackground(pending.work) {
				pending.preempt(ErrBackgroundPreempted)
			}
		}
	}
	if job == nil {
		if err := ctx.Err(); err != nil {
			m.jobsMu.Unlock()
			return nil, err
		}
		if m.Context != nil && m.Context.Err() != nil {
			m.jobsMu.Unlock()
			return nil, m.Context.Err()
		}
		if m.jobs == nil {
			m.jobs = make(map[string]*recordingJob)
		}
		job = &recordingJob{done: make(chan struct{})}
		m.jobs[key] = job
		// Preserve usage scope and the original bounded timeout, but don't tie
		// a paid station recording to one browser's connection lifetime.
		timeout := SharedJobLimit
		if deadline, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(deadline))
		}
		detached, stopCapacity := usage.WithCapacityCancellation(context.WithoutCancel(ctx))
		bounded, cancel := context.WithTimeout(detached, timeout)
		jobCtx, preempt := context.WithCancelCause(bounded)
		job.work = ctx
		job.preempt = preempt
		stop := func() bool { return false }
		if m.Context != nil {
			// Context is the final abort bound, not the SIGTERM notification.
			// Main drains request-owned jobs before canceling it.
			stop = context.AfterFunc(m.Context, cancel)
		}
		stopBackground := func() bool { return false }
		if usage.IsBackground(ctx) {
			// Optional work can yield to an explicit listener intent. Listener
			// jobs retain their existing connection-independent lifetime.
			stopBackground = context.AfterFunc(ctx, func() {
				if usage.IsBackground(ctx) {
					preempt(ErrBackgroundPreempted)
				}
			})
		}
		stopWorkflow := func() bool { return false }
		if _, durable := usage.WorkflowStageFromContext(ctx); durable {
			// Activities belong to the leader's worker, unlike a browser-owned
			// recording. Releasing leadership must stop their detached work.
			stopWorkflow = context.AfterFunc(ctx, cancel)
		}
		go func() {
			defer stopCapacity()
			defer cancel()
			defer preempt(nil)
			defer stop()
			defer stopBackground()
			defer stopWorkflow()
			job.result, job.err = prepare(jobCtx)
			if errors.Is(job.err, context.Canceled) {
				if cause := context.Cause(jobCtx); cause != nil {
					job.err = cause
				}
			}
			m.jobsMu.Lock()
			delete(m.jobs, key)
			close(job.done)
			m.jobsMu.Unlock()
		}()
	}
	m.jobsMu.Unlock()
	return job, nil
}

func waitRecordingJob(ctx context.Context, job *recordingJob) (recordingResult, error) {
	select {
	case <-ctx.Done():
		return recordingResult{}, ctx.Err()
	case <-job.done:
		return job.result, job.err
	}
}

// Wait drains existing jobs before the usage recorder/database is closed. It
// never starts a recording; main calls it after HTTP handlers have drained.
func (m *Manager) Wait(ctx context.Context) error {
	return m.wait(ctx, false)
}

// WaitBackground joins leader-owned jobs after their originating loops/workers
// have stopped. Request-owned recordings continue within the HTTP drain bound.
func (m *Manager) WaitBackground(ctx context.Context) error {
	return m.wait(ctx, true)
}

func (m *Manager) wait(ctx context.Context, backgroundOnly bool) error {
	m.jobsMu.Lock()
	jobs := make([]*recordingJob, 0, len(m.jobs))
	for _, job := range m.jobs {
		if _, workflow := usage.WorkflowStageFromContext(job.work); backgroundOnly && !workflow && !usage.IsBackground(job.work) {
			continue
		}
		jobs = append(jobs, job)
	}
	m.jobsMu.Unlock()
	for _, job := range jobs {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-job.done:
		}
	}
	return nil
}
