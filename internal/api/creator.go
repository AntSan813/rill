package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerCreatorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/channels/{id}/drafts", s.creatorDrafts)
	mux.HandleFunc("POST /v1/channels/{id}/drafts", s.createCreatorDraft)
	mux.HandleFunc("GET /v1/channels/{id}/drafts/{draft}", s.creatorDraft)
	mux.HandleFunc("PATCH /v1/channels/{id}/drafts/{draft}", s.saveCreatorDraft)
	mux.HandleFunc("POST /v1/channels/{id}/drafts/{draft}/publish", s.publishCreatorDraft)
	mux.HandleFunc("GET /v1/channels/{id}/publications", s.creatorPublications)
	mux.HandleFunc("GET /v1/channels/{id}/publications/{publication}", s.creatorPublication)
	mux.HandleFunc("POST /v1/channels/{id}/publications/{publication}/withdraw", s.withdrawCreatorPublication)
}

func (s *Server) creatorActor(w http.ResponseWriter, r *http.Request) (string, bool) {
	if _, ok := s.requestChannel(w, r, r.PathValue("id"), true); !ok {
		return "", false
	}
	return s.listenerActor(w, r)
}

func (s *Server) creatorFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrCreatorCredential), errors.Is(err, store.ErrCreatorCredentialScope):
		s.creatorMachineFailure(w, err)
	case errors.Is(err, store.ErrDraftOperationChanged):
		apiError(w, 409, "draft_request_changed", "Retry the exact draft operation or use a new request ID.")
	case errors.Is(err, store.ErrDraftChanged):
		apiError(w, 409, "draft_changed", "This draft changed in another window. Keep your local text and reload deliberately.")
	case errors.Is(err, store.ErrConflict):
		apiError(w, 409, "settings_changed", "Station settings changed. Review the saved cast and retry publication.")
	case errors.Is(err, store.ErrPublishOperationChanged):
		apiError(w, 409, "publication_request_changed", "Use a new request ID for a different publication operation.")
	case errors.Is(err, store.ErrPublicationChanged):
		apiError(w, 409, "publication_changed", "This draft revision was already published. Edit and save before publishing a different version.")
	case errors.Is(err, store.ErrNewerDevelopment):
		apiError(w, 409, "newer_development", "New reporting is available. Start from its published transcript to keep the development explicit.")
	case errors.Is(err, store.ErrCreatorInvalid):
		apiError(w, 422, "invalid_creator_content", err.Error())
	default:
		s.fail(w, err)
	}
}

func (s *Server) creatorDrafts(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	values, err := s.Store.CreatorDrafts(r.Context(), r.PathValue("id"), actor, localAdmin(r))
	if err != nil {
		s.creatorFailure(w, err)
		return
	}
	for i := range values {
		if !s.creatorDraftReferenceScope(w, r, values[i]) {
			return
		}
		values[i] = s.draftView(values[i], r)
	}
	writeJSON(w, 200, values)
}

func (s *Server) creatorDraft(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	value, err := s.Store.CreatorDraft(r.Context(), r.PathValue("id"), r.PathValue("draft"), actor, localAdmin(r))
	if err != nil {
		s.creatorFailure(w, err)
		return
	}
	if !s.creatorDraftReferenceScope(w, r, value) {
		return
	}
	writeJSON(w, 200, s.draftView(value, r))
}

func (s *Server) createCreatorDraft(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	if !s.requirePlan(w, r, plans.WriteScripts) {
		return
	}
	var body struct {
		FromSegmentID string                 `json:"from_segment_id"`
		Content       *domain.CreatorContent `json:"content"`
		ExternalID    string                 `json:"external_id,omitempty"`
		RequestID     string                 `json:"request_id,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	if len(body.FromSegmentID) > 128 || body.FromSegmentID != "" && body.Content != nil {
		apiError(w, 400, "invalid_draft", "Choose a blank original or one exact published transcript to copy.")
		return
	}
	if _, machine := auth.CreatorCredentialFromContext(r.Context()); machine && (body.ExternalID == "" || body.RequestID == "") {
		apiError(w, 400, "creator_request_id_required", "Provide external_id and request_id for retry-safe draft creation.")
		return
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		s.fail(w, err)
		return
	}
	draft := domain.CreatorDraft{ID: "draft-" + hex.EncodeToString(nonce[:]), StationID: r.PathValue("id"), FromSegmentID: body.FromSegmentID}
	if body.Content != nil {
		draft.Content = *body.Content
	}
	var value domain.CreatorDraft
	var err error
	if body.ExternalID != "" || body.RequestID != "" {
		value, err = s.Store.CreateCreatorDraftWithRequest(r.Context(), draft, actor, localAdmin(r), body.ExternalID, body.RequestID, s.now())
	} else {
		value, err = s.Store.CreateCreatorDraft(r.Context(), draft, actor, localAdmin(r), s.now())
	}
	if err != nil {
		s.creatorFailure(w, err)
		return
	}
	if !s.creatorDraftReferenceScope(w, r, value) {
		return
	}
	w.Header().Set("Location", "/v1/channels/"+value.StationID+"/drafts/"+value.ID)
	writeJSON(w, 201, s.draftView(value, r))
}

func (s *Server) saveCreatorDraft(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	if !s.requirePlan(w, r, plans.WriteScripts) {
		return
	}
	var body struct {
		Revision  int                   `json:"revision"`
		Content   domain.CreatorContent `json:"content"`
		RequestID string                `json:"request_id,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	if _, machine := auth.CreatorCredentialFromContext(r.Context()); machine && body.RequestID == "" {
		apiError(w, 400, "creator_request_id_required", "Provide request_id for a retry-safe draft save.")
		return
	}
	var value domain.CreatorDraft
	var err error
	if body.RequestID != "" {
		value, err = s.Store.SaveCreatorDraftWithRequest(r.Context(), r.PathValue("id"), r.PathValue("draft"), actor, localAdmin(r), body.Revision, body.Content, body.RequestID, s.now())
	} else {
		value, err = s.Store.SaveCreatorDraft(r.Context(), r.PathValue("id"), r.PathValue("draft"), actor, localAdmin(r), body.Revision, body.Content, s.now())
	}
	if err != nil {
		s.creatorFailure(w, err)
		return
	}
	if !s.creatorDraftReferenceScope(w, r, value) {
		return
	}
	writeJSON(w, 200, s.draftView(value, r))
}

func (s *Server) publishCreatorDraft(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	if !s.requirePlan(w, r, plans.PublishScripts) {
		return
	}
	var body store.CreatorPublishRequest
	if !decode(w, r, &body) {
		return
	}
	handle := actor
	if principal, ok := auth.FromContext(r.Context()); ok {
		handle = principal.Handle
	}
	value, err := s.Store.PublishCreatorDraft(r.Context(), r.PathValue("id"), r.PathValue("draft"), actor, handle, localAdmin(r), body, s.now())
	if err != nil {
		s.creatorFailure(w, err)
		return
	}
	if !s.creatorResultReferenceScope(w, r, value) {
		return
	}
	writeJSON(w, 200, s.publishedResult(value, r))
}

func (s *Server) creatorPublications(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requestChannel(w, r, r.PathValue("id"), false); !ok {
		return
	}
	channel, err := s.Store.Channel(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	values, err := s.Store.StationPublications(r.Context(), channel.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	visible := []domain.Publication{}
	for _, value := range values {
		if domain.CanReadPublication(channel, value, actor, localAdmin(r)) {
			if !s.creatorReferenceScope(w, r, channel.ID, snapshotDocumentReferences(value.StoryReferences)) {
				return
			}
			visible = append(visible, s.publishedPublication(value, r))
		}
	}
	writeJSON(w, 200, visible)
}

func (s *Server) creatorPublication(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requestChannel(w, r, r.PathValue("id"), false); !ok {
		return
	}
	value, err := s.Store.Publication(r.Context(), r.PathValue("id"), r.PathValue("publication"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.creatorReferenceScope(w, r, value.StationID, snapshotDocumentReferences(value.StoryReferences)) {
		return
	}
	if !s.requireStationSegment(w, r, value.StationID, value.SegmentID) {
		return
	}
	segment, err := s.Store.Segment(r.Context(), value.SegmentID)
	if err != nil {
		s.fail(w, err)
		return
	}
	result := store.CreatorPublishResult{Publication: value, Segment: segment}
	if !s.creatorResultReferenceScope(w, r, result) {
		return
	}
	writeJSON(w, 200, s.publishedResult(result, r))
}

func (s *Server) withdrawCreatorPublication(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	value, err := s.Store.WithdrawPublication(r.Context(), r.PathValue("id"), r.PathValue("publication"), actor, localAdmin(r), s.now())
	if err != nil {
		s.creatorFailure(w, err)
		return
	}
	writeJSON(w, 200, s.publishedPublication(value, r))
}
