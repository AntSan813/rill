package api

import (
	"context"
	"errors"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
	"net/http"
	"strings"
	"time"
)

func (s *Server) registerStationAssistantRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/channels/{id}/setup-suggestions", s.startStationSuggestion)
	mux.HandleFunc("GET /v1/channels/{id}/setup-suggestions", s.stationSuggestions)
	mux.HandleFunc("GET /v1/channels/{id}/setup-suggestions/{suggestion}", s.stationSuggestion)
	mux.HandleFunc("POST /v1/channels/{id}/setup-suggestions/{suggestion}/apply", s.applyStationSuggestion)
}
func (s *Server) stationAssistantActor(w http.ResponseWriter, r *http.Request) (string, bool) {
	if _, machine := auth.CreatorCredentialFromContext(r.Context()); machine || r.Header.Get("Authorization") != "" {
		apiError(w, 403, "station_assistant_browser_only", "Use your signed-in owner session for station setup.")
		return "", false
	}
	return s.creatorActor(w, r)
}
func (s *Server) stationAssistantFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrStationSetupInvalid):
		apiError(w, 422, "invalid_setup_request", "Use a question up to 2000 characters, an exact request ID and valid permitted settings.")
	case errors.Is(err, store.ErrStationSetupChanged):
		apiError(w, 409, "setup_request_changed", "Retry the exact suggestion request, or deliberately request new suggestions.")
	case errors.Is(err, store.ErrConflict):
		apiError(w, 409, "settings_changed", "Station settings or permitted sources changed. Reload before requesting or applying suggestions.")
	case errors.Is(err, providers.ErrUnavailable):
		apiError(w, 503, "generation_unavailable", "Station suggestions need a configured generated text provider and production manager.")
	default:
		s.creatorFailure(w, err)
	}
}
func (s *Server) stationSuggestions(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.stationAssistantActor(w, r)
	if !ok {
		return
	}
	values, err := s.Store.StationSuggestions(r.Context(), r.PathValue("id"), actor, s.now())
	if err != nil {
		s.stationAssistantFailure(w, err)
		return
	}
	writeJSON(w, 200, values)
}
func (s *Server) stationSuggestion(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.stationAssistantActor(w, r)
	if !ok {
		return
	}
	value, err := s.Store.StationSuggestion(r.Context(), r.PathValue("id"), r.PathValue("suggestion"), actor, s.now())
	if err != nil {
		s.stationAssistantFailure(w, err)
		return
	}
	writeJSON(w, 200, value)
}
func setupFailure(err error) domain.CreatorGenerationError {
	value := generationError(err)
	if _, ok := usage.Blocked(err); ok {
		return value
	}
	value.Message = "Suggestions were not saved. Your station is preserved. Review its settings before deliberately requesting another suggestion."
	return value
}
func (s *Server) startStationSuggestion(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.stationAssistantActor(w, r)
	if !ok {
		return
	}
	var request domain.StationSetupRequest
	if !decode(w, r, &request) {
		return
	}
	station := r.PathValue("id")
	if request.RequestID == "" || len(request.RequestID) > 128 || request.SettingsVersion < 1 || strings.TrimSpace(request.Prompt) == "" || len([]rune(request.Prompt)) > 2000 {
		s.stationAssistantFailure(w, store.ErrStationSetupInvalid)
		return
	}
	s.creatorGenerationMu.Lock()
	defer s.creatorGenerationMu.Unlock()
	id := domain.Hash("station-setup-v1", station, request.RequestID)
	value, err := s.Store.StationSuggestion(r.Context(), station, id, actor, s.now())
	if err == nil {
		if domain.JSONHash(value.StationSetupRequest) != domain.JSONHash(request) {
			s.stationAssistantFailure(w, store.ErrStationSetupChanged)
			return
		}
		writeJSON(w, 202, value)
		return
	}
	if !errors.Is(err, store.ErrNotFound) {
		s.stationAssistantFailure(w, err)
		return
	}
	producer, err := s.channelProducer(r.Context(), station)
	if err != nil {
		s.stationAssistantFailure(w, err)
		return
	}
	ctx := producer.PinModels(r.Context())
	writer := producer.TextProviderFor(ctx, domain.RoleAssistant)
	gate := s.Production
	if gate == nil {
		gate = producer.Admission
	}
	if s.Audio == nil || writer == nil || writer.Info().Mode != "generated" || gate == nil || s.Audio.Context != nil && s.Audio.Context.Err() != nil {
		s.stationAssistantFailure(w, providers.ErrUnavailable)
		return
	}
	if !providers.AdmissionAvailable(writer) {
		s.stationAssistantFailure(w, providers.ErrUnavailable)
		return
	}
	ctx = usage.WithScope(ctx, station, id, "station_setup")
	ctx, release, err := gate.BeginJob(ctx)
	if err != nil {
		s.stationAssistantFailure(w, err)
		return
	}
	input, started, err := s.Store.StartStationSuggestion(ctx, station, actor, request, writer.Info(), s.now())
	if err != nil {
		release()
		s.stationAssistantFailure(w, err)
		return
	}
	value = input.Suggestion
	if started {
		ctx = auth.WithStationAssistant(ctx, input.Scope)
		jobCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		fail := func(err error) {
			cleanup, done := context.WithTimeout(context.Background(), 2*time.Second)
			defer done()
			if e := s.Store.FailStationSuggestion(cleanup, station, id, setupFailure(err), s.now()); e != nil && s.Logger != nil {
				s.Logger.Error("Station suggestion receipt failed", "event", "station_setup_receipt_failed")
			}
		}
		err = s.Audio.StartTask(jobCtx, domain.Hash("station-setup-job-v1", station, id), func(work context.Context) error {
			defer release()
			defer cancel()
			generate := func() error {
				if e := s.Store.CheckStationSuggestion(work, station, s.now()); e != nil {
					return e
				}
				proposal, e := producer.SuggestStationSetup(work, writer, input.Channel, request.Prompt, input.Sources, input.Topics)
				if e != nil {
					return e
				}
				return s.Store.CompleteStationSuggestion(work, station, id, proposal, s.now())
			}
			if e := generate(); e != nil {
				fail(e)
			}
			return nil
		})
		if err != nil {
			release()
			cancel()
			fail(err)
			value, err = s.Store.StationSuggestion(r.Context(), station, id, actor, s.now())
			if err != nil {
				s.stationAssistantFailure(w, err)
				return
			}
		}
	} else {
		release()
	}
	w.Header().Set("Location", "/v1/channels/"+station+"/setup-suggestions/"+id)
	writeJSON(w, 202, value)
}
func (s *Server) applyStationSuggestion(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.stationAssistantActor(w, r)
	if !ok {
		return
	}
	var body struct {
		SettingsVersion int                         `json:"settings_version"`
		Proposal        domain.StationSetupProposal `json:"proposal"`
	}
	if !decode(w, r, &body) {
		return
	}
	station := r.PathValue("id")
	input, err := s.Store.StationSuggestionApplication(r.Context(), station, r.PathValue("suggestion"), actor, s.now())
	if err != nil {
		s.stationAssistantFailure(w, err)
		return
	}
	if input.Suggestion.Status != "succeeded" {
		s.stationAssistantFailure(w, store.ErrStationSetupChanged)
		return
	}
	if body.SettingsVersion != input.Suggestion.SettingsVersion {
		s.stationAssistantFailure(w, store.ErrConflict)
		return
	}
	if err = domain.ValidateStationSetupProposal(body.Proposal, input.Channel, input.Sources, input.Topics); err != nil {
		s.stationAssistantFailure(w, store.ErrStationSetupInvalid)
		return
	}
	channel := input.Channel
	channel.Name = strings.TrimSpace(body.Proposal.Name)
	channel.Description = strings.TrimSpace(body.Proposal.Description)
	if body.Proposal.Brief != nil {
		channel.Brief = strings.TrimSpace(*body.Proposal.Brief)
	}
	channel.SourceIDs = append([]string{}, body.Proposal.SourceIDs...)
	channel.TopicIDs = append([]string{}, body.Proposal.TopicIDs...)
	if err = validateStationDetails(channel); err != nil {
		s.stationAssistantFailure(w, store.ErrStationSetupInvalid)
		return
	}
	channel.Labels = []string{}
	if channel.SourceMode == domain.SourcesCatalog {
		channel.Labels, err = s.stationTopics(r.Context(), channel.TopicIDs)
		if err == nil {
			err = s.stationSources(r.Context(), channel.OwnerID, channel.SourceIDs)
		}
		if err != nil {
			s.stationAssistantFailure(w, store.ErrStationSetupInvalid)
			return
		}
	}
	policy := channel.CurationSettings()
	policy.AllowedFormats = body.Proposal.AllowedFormats
	policy.PreferredDepth = body.Proposal.PreferredDepth
	channel.Curation = &policy
	channel.UpdatedAt = s.now()
	scope := input.Scope
	scope.Applying = true
	ctx := auth.WithStationAssistant(r.Context(), scope)
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	channel, err = s.Store.SaveChannel(ctx, channel, body.SettingsVersion)
	if err != nil {
		s.stationAssistantFailure(w, err)
		return
	}
	producer, err := s.channelProducer(ctx, station)
	if err != nil {
		s.stationAssistantFailure(w, err)
		return
	}
	producer.SetChannel(channel)
	s.writeChannel(w, r, 200, channel)
}
