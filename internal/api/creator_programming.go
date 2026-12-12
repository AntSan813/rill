package api

import (
	"errors"
	"net/http"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerStationProgrammingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/channels/{id}/programming", s.creatorStationProgramming)
	mux.HandleFunc("PATCH /v1/channels/{id}/programming", s.applyCreatorStationProgramming)
}

func (s *Server) creatorProgrammingFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrStationProgrammingChanged):
		apiError(w, http.StatusConflict, "station_programming_changed", "Reload the running order's current revision before changing it.")
	case errors.Is(err, store.ErrStationProgrammingOperationChanged):
		apiError(w, http.StatusConflict, "station_programming_request_changed", "Retry the exact running-order operation or use a new request ID.")
	case errors.Is(err, store.ErrStationProgrammingInvalid):
		apiError(w, http.StatusBadRequest, "invalid_station_programming", err.Error())
	default:
		s.creatorFailure(w, err)
	}
}

func (s *Server) creatorStationProgramming(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	value, err := s.Store.StationProgramming(r.Context(), r.PathValue("id"), actor, localAdmin(r))
	if err != nil {
		s.creatorProgrammingFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) applyCreatorStationProgramming(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.creatorActor(w, r)
	if !ok || !s.requirePlan(w, r, plans.PublishScripts) {
		return
	}
	var request domain.StationProgrammingRequest
	if !decode(w, r, &request) {
		return
	}
	value, err := s.Store.ApplyStationProgramming(r.Context(), r.PathValue("id"), actor, localAdmin(r), request, s.now())
	if err != nil {
		s.creatorProgrammingFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}
