package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

const transitionTimeout = 90 * time.Second
const maxTransitionSeconds = 12

var transitionCacheKey = regexp.MustCompile(`^[a-f0-9]{24}$`)

type transitionRequest struct {
	ChannelID string
	Producer  *editorial.Producer
	From      domain.Segment
	To        domain.Segment
	Plan      editorial.TransitionPlan
}

func (s *Server) transitionRequest(w http.ResponseWriter, r *http.Request) (transitionRequest, bool) {
	var value transitionRequest
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), false)
	if !ok {
		return value, false
	}
	channel := producer.SnapshotChannel()
	if !s.requireStationSegment(w, r, channel.ID, r.PathValue("from")) || !s.requireStationSegment(w, r, channel.ID, r.PathValue("to")) {
		return value, false
	}
	variant := r.PathValue("variant")
	if variant != "0" && variant != "1" || r.PathValue("from") == r.PathValue("to") {
		apiError(w, 400, "invalid_transition", "Choose two different published segments and variant 0 or 1.")
		return value, false
	}
	from, _, err := s.Store.PublishedStationSegment(r.Context(), channel.ID, r.PathValue("from"))
	if err != nil {
		s.fail(w, err)
		return value, false
	}
	to, show, err := s.Store.PublishedStationSegment(r.Context(), channel.ID, r.PathValue("to"))
	if err != nil {
		s.fail(w, err)
		return value, false
	}
	cast := to.Hosts
	if len(cast) == 0 {
		// Legacy snapshots use the original published manifest, never a current
		// station settings draft. Membership was checked for both segments.
		cast = show.Hosts
	}
	speech := providers.Info{Name: "none", Mode: "unavailable"}
	if s.Audio != nil && s.Audio.SpeechProvider(r.Context()) != nil {
		speech = s.Audio.SpeechProvider(r.Context()).Info()
	}
	index, _ := strconv.Atoi(variant)
	plan, err := producer.PlanTransitionContext(r.Context(), channel.ID, from, to, cast, index, speech)
	if err != nil {
		s.transitionFailure(w, err)
		return value, false
	}
	return transitionRequest{ChannelID: channel.ID, Producer: producer, From: from, To: to, Plan: plan}, true
}

func transitionURL(value transitionRequest, key string) string {
	return fmt.Sprintf("/v1/channels/%s/transitions/%s/%s/%d/audio?key=%s", value.ChannelID, value.From.ID, value.To.ID, value.Plan.Brief.Variant, key)
}

func matchesTransition(line store.TransitionLine, value transitionRequest) bool {
	return line.ChannelID == value.ChannelID && line.FromSegmentID == value.From.ID && line.ToSegmentID == value.To.ID && line.Variant == value.Plan.Brief.Variant && line.CastHash == domain.JSONHash(value.Plan.Cast)
}

func (s *Server) cachedTransition(ctx context.Context, key string, value transitionRequest) (audio.Asset, error) {
	line, err := s.Store.TransitionLine(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return audio.Asset{}, audio.ErrNotReady
	}
	if err != nil {
		return audio.Asset{}, err
	}
	if !matchesTransition(line, value) {
		return audio.Asset{}, store.ErrNotFound
	}
	if line.Rejected {
		return audio.Asset{}, audio.ErrNotReady
	}
	result, err := s.Store.TransitionAudio(ctx, key)
	if errors.Is(err, store.ErrNotFound) || err == nil && result.Rejected {
		return audio.Asset{}, audio.ErrNotReady
	}
	if err != nil {
		return audio.Asset{}, err
	}
	if s.Audio == nil {
		return audio.Asset{}, audio.ErrNotReady
	}
	return s.Audio.CachedAsset(result.AudioKey)
}

// GET/HEAD resolve saved metadata and recording bytes only. In particular, missing HEAD
// cannot create a script, a job, usage or an active-station lease.
func (s *Server) transitionAudio(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(s.pinModels(r.Context()))
	value, ok := s.transitionRequest(w, r)
	if !ok {
		return
	}
	key := r.URL.Query().Get("key")
	if key == "" {
		key = value.Plan.Key
	} else if !transitionCacheKey.MatchString(key) {
		apiError(w, 400, "invalid_transition", "Use the immutable recording key returned by preparation.")
		return
	}
	asset, err := s.cachedTransition(r.Context(), key, value)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Location", transitionURL(value, key))
	serveAudio(w, r, asset, recordingCache)
}

func (s *Server) renderTransition(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(s.pinModels(r.Context()))
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	value, ok := s.transitionRequest(w, r)
	if !ok {
		return
	}
	if s.Audio == nil {
		s.transitionFailure(w, editorial.ErrTransitionUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), transitionTimeout)
	defer cancel()
	asset, err := s.cachedTransition(ctx, value.Plan.Key, value)
	if errors.Is(err, audio.ErrNotReady) {
		if !s.requireStationProduction(w, r, value.ChannelID) {
			return
		}
		asset, err = s.Audio.PrepareRecording(usage.WithScope(ctx, value.ChannelID, value.Plan.Key, "transition_dialogue"), value.Plan.Key, func(jobCtx context.Context) (audio.Asset, error) {
			return s.prepareTransition(jobCtx, value)
		})
	}
	if err != nil {
		s.transitionFailure(w, err)
		return
	}
	if !s.recheckAccess(w, r, value.ChannelID, false) {
		return
	}
	if !s.requireStationSegment(w, r, value.ChannelID, value.From.ID) || !s.requireStationSegment(w, r, value.ChannelID, value.To.ID) {
		return
	}
	line, err := s.Store.TransitionLine(r.Context(), value.Plan.Key)
	if err != nil {
		s.fail(w, err)
		return
	}
	url := transitionURL(value, line.Key)
	w.Header().Set("Content-Location", url)
	writeJSON(w, 200, map[string]any{
		"channel_id": value.ChannelID, "from_segment_id": value.From.ID, "to_segment_id": value.To.ID,
		"variant": line.Variant, "text": line.Text, "host_id": line.HostID, "host_name": value.Plan.Brief.Host.Name,
		"writer": value.Plan.Writer, "audio": asset, "url": url, "description": "AI-generated host segue",
	})
}

func (s *Server) prepareTransition(ctx context.Context, value transitionRequest) (audio.Asset, error) {
	plan := value.Plan
	speech := s.Audio.SpeechProvider(ctx)
	line, err := s.Store.TransitionLine(ctx, plan.Key)
	if errors.Is(err, store.ErrNotFound) {
		// Do not pay a writer when speech is disabled, or turn source-excerpt
		// preview into a fabricated contextual host conversation.
		if plan.Writer.Mode != "generated" || speech == nil || speech.Info().Mode != "generated" {
			return audio.Asset{}, editorial.ErrTransitionUnavailable
		}
		if err := providers.ValidateVoices(speech, plan.Cast); err != nil {
			return audio.Asset{}, err
		}
		generated, writeErr := value.Producer.WriteTransition(usage.WithScope(ctx, value.ChannelID, plan.Key, "transition_dialogue"), plan)
		if writeErr != nil && !errors.Is(writeErr, editorial.ErrTransitionInvalid) {
			return audio.Asset{}, transitionProviderError(writeErr)
		}
		line = store.TransitionLine{Key: plan.Key, ChannelID: value.ChannelID, FromSegmentID: value.From.ID, ToSegmentID: value.To.ID, Variant: plan.Brief.Variant, CastHash: domain.JSONHash(plan.Cast), WriterFingerprint: plan.Writer.Fingerprint(), SpeechFingerprint: speech.Info().Fingerprint(), HostID: generated.HostID, Text: generated.Text, Rejected: writeErr != nil, CreatedAt: s.now()}
		line, err = s.Store.SaveTransitionLine(ctx, line)
	}
	if err != nil {
		return audio.Asset{}, err
	}
	if line.Rejected || line.HostID != plan.Brief.Host.ID || !matchesTransition(line, value) {
		return audio.Asset{}, editorial.ErrTransitionInvalid
	}
	result, err := s.Store.TransitionAudio(ctx, plan.Key)
	if err == nil {
		if result.Rejected {
			return audio.Asset{}, editorial.ErrTransitionInvalid
		}
		if cached, cacheErr := s.Audio.CachedAsset(result.AudioKey); cacheErr == nil {
			return cached, nil
		} else if !errors.Is(cacheErr, audio.ErrNotReady) {
			return audio.Asset{}, cacheErr
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return audio.Asset{}, err
	}
	segment := domain.Segment{ID: domain.Hash("transition-audio-line-v1", line.Key, line.HostID, line.Text), Turns: []domain.Turn{{HostID: line.HostID, Kind: "commentary", Text: line.Text, SourceIDs: []string{}}}}
	asset, err := s.Audio.RenderSegment(usage.WithScope(ctx, value.ChannelID, plan.Key, "transition_audio"), segment, plan.Cast)
	if err != nil {
		return audio.Asset{}, transitionProviderError(err)
	}
	result, err = s.Store.SaveTransitionAudio(ctx, plan.Key, store.TransitionAudio{AudioKey: asset.Key, Rejected: asset.DurationSeconds <= 0 || asset.DurationSeconds > maxTransitionSeconds})
	if err != nil {
		return audio.Asset{}, err
	}
	if result.Rejected {
		return audio.Asset{}, editorial.ErrTransitionInvalid
	}
	return asset, nil
}

func transitionProviderError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %w", editorial.ErrTransitionUnavailable, err)
}

func (s *Server) transitionFailure(w http.ResponseWriter, err error) {
	if _, blocked := usage.Blocked(err); blocked {
		s.fail(w, err)
		return
	}
	if errors.Is(err, editorial.ErrTransitionInvalid) {
		apiError(w, 422, "transition_invalid", "This host segue is unsuitable; use the local audio cue.")
		return
	}
	if errors.Is(err, editorial.ErrTransitionUnavailable) || errors.Is(err, providers.ErrUnavailable) {
		if providers.IsTransient(err) {
			w.Header().Set("Retry-After", strconv.Itoa(max(1, int(providers.RetryAfter(err).Seconds()))))
		}
		apiError(w, 503, "transition_unavailable", "A generated host segue is unavailable; use the local audio cue.")
		return
	}
	s.fail(w, err)
}
