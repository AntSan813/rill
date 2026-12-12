package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerListenerRoutes(mux *http.ServeMux) {
	err := s.Store.EnsureListenerSchema(context.Background(), s.now())
	register := func(pattern string, handler http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err != nil {
				s.fail(w, err)
				return
			}
			handler(w, r)
		})
	}
	register("GET /v1/listeners/{id}/insights", s.listenerInsights)
	register("GET /v1/listeners/{id}/preferences", s.listenerPreferences)
	register("PATCH /v1/listeners/{id}/preferences", s.updateListenerPreferences)
	register("POST /v1/listeners/{id}/sessions/{session}", s.listeningHeartbeat)
	register("POST /v1/listeners/{id}/plays", s.listenerPlay)
	register("POST /v1/listeners/{id}/client-errors", s.listenerClientErrors)
}

// Browser identity is a trusted-local convention. An explicit actor cannot read
// or modify another browser's path; this is not a public account/auth boundary.
func matchingListener(w http.ResponseWriter, r *http.Request) bool {
	if !validListener(w, r) {
		return false
	}
	if principal, ok := auth.FromContext(r.Context()); ok {
		if principal.ListenerID != r.PathValue("id") {
			apiError(w, http.StatusForbidden, "listener_mismatch", "Use your authenticated listener ID.")
			return false
		}
		return true
	}
	if actor := r.Header.Get("X-FinalFM-Listener"); actor != "" && actor != r.PathValue("id") {
		apiError(w, http.StatusForbidden, "listener_mismatch", "Use this browser's listener ID")
		return false
	}
	return true
}

func (s *Server) listenerStation(w http.ResponseWriter, r *http.Request, stationID string) bool {
	channel, err := s.Store.Channel(r.Context(), stationID)
	if err != nil {
		s.fail(w, err)
		return false
	}
	if !s.channelVisible(channel, r.PathValue("id")) {
		apiError(w, http.StatusNotFound, "not_found", "The requested resource does not exist")
		return false
	}
	return true
}

func (s *Server) listenerPreferences(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	value, err := s.Store.ListenerPreferences(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) updateListenerPreferences(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	var body store.ListenerPreferencePatch
	if !decode(w, r, &body) {
		return
	}
	if err := body.Validate(); err != nil {
		apiError(w, http.StatusBadRequest, "invalid_preferences", err.Error())
		return
	}
	if body.FavoriteStationIDs != nil {
		for _, id := range *body.FavoriteStationIDs {
			if !s.listenerStation(w, r, id) {
				return
			}
		}
	}
	value, err := s.Store.SaveListenerPreferences(r.Context(), r.PathValue("id"), body)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) listenerInsights(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	days := 30
	if value := r.URL.Query().Get("days"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed != 0 && parsed != 1 && parsed != 7 && parsed != 30 {
			apiError(w, http.StatusBadRequest, "invalid_period", "Choose 1, 7, 30 days or 0 for all time")
			return
		}
		days = parsed
	}
	value, err := s.Store.ListenerInsights(r.Context(), r.PathValue("id"), days, s.now())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) listeningHeartbeat(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	if !listenerID.MatchString(r.PathValue("session")) {
		apiError(w, http.StatusBadRequest, "invalid_session", "Use a session ID of 1–80 letters, numbers, underscores or hyphens")
		return
	}
	var body store.ListeningHeartbeat
	if !decode(w, r, &body) {
		return
	}
	if principal, ok := auth.FromContext(r.Context()); ok {
		body.AuthenticatedAccountID = principal.AccountID
	}
	if body.StationID != nil && !s.listenerStation(w, r, *body.StationID) {
		return
	}
	if s.Auth != nil {
		for _, item := range body.Segments {
			if body.StationID != nil {
				// A shared recording can be published through several stations.
				// Authorize the listener's selected association rather than the
				// first readable association returned by media discovery.
				if !s.requireStationSegment(w, r, *body.StationID, item.SegmentID) {
					return
				}
				continue
			}
			segment, err := s.Store.Segment(r.Context(), item.SegmentID)
			if err != nil {
				s.fail(w, err)
				return
			}
			if _, ok := s.segmentChannel(w, r, segment); !ok {
				return
			}
		}
	}
	value, err := s.Store.RecordListening(r.Context(), r.PathValue("id"), r.PathValue("session"), body, s.now())
	if errors.Is(err, store.ErrListenerSessionNotStarted) {
		apiError(w, http.StatusConflict, "session_not_started", "Register a listening session with zero milliseconds before sending activity")
		return
	}
	if errors.Is(err, store.ErrInvalidListening) {
		apiError(w, http.StatusBadRequest, "invalid_listening", "Send complete monotonic wall-clock counters for a registered listening session")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if value.New && body.StationID != nil {
		s.wakeDeveloperPreparation()
	}
	writeJSON(w, http.StatusOK, value)
}

var listenerID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)

func validListener(w http.ResponseWriter, r *http.Request) bool {
	if !listenerID.MatchString(r.PathValue("id")) {
		apiError(w, 400, "invalid_listener", "Use a listener ID of 1-80 letters, numbers, underscores or hyphens")
		return false
	}
	return true
}
func (s *Server) completed(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	var body struct {
		CompletionID  string              `json:"completion_id"`
		StationID     string              `json:"station_id"`
		PublicationID string              `json:"publication_id"`
		SegmentID     string              `json:"segment_id"`
		Coverage      *domain.CoverageKey `json:"coverage"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.SegmentID == "" {
		apiError(w, 400, "segment_required", "Provide a completed segment ID")
		return
	}
	if body.CompletionID != "" || body.StationID != "" || body.PublicationID != "" || body.Coverage != nil {
		if !listenerID.MatchString(body.CompletionID) || body.StationID == "" || !coverageIdentifier.MatchString(body.PublicationID) || body.Coverage == nil || !body.Coverage.Valid() {
			apiError(w, 400, "exact_completion_required", "Provide a stable completion ID and the exact station, publication, segment and coverage.")
			return
		}
		value := domain.ExactCompletion{CompletionID: body.CompletionID, StationID: body.StationID, PublicationID: body.PublicationID, SegmentID: body.SegmentID, Coverage: *body.Coverage}
		if principal, ok := auth.FromContext(r.Context()); ok {
			value.AuthenticatedAccountID = principal.AccountID
		}
		accepted, err := s.Store.CompletePublication(r.Context(), r.PathValue("id"), requestActor(r), localAdmin(r), value, s.now())
		if errors.Is(err, store.ErrCompletionChanged) {
			apiError(w, 409, "completion_changed", "This completion ID already identifies another exact publication.")
			return
		}
		if errors.Is(err, store.ErrCompletionInvalid) {
			apiError(w, 409, "completion_mismatch", "Completion coverage must match the exact published station conversation.")
			return
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		s.wakeDeveloperPreparation()
		writeJSON(w, 200, map[string]any{"status": "recorded", "completion": accepted})
		return
	}
	if s.Auth != nil {
		segment, err := s.Store.Segment(r.Context(), body.SegmentID)
		if err != nil {
			s.fail(w, err)
			return
		}
		if _, ok := s.segmentChannel(w, r, segment); !ok {
			return
		}
	}
	err := s.Store.MarkHeard(r.Context(), r.PathValue("id"), body.SegmentID, s.now())
	if err != nil {
		s.fail(w, err)
		return
	}
	s.wakeDeveloperPreparation()
	writeJSON(w, 200, map[string]string{"status": "recorded"})
}
func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	values, err := s.Store.History(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, values)
}
