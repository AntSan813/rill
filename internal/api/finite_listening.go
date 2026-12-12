package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

var coverageIdentifier = regexp.MustCompile(`^[a-f0-9]{24}$`)

type connectionHealth struct {
	SourceID    string    `json:"source_id"`
	TopicID     string    `json:"topic_id,omitempty"`
	State       string    `json:"state"`
	LastAttempt time.Time `json:"last_attempt,omitzero"`
	LastSuccess time.Time `json:"last_success,omitzero"`
	NextDue     time.Time `json:"next_due,omitzero"`
}

type stationSourceHealth struct {
	State       string             `json:"state"`
	Connections []connectionHealth `json:"connections"`
}

type listeningBlock struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

type listeningResponse struct {
	editorial.ListeningSelection
	SourceHealth    stationSourceHealth `json:"source_health"`
	ProductionBlock *listeningBlock     `json:"production_block,omitempty"`
}

func validListeningOptions(w http.ResponseWriter, value editorial.ListeningOptions) bool {
	if value.ActivePublicationID != "" && !coverageIdentifier.MatchString(value.ActivePublicationID) {
		apiError(w, 400, "invalid_selection", "Provide an exact station publication ID.")
		return false
	}
	for _, values := range [][]string{value.PassedCoverageIDs, value.CompletedCoverageIDs, value.KnownCoverageIDs, value.PreparedCoverageIDs} {
		seen := map[string]bool{}
		if len(values) > editorial.ListeningBaselineLimit {
			apiError(w, 400, "selection_bound", "Provide at most 1,000 unique IDs in each coverage set.")
			return false
		}
		for _, id := range values {
			if !coverageIdentifier.MatchString(id) || seen[id] {
				apiError(w, 400, "invalid_selection", "Coverage sets must contain unique canonical coverage IDs.")
				return false
			}
			seen[id] = true
		}
	}
	if len(value.KnownCoverageIDs) > 0 && value.BaselineComplete == nil {
		apiError(w, 400, "invalid_selection", "Describe whether the supplied run baseline is complete.")
		return false
	}
	return true
}

func (s *Server) stationSelection(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	producer, ok := s.requestChannel(w, r, r.PathValue("station"), false)
	if !ok {
		return
	}
	var options editorial.ListeningOptions
	if r.Method == http.MethodPost && !decode(w, r, &options) {
		return
	}
	if !validListeningOptions(w, options) {
		return
	}
	value, err := s.resolveListeningSelection(r.Context(), producer, r.PathValue("id"), requestActor(r), localAdmin(r), options)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, value)
}

// resolveListeningSelection is read-only, including audio/health/status checks.
// Preparation calls this same projection before accepting an explicit intent.
func (s *Server) resolveListeningSelection(ctx context.Context, producer *editorial.Producer, listener, actor string, admin bool, options editorial.ListeningOptions) (listeningResponse, error) {
	ctx = editorial.WithListeningHistory(s.pinModels(ctx), listener)
	channel, now := producer.SnapshotChannel(), s.now()
	var result listeningResponse
	if options.ActivePublicationID != "" {
		active, err := s.Store.CoveragePublication(ctx, channel.ID, options.ActivePublicationID)
		if err != nil {
			return result, err
		}
		allowed, err := s.canReadStationSegment(ctx, channel.ID, active.SegmentID, actor, admin)
		if err != nil {
			return result, err
		}
		if !allowed {
			return result, store.ErrNotFound
		}
		options.ActiveCoverageID = active.CoverageID
	}
	heard, err := s.listeningHeardCoverage(ctx, listener, channel)
	if err != nil {
		return result, err
	}
	options.Heard = heard
	developer, err := s.Store.DeveloperSettings(ctx)
	if err != nil {
		return result, err
	}
	ctx = editorial.WithDeveloperSettings(ctx, developer)
	options.PreparationDepth = &developer.PreparationDepth
	pool, err := s.listeningPool(ctx, producer, actor, admin, now, heard)
	if err != nil {
		return result, err
	}
	result.ListeningSelection = editorial.SelectListening(channel, pool, options, now)
	result.SourceHealth, err = s.listeningSourceHealth(ctx, channel, now)
	if err != nil {
		return result, err
	}
	if planErr := s.stationProductionCapability(ctx, channel.ID); planErr != nil {
		if blocked, ok := usage.Blocked(planErr); ok {
			result.ProductionBlock = &listeningBlock{Code: blocked.Code, Message: blocked.Message}
		} else {
			return result, planErr
		}
	} else if s.Production != nil && s.hasGeneratedProvidersContext(ctx) {
		_, err := s.productionAdmissionState(ctx, channel.ID)
		if blocked, ok := usage.Blocked(err); ok {
			result.ProductionBlock = &listeningBlock{Code: blocked.Code, Message: blocked.Message}
		} else if err != nil {
			return result, err
		}
	}
	if result.Selected != nil && !result.Selected.AudioReady && (s.Audio == nil || s.Audio.SpeechProvider(ctx) == nil || s.Audio.SpeechProvider(ctx).Info().Mode == "unavailable") {
		result.ProductionBlock = &listeningBlock{Code: "speech_unavailable", Message: "Recorded speech is unavailable for this conversation."}
	}
	if result.State != "ready" && result.ProductionBlock != nil {
		result.State = "production_blocked"
	} else if result.Selected == nil && result.SourceHealth.State != "healthy" && result.SourceHealth.State != "not_applicable" {
		result.State = "reporting_unavailable"
	}
	if !admin && channel.OwnerID != actor {
		result.SourceHealth.Connections = []connectionHealth{}
	}
	return result, nil
}

// listeningPool is the complete read-only eligibility/readiness projection.
// Exact continuation checks must not infer exclusion from a truncated rundown.
func (s *Server) listeningPool(ctx context.Context, producer *editorial.Producer, actor string, admin bool, now time.Time, heard map[string]bool) ([]editorial.ListeningCandidate, error) {
	pool, err := producer.ListeningPoolWithHistory(ctx, actor, admin, now, heard)
	if err != nil {
		return nil, err
	}
	for i := range pool {
		if s.durableWorkflowsEnabled() {
			operation, readErr := s.Store.LatestWorkflow(ctx, s.stationWorkflowID(ctx, producer, pool[i]))
			if readErr == nil {
				pool[i].Preparation, readErr = s.workflowPreparationProjection(ctx, operation)
			}
			if readErr != nil && !errors.Is(readErr, store.ErrNotFound) {
				return nil, readErr
			}
		}
		if pool[i].ScriptReady && s.Audio != nil && s.Audio.SpeechProvider(ctx) != nil {
			segment, err := s.Store.Segment(ctx, pool[i].SegmentID)
			if err != nil {
				return nil, err
			}
			_, err = s.Audio.SegmentAssetContext(ctx, segment, s.segmentCast(segment), "")
			if err != nil && !errors.Is(err, audio.ErrNotReady) {
				return nil, err
			}
			pool[i].AudioReady = err == nil
		}
		if !pool[i].AudioReady {
			fallback, err := s.cachedPolicyFallback(ctx, producer, pool[i], actor, admin)
			if err == nil {
				pool[i].SegmentID = fallback.Segment.ID
				pool[i].PublicationID = fallback.Show.Items[0].Coverage.PublicationID
				pool[i].ScriptReady, pool[i].AudioReady, pool[i].RecordingFallback = true, true, true
				pool[i].PreparationNeeded = !editorial.IsCurrentScriptPolicy(fallback.Segment.WritingEvidenceVersion)
			} else if !errors.Is(err, audio.ErrNotReady) {
				return nil, err
			}
		}
	}
	return pool, nil
}

func (s *Server) listeningSourceHealth(ctx context.Context, channel domain.Channel, now time.Time) (stationSourceHealth, error) {
	result := stationSourceHealth{State: "not_configured", Connections: []connectionHealth{}}
	if channel.AgentSessionStation() {
		return s.agentListeningSourceHealth(ctx, channel, now)
	}
	if channel.SourceMode == domain.SourcesOriginalOnly {
		result.State = "not_applicable"
		return result, nil
	}
	if !s.DynamicSources {
		news := s.NewsStatus()
		if len(s.Feeds) == 0 {
			return result, nil
		}
		errorsByName := map[string]bool{}
		for _, value := range news.FeedErrors {
			errorsByName[value.Name] = true
		}
		for _, feed := range s.Feeds {
			state := "healthy"
			if errorsByName[feed.Name] || news.Error != "" {
				state = "unavailable"
			} else if news.Refreshing {
				state = "checking"
			} else if news.LastSuccess.IsZero() {
				state = "unknown"
			} else if !news.NextCheck.IsZero() && !news.NextCheck.After(now) {
				state = "overdue"
			}
			result.Connections = append(result.Connections, connectionHealth{SourceID: domain.Hash("source", feed.URL), State: state, LastAttempt: news.LastAttempt, LastSuccess: news.LastSuccess, NextDue: news.NextCheck})
		}
		result.State = aggregateSourceHealth(result.Connections)
		return result, nil
	}
	sources, err := s.Store.Sources(ctx)
	if err != nil {
		return result, err
	}
	topics, err := s.Store.Topics(ctx)
	if err != nil {
		return result, err
	}
	connections, err := s.Store.Connections(ctx)
	if err != nil {
		return result, err
	}
	wantedSources, wantedTopics := map[string]bool{}, map[string]bool{}
	for _, id := range channel.SourceIDs {
		wantedSources[id] = true
	}
	for _, id := range channel.TopicIDs {
		wantedTopics[id] = true
	}
	labels := map[string]bool{}
	for _, label := range channel.Labels {
		labels[strings.ToLower(strings.TrimSpace(label))] = true
	}
	enabledSources, enabledTopics := map[string]bool{}, map[string]bool{}
	byID := map[string]domain.Source{}
	for _, source := range sources {
		enabledSources[source.ID] = domain.SourceUsable(source, channel.OwnerID) && (channel.SourceIDs == nil || wantedSources[source.ID])
		byID[source.ID] = source
	}
	for _, topic := range topics {
		enabledTopics[topic.ID] = topic.Enabled && (len(wantedTopics) > 0 && wantedTopics[topic.ID] || len(wantedTopics) == 0 && labels[strings.ToLower(strings.TrimSpace(topic.Name))])
	}
	selected := []domain.Connection{}
	for _, value := range connections {
		if !value.Enabled || !enabledSources[value.SourceID] || !enabledTopics[value.TopicID] {
			continue
		}
		selected = append(selected, value)
	}
	runs, err := s.Store.LatestConnectionFetches(ctx, selected)
	if err != nil {
		return result, err
	}
	for _, value := range selected {
		run := runs[store.ConnectionKey{SourceID: value.SourceID, TopicID: value.TopicID}]
		health := sourceConnectionHealth(byID[value.SourceID], value, run, now)
		result.Connections = append(result.Connections, health)
	}
	result.State = aggregateSourceHealth(result.Connections)
	return result, nil
}

func sourceConnectionHealth(source domain.Source, value domain.Connection, run *domain.FetchRun, now time.Time) connectionHealth {
	health := connectionHealth{SourceID: value.SourceID, TopicID: value.TopicID, State: "unknown", LastAttempt: value.LastAttempt, LastSuccess: value.LastSuccess, NextDue: value.NextDue}
	if run == nil {
		return health
	}
	current := run.SourceID == source.ID && run.SourceVersion == source.Version
	matched := false
	for _, snapshot := range run.ConnectionSnapshots {
		matched = matched || snapshot.SourceID == value.SourceID && snapshot.TopicID == value.TopicID && snapshot.Version == value.Version
	}
	if !current || !matched {
		return health
	}
	switch run.Status {
	case "fetching":
		health.State = "checking"
	case "error":
		health.State = "unavailable"
	case "success":
		health.State = "healthy"
		if !value.NextDue.IsZero() && !value.NextDue.After(now) {
			health.State = "overdue"
		}
	}
	return health
}

func aggregateSourceHealth(values []connectionHealth) string {
	if len(values) == 0 {
		return "not_configured"
	}
	healthy := 0
	for _, value := range values {
		if value.State == "healthy" {
			healthy++
		}
	}
	if healthy == len(values) {
		return "healthy"
	}
	if healthy > 0 {
		return "degraded"
	}
	return "unavailable"
}

func (s *Server) exactCompletions(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	values, err := s.Store.CompletionFacts(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, values)
}

// exactStationCoverage gives deliberate library/history playback a canonical
// completion assertion without browser hashing or mutable Story inference.
func (s *Server) exactStationCoverage(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	station, segment := r.PathValue("station"), r.PathValue("segment")
	producer, ok := s.requestChannel(w, r, station, false)
	if !ok || !s.requireStationSegment(w, r, station, segment) {
		return
	}
	value, err := s.Store.StationCoverage(r.Context(), station, segment)
	if errors.Is(err, store.ErrCompletionInvalid) {
		apiError(w, 404, "coverage_unknown", "This historical segment has no reliable coverage snapshot.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.Query().Get("continuation") == "1" {
		// An additive read projection: historical association/access remains
		// available independently of eligibility to continue station playback.
		ctx := editorial.WithListeningHistory(s.pinModels(r.Context()), r.PathValue("id"))
		developer, err := s.Store.DeveloperSettings(ctx)
		if err != nil {
			s.fail(w, err)
			return
		}
		ctx = editorial.WithDeveloperSettings(ctx, developer)
		channel := producer.SnapshotChannel()
		// Exact completions and skips still suppress a held successor. Its own
		// ongoing audible-half history must not revoke delayed validation after
		// that successor has already started playing.
		heard, err := s.Store.HeardCoverage(ctx, r.PathValue("id"), channel.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		pool, err := s.listeningPool(ctx, producer, requestActor(r), localAdmin(r), s.now(), heard)
		if err != nil {
			s.fail(w, err)
			return
		}
		matches := func(candidate editorial.ListeningCandidate) bool {
			return editorial.ListeningCandidateEligible(channel, candidate, heard) && candidate.CoverageID == value.CoverageID && candidate.PublicationID == value.PublicationID && candidate.SegmentID == value.SegmentID
		}
		eligible := slices.ContainsFunc(pool, matches)
		if !eligible && slices.ContainsFunc(pool, func(candidate editorial.ListeningCandidate) bool {
			return candidate.Origin == domain.OriginFrame && candidate.CoverageID == value.CoverageID
		}) {
			// Completing the preceding baseline can prefer a follow-up while
			// its already-confirmed full successor is still valid. Preference
			// is not revocation: reuse the same scoped pool for the full variant.
			// Follow-up baseline access was already enforced above.
			full, err := s.listeningPool(ctx, producer, requestActor(r), localAdmin(r), s.now(), nil)
			if err != nil {
				s.fail(w, err)
				return
			}
			eligible = slices.ContainsFunc(full, matches)
		}
		writeJSON(w, 200, struct {
			domain.StationCoverage
			ContinuationEligible bool `json:"continuation_eligible"`
		}{value, eligible})
		return
	}
	writeJSON(w, 200, value)
}

func (s *Server) prepareStationSelection(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(s.pinModels(r.Context()))
	if !matchingListener(w, r) {
		return
	}
	producer, ok := s.requestChannel(w, r, r.PathValue("station"), false)
	if !ok {
		return
	}
	pinned, err := producer.PinDeveloperSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	r = r.WithContext(pinned)
	var body struct {
		ExpectedCoverageID string                     `json:"expected_coverage_id"`
		Ahead              bool                       `json:"ahead,omitempty"`
		Selection          editorial.ListeningOptions `json:"selection"`
	}
	if !decode(w, r, &body) || !validListeningOptions(w, body.Selection) {
		return
	}
	if !coverageIdentifier.MatchString(body.ExpectedCoverageID) {
		apiError(w, 400, "invalid_selection", "Provide the canonical selected coverage ID before preparation.")
		return
	}
	projection, err := s.resolveListeningSelection(r.Context(), producer, r.PathValue("id"), requestActor(r), localAdmin(r), body.Selection)
	if err != nil {
		s.fail(w, err)
		return
	}
	candidate := projection.Selected
	if body.Ahead {
		candidate = nil
		if body.Selection.ActivePublicationID != "" {
			allowed := append([]editorial.ListeningCandidate{}, projection.ProductionTargets...)
			// Retried reads of work that just became cached do not consume a
			// missing-work allowance or make a retained request obsolete.
			if projection.Selected != nil && projection.Selected.AudioReady {
				allowed = append(allowed, *projection.Selected)
			}
			for _, value := range projection.Upcoming {
				if value.AudioReady {
					allowed = append(allowed, value)
				}
			}
			for _, value := range allowed {
				if value.CoverageID == body.ExpectedCoverageID {
					copy := value
					candidate = &copy
					break
				}
			}
		}
	}
	if candidate == nil || candidate.CoverageID != body.ExpectedCoverageID {
		apiError(w, 409, "selection_changed", "The selected station coverage changed. Read the station selection before preparing it.")
		return
	}
	if (!candidate.ScriptReady || !candidate.AudioReady) && !s.requireStationProduction(w, r, producer.SnapshotChannel().ID) {
		return
	}
	localPreview := s.Auth == nil && !s.hasGeneratedProvidersContext(r.Context())
	if projection.ProductionBlock != nil && projection.ProductionBlock.Code == "speech_unavailable" && !localPreview {
		apiError(w, http.StatusConflict, projection.ProductionBlock.Code, projection.ProductionBlock.Message)
		return
	}
	if candidate.RecordingFallback {
		s.preparePolicyFallback(w, r, producer, *candidate, projection.ProductionBlock != nil || body.Ahead)
		return
	}
	if s.Audio != nil {
		s.prioritizeListeningPreparation(s.stationRecordingIdentity(r.Context(), producer.SnapshotChannel(), producer, *candidate))
	}
	if s.durableWorkflowsEnabled() && !candidate.AudioReady {
		operation, err := s.startStationWorkflow(editorial.WithListeningHistory(r.Context(), r.PathValue("id")), producer, *candidate, requestActor(r), localAdmin(r))
		if err != nil {
			s.fail(w, err)
			return
		}
		if operation.Status == "ready" {
			s.respondWorkflowPreparation(w, r, operation)
		} else {
			s.writePreparationStatus(w, r, operation)
		}
		return
	}
	// Only missing work is gated. Existing authorized cached publications/audio
	// remain available during Stop or exhausted operational allowances.
	// Trusted local previews can publish an attributed excerpt for disclosed
	// device voices. Invited or generated configurations require usable speech
	// before preparing a missing conversation, including any paid text attempt.
	ctx, cancel := context.WithTimeout(editorial.WithListeningHistory(r.Context(), r.PathValue("id")), 10*time.Minute)
	defer cancel()
	var prepared editorial.ListeningPrepared
	var asset audio.Asset
	var renderErr error = providers.ErrUnavailable
	var recorded audio.StationRecording
	shared := false
	if s.Audio != nil && !candidate.AudioReady {
		identity := s.stationRecordingIdentity(ctx, producer.SnapshotChannel(), producer, *candidate)
		recorded, shared, err = s.Audio.JoinStationRecording(ctx, identity)
	}
	if !shared && err == nil && !candidate.ScriptReady && s.Audio != nil {
		shared = true
		recorded, err = s.prepareMissingStationRecording(ctx, r, producer, *candidate)
	}
	if shared {
		if err == nil {
			prepared, err = editorial.ListeningPreparedFromSnapshot(recorded.Show, recorded.Segment, recorded.Story)
			asset, renderErr = recorded.Asset, recorded.RecordingError
		}
	} else if err == nil {
		if candidate.ScriptReady {
			recorded, err = s.cachedStationPublication(ctx, producer, *candidate, requestActor(r), localAdmin(r))
			if err == nil {
				prepared, err = editorial.ListeningPreparedFromSnapshot(recorded.Show, recorded.Segment, recorded.Story)
			} else if errors.Is(err, audio.ErrNotReady) {
				err = nil
			}
		}
		if err == nil && prepared.Segment.ID == "" {
			prepared, err = producer.PrepareListening(editorial.WithListeningHistory(ctx, r.PathValue("id")), body.ExpectedCoverageID, requestActor(r), localAdmin(r))
		}
	}
	if errors.Is(err, editorial.ErrListeningSelectionChanged) || errors.Is(err, editorial.ErrChannelChanged) || errors.Is(err, store.ErrConflict) {
		apiError(w, 409, "selection_changed", "Station coverage or settings changed before preparation began.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.recheckAccess(w, r, prepared.Show.ChannelID, false) || !s.requireStationSegment(w, r, prepared.Show.ChannelID, prepared.Segment.ID) {
		return
	}
	// An already published conversation joins its existing recording job.
	// The producer mutex is released before this wait, including when missing
	// dialogue and review are already retained by a composite preparation.
	if !shared && s.Audio != nil && s.Audio.SpeechProvider(ctx) != nil {
		asset, renderErr = s.Audio.RenderSegment(usage.WithScope(ctx, prepared.Show.ChannelID, prepared.Segment.StoryID, ""), prepared.Segment, s.segmentCast(prepared.Segment))
	}
	if !s.recheckAccess(w, r, prepared.Show.ChannelID, false) || !s.requireStationSegment(w, r, prepared.Show.ChannelID, prepared.Segment.ID) {
		return
	}
	s.writePreparedListening(w, r, prepared, asset, renderErr)
}

func (s *Server) writePreparedListening(w http.ResponseWriter, r *http.Request, prepared editorial.ListeningPrepared, asset audio.Asset, renderErr error) {
	prepared.Candidate = editorial.ListeningCandidateAt(prepared.Candidate, s.now())
	if prepared.Segment.Origin == domain.OriginFrame {
		variant, err := s.Store.FrameVariantForSegment(r.Context(), prepared.Segment.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		prepared.Candidate.PreparationID = variant.PreparationID
		prepared.Candidate.ExplanationKind = variant.Explanation.Kind
	}
	result := struct {
		editorial.ListeningPrepared
		Audio            *audio.Asset    `json:"audio,omitempty"`
		AudioURL         string          `json:"audio_url,omitempty"`
		PreparationError *listeningBlock `json:"preparation_error,omitempty"`
	}{ListeningPrepared: prepared}
	result.Segment = s.publishedSegment(result.Segment, r)
	if renderErr == nil {
		result.Audio, result.Candidate.AudioReady = &asset, true
		result.AudioURL = recordingURL("/v1/segments/"+prepared.Segment.ID+"/audio", asset)
	} else if blocked, ok := usage.Blocked(renderErr); ok {
		result.PreparationError = &listeningBlock{Code: blocked.Code, Message: blocked.Message}
	} else if errors.Is(renderErr, providers.ErrUnavailable) {
		result.PreparationError = &listeningBlock{Code: "speech_unavailable", Message: "Recorded speech is unavailable for this conversation."}
	} else if errors.Is(renderErr, providers.ErrVoiceIncompatible) {
		result.PreparationError = &listeningBlock{Code: "voice_incompatible", Message: "This publication's saved voices are unavailable from the selected speech provider."}
	} else if providers.IsTransient(renderErr) || errors.Is(renderErr, context.DeadlineExceeded) || errors.Is(renderErr, context.Canceled) || errors.Is(renderErr, audio.ErrNotReady) {
		result.PreparationError = &listeningBlock{Code: "recording_delayed", Message: "Your next story is taking a little longer. It will play when its recording is ready.", RetryAfterSeconds: max(3, providers.RetryAfterSeconds(renderErr))}
	} else {
		result.PreparationError = &listeningBlock{Code: "recording_failed", Message: "This story’s recording could not be prepared. Try again or read the transcript."}
	}
	if result.PreparationError != nil && result.PreparationError.RetryAfterSeconds > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(result.PreparationError.RetryAfterSeconds))
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, result)
}
