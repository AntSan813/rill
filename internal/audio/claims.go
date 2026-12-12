package audio

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

// Claim renewal tolerates two missed heartbeats. With a stable shared wall
// clock, a dead process releases a key within 45 seconds; a backward clock
// step can extend this delay. Completion is visible at the next 250ms poll.
const (
	RecordingClaimTTL   = 45 * time.Second
	RecordingClaimRenew = 15 * time.Second
	claimPoll           = 250 * time.Millisecond
)

var ErrClaimLost = fmt.Errorf("shared recording ownership expired: %w", context.Canceled)

type claimFencesKey struct{}

func (m *Manager) claimOwner() string {
	m.ownerOnce.Do(func() {
		m.ownerID = m.ProcessID
		if m.ownerID == "" {
			m.ownerID = rand.Text()
		}
	})
	return m.ownerID
}

func (m *Manager) admittedJob(ctx context.Context, prepare func(context.Context) (recordingResult, error)) (recordingResult, error) {
	if speech := m.SpeechProvider(ctx); m.Admission != nil && speech != nil && speech.Info().Mode == "generated" {
		work, release, err := m.Admission.BeginJob(ctx)
		if err != nil {
			return recordingResult{}, err
		}
		defer release()
		return prepare(work)
	}
	return prepare(ctx)
}

func (m *Manager) claimedJob(ctx context.Context, key string, startedAt time.Time, prepare func(context.Context) (recordingResult, error)) (recordingResult, error) {
	if m.Claims == nil {
		return m.admittedJob(ctx, prepare)
	}
	token := rand.Text()
	for {
		if err := ctx.Err(); err != nil {
			return recordingResult{}, context.Cause(ctx)
		}
		claim, acquired, err := m.Claims.AcquireWorkClaim(ctx, key, m.claimOwner(), token, startedAt, time.Now().UTC(), RecordingClaimTTL)
		if err != nil {
			return recordingResult{}, err
		}
		if acquired {
			return m.runClaimedJob(ctx, claim, prepare)
		}
		for claim.State == "running" && claim.ExpiresAt.After(time.Now()) {
			select {
			case <-ctx.Done():
				return recordingResult{}, context.Cause(ctx)
			case <-time.After(claimPoll):
			}
			claim, err = m.Claims.WorkClaim(ctx, key, claim.Token)
			if err != nil {
				return recordingResult{}, err
			}
		}
		if claim.State == "completed" {
			return m.readClaimOutcome(ctx, claim.Outcome)
		}
		// The owning process disappeared. Atomic acquisition below fences its
		// expired generation before another provider attempt can begin.
	}
}

func (m *Manager) runClaimedJob(ctx context.Context, claim store.WorkClaim, prepare func(context.Context) (recordingResult, error)) (recordingResult, error) {
	work, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	fences, _ := ctx.Value(claimFencesKey{}).([]store.WorkClaim)
	fences = append(append([]store.WorkClaim(nil), fences...), claim)
	work = context.WithValue(work, claimFencesKey{}, fences)
	expires := claim.ExpiresAt
	// Keep expiry independent of SQLite: a busy write may outlast its context
	// timeout inside the driver, but it must not extend a paid job's authority.
	watchdog := time.AfterFunc(time.Until(expires), func() { cancel(ErrClaimLost) })
	defer watchdog.Stop()
	renewDone := make(chan struct{})
	renewCtx, stopRenew := context.WithCancel(work)
	defer func() { stopRenew(); <-renewDone }()
	go func() {
		defer close(renewDone)
		timer := time.NewTimer(RecordingClaimRenew)
		defer timer.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-timer.C:
			}
			left := time.Until(expires)
			if left <= 0 {
				cancel(ErrClaimLost)
				return
			}
			probe, stop := context.WithTimeout(renewCtx, min(2*time.Second, left))
			now := time.Now().UTC()
			owned, err := m.Claims.RenewWorkClaim(probe, claim, now, RecordingClaimTTL)
			stop()
			if renewCtx.Err() != nil {
				return
			}
			if err == nil && !owned {
				cancel(ErrClaimLost)
				return
			}
			if err == nil {
				if !watchdog.Stop() {
					cancel(ErrClaimLost)
					return
				}
				expires = now.Add(RecordingClaimTTL)
				watchdog.Reset(time.Until(expires))
				timer.Reset(RecordingClaimRenew)
			} else {
				remaining := time.Until(expires)
				if remaining <= 0 {
					cancel(ErrClaimLost)
					return
				}
				timer.Reset(min(time.Second, remaining))
			}
		}
	}()
	result, err := m.admittedJob(work, prepare)
	if work.Err() != nil {
		err = context.Cause(work)
	}
	outcome, encodeErr := encodeClaimOutcome(result, err)
	if encodeErr != nil {
		return recordingResult{}, encodeErr
	}
	cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	finished, finishErr := m.Claims.FinishWorkClaim(cleanup, claim, outcome, time.Now().UTC())
	if finishErr != nil {
		return recordingResult{}, finishErr
	}
	if !finished {
		return recordingResult{}, ErrClaimLost
	}
	return result, err
}

func (m *Manager) checkClaimFences(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	if m.Claims == nil {
		return nil
	}
	fences, _ := ctx.Value(claimFencesKey{}).([]store.WorkClaim)
	for _, fence := range fences {
		owned, err := m.Claims.OwnsWorkClaim(ctx, fence, time.Now().UTC())
		if err != nil {
			return err
		}
		if !owned {
			return ErrClaimLost
		}
	}
	return nil
}

// Outcomes pin existing immutable records and safe error categories. They do
// not copy scripts, evidence, provider messages or local filesystem paths.
type claimOutcome struct {
	AssetKey       string      `json:"asset_key,omitempty"`
	ShowID         string      `json:"show_id,omitempty"`
	SegmentID      string      `json:"segment_id,omitempty"`
	StationAsset   string      `json:"station_asset,omitempty"`
	RecordingError *claimError `json:"recording_error,omitempty"`
	Error          *claimError `json:"error,omitempty"`
}

type claimError struct {
	Codes     []string                `json:"codes,omitempty"`
	Admission *usage.AdmissionError   `json:"admission,omitempty"`
	Request   *providers.RequestError `json:"request,omitempty"`
}

var claimErrors = []struct {
	code string
	err  error
}{
	{"canceled", context.Canceled}, {"deadline", context.DeadlineExceeded},
	{"not_ready", ErrNotReady}, {"claim_lost", ErrClaimLost},
	{"background_preempted", ErrBackgroundPreempted},
	{"not_found", store.ErrNotFound}, {"conflict", store.ErrConflict},
	{"provider_unavailable", providers.ErrUnavailable}, {"provider_refusal", providers.ErrRefusal},
	{"voice_incompatible", providers.ErrVoiceIncompatible},
	{"provider_malformed", providers.ErrMalformed}, {"provider_incomplete", providers.ErrIncomplete},
	{"transition_invalid", editorial.ErrTransitionInvalid}, {"transition_unavailable", editorial.ErrTransitionUnavailable},
	{"station_changed", editorial.ErrChannelChanged}, {"selection_changed", editorial.ErrListeningSelectionChanged},
	{"review_rejected", editorial.ErrReviewRejected},
}

func encodeClaimError(err error) *claimError {
	if err == nil {
		return nil
	}
	result := &claimError{}
	for _, known := range claimErrors {
		if errors.Is(err, known.err) {
			result.Codes = append(result.Codes, known.code)
		}
	}
	if blocked, ok := usage.Blocked(err); ok {
		result.Admission = blocked
	}
	var request *providers.RequestError
	if errors.As(err, &request) {
		result.Request = request
	} else if providers.IsTransient(err) {
		result.Request = &providers.RequestError{Transient: true, RetryAfter: providers.RetryAfter(err)}
	}
	return result
}

func decodeClaimError(value *claimError) error {
	if value == nil {
		return nil
	}
	var result []error
	for _, code := range value.Codes {
		for _, known := range claimErrors {
			if known.code == code {
				result = append(result, known.err)
			}
		}
	}
	if value.Admission != nil {
		result = append(result, value.Admission)
	}
	if value.Request != nil {
		result = append(result, value.Request)
	}
	if len(result) == 0 {
		return errors.New("shared preparation failed")
	}
	return errors.Join(result...)
}

func encodeClaimOutcome(result recordingResult, err error) ([]byte, error) {
	return json.Marshal(claimOutcome{
		AssetKey: result.asset.Key, ShowID: result.station.Show.ID,
		SegmentID: result.station.Segment.ID, StationAsset: result.station.Asset.Key,
		RecordingError: encodeClaimError(result.station.RecordingError), Error: encodeClaimError(err),
	})
}

func (m *Manager) readClaimOutcome(ctx context.Context, raw []byte) (recordingResult, error) {
	var saved claimOutcome
	if err := json.Unmarshal(raw, &saved); err != nil {
		return recordingResult{}, err
	}
	var result recordingResult
	var err error
	if saved.AssetKey != "" {
		if result.asset, err = m.lookup(saved.AssetKey); err != nil {
			return result, err
		}
	}
	if saved.ShowID != "" {
		if result.station.Show, err = m.Claims.Show(ctx, saved.ShowID); err != nil {
			return result, err
		}
	}
	if saved.SegmentID != "" {
		if result.station.Segment, err = m.Claims.Segment(ctx, saved.SegmentID); err != nil {
			return result, err
		}
		result.station.Story = store.SegmentStorySnapshot(result.station.Segment)
	}
	if saved.StationAsset != "" {
		if result.station.Asset, err = m.lookup(saved.StationAsset); err != nil {
			return result, err
		}
	}
	result.station.RecordingError = decodeClaimError(saved.RecordingError)
	return result, decodeClaimError(saved.Error)
}
