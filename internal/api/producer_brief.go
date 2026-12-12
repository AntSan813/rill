package api

import (
	"errors"
	"net/http"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerProducerBriefRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/producer-brief/catalog", s.producerBriefCatalog)
	mux.HandleFunc("PUT /v1/channels/{id}/producer-brief", s.saveProducerBrief)
	mux.HandleFunc("GET /v1/channels/{id}/producer-brief/revisions", s.producerBriefRevisions)
}

func (s *Server) producerBriefCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.listenerActor(w, r); !ok {
		return
	}
	if !s.requirePlan(w, r, plans.CreateStations) {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, domain.ProducerBriefCatalog())
}

func invalidProducerBrief(w http.ResponseWriter, field, message string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_brief", "field": field, "message": message})
}

func canAccessProducerBrief(channel domain.Channel, actor string, admin bool) bool {
	if channel.OwnerID == "system" {
		return admin
	}
	return actor != "" && channel.OwnerID == actor
}

func (s *Server) saveProducerBrief(w http.ResponseWriter, r *http.Request) {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), false)
	if !ok {
		return
	}
	if !canAccessProducerBrief(producer.SnapshotChannel(), requestActor(r), localAdmin(r)) {
		apiError(w, http.StatusForbidden, "station_read_only", "Only the station's owner or a system station's administrator can access its producer brief.")
		return
	}
	if !s.requirePlan(w, r, plans.CreateStations) {
		return
	}
	var body struct {
		SettingsVersion       int                   `json:"settings_version"`
		ProducerBriefRevision *int                  `json:"producer_brief_revision"`
		ProducerBrief         *domain.ProducerBrief `json:"producer_brief"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.ProducerBrief == nil {
		invalidProducerBrief(w, "producer_brief", "Supply a producer brief.")
		return
	}
	if body.ProducerBriefRevision == nil {
		invalidProducerBrief(w, "producer_brief_revision", "Load the current brief revision before saving.")
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	channel := producer.SnapshotChannel()
	channel.ProducerBrief = body.ProducerBrief
	channel.UpdatedAt = s.now()
	actor := requestActor(r)
	if auth.IsOperator(r.Context()) || actor == "" && localAdmin(r) {
		actor = auth.OperatorID
	}
	saved, err := s.Store.SaveChannelWithBriefRevision(r.Context(), channel, body.SettingsVersion, *body.ProducerBriefRevision, store.BriefRevision{SavedAt: channel.UpdatedAt, SavedBy: actor, Origin: "owner"})
	if err != nil {
		var invalid *domain.BriefValidationError
		switch {
		case errors.As(err, &invalid):
			invalidProducerBrief(w, invalid.Field, invalid.Message)
		case errors.Is(err, store.ErrConflict):
			apiError(w, http.StatusConflict, "settings_changed", "Station settings or producer brief changed in another window. Reload before saving.")
		default:
			s.fail(w, err)
		}
		return
	}
	producer.SetChannel(saved)
	w.Header().Set("Cache-Control", "private, no-store")
	s.writeChannel(w, r, http.StatusOK, saved)
}

func (s *Server) producerBriefRevisions(w http.ResponseWriter, r *http.Request) {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), false)
	if !ok {
		return
	}
	if !canAccessProducerBrief(producer.SnapshotChannel(), requestActor(r), localAdmin(r)) {
		apiError(w, http.StatusForbidden, "station_read_only", "Only the station's owner or a system station's administrator can access its producer brief.")
		return
	}
	revisions, err := s.Store.BriefRevisions(r.Context(), r.PathValue("id"), domain.BriefRevisionsListed)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, revisions)
}
