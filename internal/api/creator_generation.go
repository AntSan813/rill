package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func (s *Server) registerCreatorGenerationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/channels/{id}/draft-generations", s.startCreatorGeneration)
	mux.HandleFunc("GET /v1/channels/{id}/draft-generations", s.creatorGenerations)
	mux.HandleFunc("GET /v1/channels/{id}/draft-generations/{generation}", s.creatorGeneration)
}

func (s *Server) creatorGenerationFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrCreatorGenerationChanged):
		apiError(w, 409, "generation_request_changed", "Retry the exact generation request or deliberately choose a new request ID.")
	case errors.Is(err, store.ErrCreatorGenerationInvalid):
		apiError(w, 422, "invalid_generation_request", "Choose one nonempty saved story-document revision, current station settings and a request ID within 128 characters.")
	case errors.Is(err, store.ErrCreatorGenerationPermission):
		s.creatorMachineFailure(w, err)
	case errors.Is(err, providers.ErrUnavailable):
		apiError(w, 503, "generation_unavailable", "A generated text provider and bounded production manager must be configured for this action.")
	default:
		s.creatorFailure(w, err)
	}
}

func (s *Server) creatorGenerationView(w http.ResponseWriter, r *http.Request, value domain.CreatorGeneration) (domain.CreatorGeneration, bool) {
	if !s.creatorReferenceScope(w, r, value.StationID, []domain.StoryDocumentReference{{DocumentID: value.DocumentID, Revision: value.DocumentRevision}}) {
		return value, false
	}
	if value.Draft != nil {
		if !s.creatorDraftReferenceScope(w, r, *value.Draft) {
			return value, false
		}
		draft := s.draftView(*value.Draft, r)
		value.Draft = &draft
	}
	return value, true
}

func (s *Server) creatorGenerations(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	values, err := s.Store.CreatorGenerations(r.Context(), r.PathValue("id"), actor, s.now())
	if err != nil {
		s.creatorGenerationFailure(w, err)
		return
	}
	for i, value := range values {
		visible, ok := s.creatorGenerationView(w, r, value)
		if !ok {
			return
		}
		values[i] = visible
	}
	writeJSON(w, 200, values)
}

func (s *Server) creatorGeneration(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	value, err := s.Store.CreatorGeneration(r.Context(), r.PathValue("id"), r.PathValue("generation"), actor, s.now())
	if err != nil {
		s.creatorGenerationFailure(w, err)
		return
	}
	value, ok = s.creatorGenerationView(w, r, value)
	if !ok {
		return
	}
	writeJSON(w, 200, value)
}

func sameGenerationRequest(value domain.CreatorGeneration, request domain.CreatorGenerationRequest) bool {
	return value.RequestID == request.RequestID && value.DocumentID == request.DocumentID && value.DocumentRevision == request.DocumentRevision && value.SettingsVersion == request.SettingsVersion
}

func (s *Server) startCreatorGeneration(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	var request domain.CreatorGenerationRequest
	if !decode(w, r, &request) {
		return
	}
	station := r.PathValue("id")
	channel, err := s.Store.Channel(r.Context(), station)
	if err != nil {
		s.creatorGenerationFailure(w, err)
		return
	}
	if actor != channel.OwnerID || channel.OwnerID == "system" || !channel.ManualPublication() {
		s.creatorGenerationFailure(w, store.ErrNotFound)
		return
	}
	if err = s.ownerCapability(r.Context(), channel.OwnerID, plans.NewProduction); err != nil {
		s.creatorGenerationFailure(w, err)
		return
	}
	if err = s.ownerCapability(r.Context(), channel.OwnerID, plans.WriteScripts); err != nil {
		s.creatorGenerationFailure(w, err)
		return
	}
	if request.RequestID == "" || len(request.RequestID) > 128 || request.DocumentID == "" || len(request.DocumentID) > 128 || request.DocumentRevision < 1 || request.SettingsVersion < 1 {
		s.creatorGenerationFailure(w, store.ErrCreatorGenerationInvalid)
		return
	}
	// Serialize only admission/claim, never provider work. Existing receipts are
	// resolved before Stop, concurrency and current provider checks.
	s.creatorGenerationMu.Lock()
	defer s.creatorGenerationMu.Unlock()
	id := domain.Hash("creator-generation-v1", station, request.RequestID)
	value, err := s.Store.CreatorGeneration(r.Context(), station, id, actor, s.now())
	if err == nil {
		if !sameGenerationRequest(value, request) {
			s.creatorGenerationFailure(w, store.ErrCreatorGenerationChanged)
			return
		}
		value, ok = s.creatorGenerationView(w, r, value)
		if !ok {
			return
		}
		w.Header().Set("Location", "/v1/channels/"+station+"/draft-generations/"+value.ID)
		writeJSON(w, 202, value)
		return
	}
	if !errors.Is(err, store.ErrNotFound) {
		s.creatorGenerationFailure(w, err)
		return
	}
	producer, err := s.channelProducer(r.Context(), station)
	if err != nil {
		s.creatorGenerationFailure(w, err)
		return
	}
	ctx := producer.PinModels(r.Context())
	writer := producer.TextProviderFor(ctx, domain.RoleWriter)
	gate := s.Production
	if gate == nil {
		gate = producer.Admission
	}
	if s.Audio == nil || writer == nil || writer.Info().Mode != "generated" || gate == nil {
		s.creatorGenerationFailure(w, providers.ErrUnavailable)
		return
	}
	if !providers.AdmissionAvailable(writer) {
		s.creatorGenerationFailure(w, providers.ErrUnavailable)
		return
	}
	if s.Audio.Context != nil && s.Audio.Context.Err() != nil {
		s.creatorGenerationFailure(w, providers.ErrUnavailable)
		return
	}
	ctx = usage.WithScope(ctx, station, id, "creator_dialogue")
	ctx, release, err := gate.BeginJob(ctx)
	if err != nil {
		s.creatorGenerationFailure(w, err)
		return
	}
	input, started, err := s.Store.StartCreatorGeneration(ctx, station, actor, request, s.now())
	if err != nil {
		release()
		s.creatorGenerationFailure(w, err)
		return
	}
	value, ok = s.creatorGenerationView(w, r, input.Generation)
	if !ok {
		if started {
			cleanup, done := context.WithTimeout(context.Background(), 2*time.Second)
			err = s.Store.FailCreatorGeneration(cleanup, station, input.Generation.ID, generationError(store.ErrCreatorCredentialScope), s.now())
			done()
			if err != nil && s.Logger != nil {
				s.Logger.Error("Creator generation receipt failed", "event", "creator_generation_receipt_failed")
			}
		}
		release()
		return
	}
	if started {
		ctx = auth.WithCreatorGeneration(ctx, input.Scope)
		jobCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		err = s.Audio.StartTask(jobCtx, domain.Hash("creator-generation-job-v1", station, input.Generation.ID), func(work context.Context) error {
			defer release()
			defer cancel()
			prepare := func() error {
				if err := s.Store.CheckCreatorGeneration(work, station, s.now()); err != nil {
					return err
				}
				content, err := producer.GenerateCreatorDocument(work, input.Channel, input.Document)
				if err != nil {
					return err
				}
				_, err = s.Store.CompleteCreatorGeneration(work, station, input.Generation.ID, content, writer.Info(), s.now())
				return err
			}
			if err := prepare(); err != nil {
				cleanup, done := context.WithTimeout(context.Background(), 2*time.Second)
				defer done()
				if failure := s.Store.FailCreatorGeneration(cleanup, station, input.Generation.ID, generationError(err), s.now()); failure != nil && s.Logger != nil {
					s.Logger.Error("Creator generation receipt failed", "event", "creator_generation_receipt_failed")
				}
			}
			return nil
		})
		if err != nil {
			release()
			cancel()
			cleanup, done := context.WithTimeout(context.Background(), 2*time.Second)
			defer done()
			if failErr := s.Store.FailCreatorGeneration(cleanup, station, input.Generation.ID, generationError(err), s.now()); failErr != nil {
				s.creatorGenerationFailure(w, failErr)
				return
			}
			value, err = s.Store.CreatorGeneration(r.Context(), station, input.Generation.ID, actor, s.now())
			if err != nil {
				s.creatorGenerationFailure(w, err)
				return
			}
		}
	} else {
		release()
	}
	w.Header().Set("Location", "/v1/channels/"+station+"/draft-generations/"+value.ID)
	writeJSON(w, 202, value)
}

func generationError(err error) domain.CreatorGenerationError {
	if blocked, ok := usage.Blocked(err); ok {
		return domain.CreatorGenerationError{Code: blocked.Code, Message: blocked.Message}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return domain.CreatorGenerationError{Code: "generation_timeout", Message: "This generation reached its deadline. Review saved work before deliberately requesting another attempt."}
	case errors.Is(err, context.Canceled):
		return domain.CreatorGenerationError{Code: "generation_interrupted", Message: "This generation was interrupted. Review saved work before deliberately requesting another attempt."}
	case errors.Is(err, editorial.ErrReviewRejected):
		return domain.CreatorGenerationError{Code: "generation_review_rejected", Message: "Model review did not approve the generated transcript. No draft was saved."}
	case errors.Is(err, store.ErrConflict):
		return domain.CreatorGenerationError{Code: "settings_changed", Message: "Station settings changed while this draft was being generated. No draft was saved."}
	case errors.Is(err, store.ErrCreatorCredential):
		return domain.CreatorGenerationError{Code: "creator_credential_required", Message: "The requesting credential or account access changed. No draft was saved."}
	case errors.Is(err, store.ErrCreatorGenerationPermission):
		return domain.CreatorGenerationError{Code: "generation_permission_required", Message: "The requesting credential no longer permits generation. No draft was saved."}
	case errors.Is(err, store.ErrCreatorCredentialScope), errors.Is(err, store.ErrNotFound):
		return domain.CreatorGenerationError{Code: "not_found", Message: "The original station or document is no longer available to this request."}
	default:
		return domain.CreatorGenerationError{Code: "generation_failed", Message: "Generation did not produce an approved, valid transcript. No draft was saved. Review saved work before deliberately requesting another attempt."}
	}
}
