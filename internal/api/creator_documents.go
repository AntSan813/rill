package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerStoryDocumentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/channels/{id}/story-documents", s.creatorStoryDocuments)
	mux.HandleFunc("POST /v1/channels/{id}/story-documents", s.createCreatorStoryDocument)
	mux.HandleFunc("GET /v1/channels/{id}/story-documents/{document}", s.creatorStoryDocument)
	mux.HandleFunc("GET /v1/channels/{id}/story-documents/{document}/revisions/{revision}", s.creatorStoryDocument)
	mux.HandleFunc("PATCH /v1/channels/{id}/story-documents/{document}", s.saveCreatorStoryDocument)
}

func (s *Server) creatorDocumentOwner(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return "", "", false
	}
	channel, err := s.Store.Channel(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return "", "", false
	}
	return channel.OwnerID, actor, true
}

func (s *Server) creatorDocumentFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrStoryDocumentChanged):
		apiError(w, http.StatusConflict, "story_document_changed", "This story document changed or its external ID already exists. Keep your local text and reload deliberately.")
	case errors.Is(err, store.ErrStoryDocumentOperationChanged):
		apiError(w, http.StatusConflict, "story_document_request_changed", "Retry the exact story operation or use a new request ID.")
	default:
		s.creatorFailure(w, err)
	}
}

func (s *Server) creatorDocumentScope(w http.ResponseWriter, r *http.Request, value domain.StoryDocument) bool {
	if credential, machine := auth.CreatorCredentialFromContext(r.Context()); machine && value.OriginStationID != credential.StationID {
		s.creatorMachineFailure(w, store.ErrCreatorCredentialScope)
		return false
	}
	return true
}

func (s *Server) creatorStoryDocuments(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	owner, actor, ok := s.creatorDocumentOwner(w, r)
	if !ok {
		return
	}
	values, err := s.Store.StoryDocuments(r.Context(), owner, actor, localAdmin(r))
	if err != nil {
		s.creatorDocumentFailure(w, err)
		return
	}
	if credential, machine := auth.CreatorCredentialFromContext(r.Context()); machine {
		visible := []domain.StoryDocument{}
		for _, value := range values {
			if value.OriginStationID == credential.StationID {
				visible = append(visible, value)
			}
		}
		values = visible
	}
	writeJSON(w, http.StatusOK, values)
}

func (s *Server) creatorStoryDocument(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	owner, actor, ok := s.creatorDocumentOwner(w, r)
	if !ok {
		return
	}
	var value domain.StoryDocument
	var err error
	if raw := r.PathValue("revision"); raw != "" {
		revision, parseErr := strconv.Atoi(raw)
		if parseErr != nil || revision < 1 {
			apiError(w, http.StatusBadRequest, "invalid_story_revision", "Use a positive story-document revision.")
			return
		}
		value, err = s.Store.StoryDocumentRevision(r.Context(), owner, r.PathValue("document"), revision, actor, localAdmin(r))
	} else {
		value, err = s.Store.StoryDocument(r.Context(), owner, r.PathValue("document"), actor, localAdmin(r))
	}
	if err != nil {
		s.creatorDocumentFailure(w, err)
		return
	}
	if !s.creatorDocumentScope(w, r, value) {
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) createCreatorStoryDocument(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	owner, actor, ok := s.creatorDocumentOwner(w, r)
	if !ok || !s.requirePlan(w, r, plans.WriteScripts) {
		return
	}
	var request store.StoryDocumentCreateRequest
	if !decode(w, r, &request) {
		return
	}
	request.OriginStationID = r.PathValue("id")
	value, err := s.Store.CreateStoryDocument(r.Context(), owner, actor, localAdmin(r), request, s.now())
	if err != nil {
		s.creatorDocumentFailure(w, err)
		return
	}
	if !s.creatorDocumentScope(w, r, value) {
		return
	}
	w.Header().Set("Location", "/v1/channels/"+request.OriginStationID+"/story-documents/"+value.ID)
	writeJSON(w, http.StatusCreated, value)
}

func (s *Server) saveCreatorStoryDocument(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	owner, actor, ok := s.creatorDocumentOwner(w, r)
	if !ok || !s.requirePlan(w, r, plans.WriteScripts) {
		return
	}
	var request store.StoryDocumentSaveRequest
	if !decode(w, r, &request) {
		return
	}
	value, err := s.Store.SaveStoryDocument(r.Context(), owner, r.PathValue("document"), actor, localAdmin(r), request, s.now())
	if err != nil {
		s.creatorDocumentFailure(w, err)
		return
	}
	if !s.creatorDocumentScope(w, r, value) {
		return
	}
	writeJSON(w, http.StatusOK, value)
}
