package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerStationReadinessRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/stations/{id}/readiness", s.stationReadiness)
	mux.HandleFunc("PUT /v1/stations/{id}/readiness", s.saveStationReadiness)
}

type stationReadinessResponse struct {
	domain.ReadinessSettings
	Revision        int                   `json:"revision"`
	Stage           domain.ReadinessStage `json:"stage"`
	Target          int                   `json:"target"`
	Ready           *int                  `json:"ready"`
	InProgress      *int                  `json:"in_progress"`
	AheadShareUsed  *float64              `json:"ahead_share_used"`
	NextFillAt      *time.Time            `json:"next_fill_at"`
	UsualTuneInHour *int                  `json:"usual_tune_in_hour,omitempty"`
	Timezone        string                `json:"timezone"`
}

func (s *Server) readinessAccess(w http.ResponseWriter, r *http.Request) bool {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), false)
	if !ok {
		return false
	}
	// Readiness has the same private editorial audience as the producer brief:
	// the owner, or an administrator editing a system station.
	if !canAccessProducerBrief(producer.SnapshotChannel(), requestActor(r), localAdmin(r)) {
		apiError(w, http.StatusForbidden, "station_read_only", "Only the station's owner or a system station's administrator can access readiness settings.")
		return false
	}
	return true
}

func (s *Server) writeStationReadiness(w http.ResponseWriter, r *http.Request, revision store.ReadinessRevision) {
	now := s.now()
	state, err := s.readinessPolicyState(r.Context(), r.PathValue("id"), now)
	if err != nil {
		s.fail(w, err)
		return
	}
	revision = state.Revision
	if err := s.readinessFillTime(r.Context(), r.PathValue("id"), &state, now); err != nil {
		s.fail(w, err)
		return
	}
	ready, progress := 0, 0
	producer, err := s.channelProducer(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if state.Target > 0 {
		_, ready, progress, err = s.readinessCandidates(s.pinModels(r.Context()), producer, state, stationProductionActor(producer.SnapshotChannel()))
		if err != nil {
			s.fail(w, err)
			return
		}
	} else {
		operations, err := s.Store.ReadinessWorkflows(r.Context(), r.PathValue("id"), now)
		if err != nil {
			s.fail(w, err)
			return
		}
		for _, operation := range operations {
			if s.readinessWorkflowCurrent(r.Context(), producer, operation, nil) {
				progress++
			}
		}
	}
	if ready+progress >= state.Target {
		state.NextFillAt = nil
	}
	value := stationReadinessResponse{
		ReadinessSettings: revision.Readiness, Revision: revision.Revision, Stage: state.Stage,
		Target: state.Target, Ready: &ready, InProgress: &progress,
		AheadShareUsed: state.ShareUsed, NextFillAt: state.NextFillAt,
		UsualTuneInHour: state.Hour, Timezone: state.Zone.String(),
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) stationReadiness(w http.ResponseWriter, r *http.Request) {
	if !s.readinessAccess(w, r) {
		return
	}
	revision, err := s.Store.StationReadiness(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeStationReadiness(w, r, revision)
}

func invalidReadiness(w http.ResponseWriter, field, message string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_readiness", "field": field, "message": message})
}

func (s *Server) saveStationReadiness(w http.ResponseWriter, r *http.Request) {
	if !s.readinessAccess(w, r) || !s.requirePlan(w, r, plans.CreateStations) {
		return
	}
	var body struct {
		domain.ReadinessSettings
		Revision *int `json:"revision"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Revision == nil {
		invalidReadiness(w, "revision", "Load the current readiness revision before saving.")
		return
	}
	actor := requestActor(r)
	if auth.IsOperator(r.Context()) || actor == "" && localAdmin(r) {
		actor = auth.OperatorID
	}
	revision, err := s.Store.SaveReadinessRevision(r.Context(), r.PathValue("id"), *body.Revision, body.ReadinessSettings, store.ReadinessRevision{SavedAt: s.now(), SavedBy: actor, Origin: "owner"})
	if err != nil {
		var invalid *domain.ReadinessValidationError
		switch {
		case errors.As(err, &invalid):
			invalidReadiness(w, invalid.Field, invalid.Message)
		case errors.Is(err, store.ErrConflict):
			apiError(w, http.StatusConflict, "settings_changed", "Readiness settings changed in another window. Reload before saving.")
		default:
			s.fail(w, err)
		}
		return
	}
	s.wakeDeveloperPreparation()
	s.writeStationReadiness(w, r, revision)
}
