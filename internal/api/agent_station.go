package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerAgentStationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/channels/{id}/agent-source", s.getAgentSource)
	mux.HandleFunc("PUT /v1/channels/{id}/agent-source", s.saveAgentSource)
	mux.HandleFunc("POST /v1/channels/{id}/agent-source/credential", s.rotateAgentCredential)
	mux.HandleFunc("POST /v1/channels/{id}/agent-source/revoke", s.revokeAgentCredential)
	mux.HandleFunc("POST /v1/channels/{id}/agent-reports", s.ingestAgentReports)
	mux.HandleFunc("GET /v1/channels/{id}/agent-reports", s.getAgentReports)
	mux.HandleFunc("GET /v1/channels/{id}/agent-reports/{event}", s.getAgentReport)
}

// Only this exact POST route has machine authentication. It grants no session,
// administrative role, configuration access, playback or production operation.
func agentIngestRoute(r *http.Request) bool {
	parts := strings.Split(r.URL.Path, "/")
	return r.Method == http.MethodPost && len(parts) == 5 && parts[0] == "" && parts[1] == "v1" && parts[2] == "channels" && parts[3] != "" && parts[4] == "agent-reports"
}

func (s *Server) agentFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrAgentCredential):
		apiError(w, http.StatusUnauthorized, "agent_credential_required", "Use the active ingestion credential for this private station.")
	case errors.Is(err, store.ErrAgentSourceChanged):
		apiError(w, http.StatusConflict, "agent_source_changed", "Reload this source configuration before saving or rotating its credential.")
	case errors.Is(err, store.ErrAgentRequestChanged):
		apiError(w, http.StatusConflict, "agent_request_changed", "Retry the exact submitted bytes or use a new request ID.")
	case errors.Is(err, store.ErrAgentEventChanged):
		apiError(w, http.StatusConflict, "agent_event_changed", "An event ID already pins another immutable report.")
	case errors.Is(err, store.ErrAgentPrivate):
		apiError(w, http.StatusConflict, "agent_station_private", "Agent-session evidence stays on its original private station and configured project.")
	case errors.Is(err, store.ErrAgentInvalid):
		apiError(w, http.StatusBadRequest, "invalid_agent_batch", err.Error())
	case errors.Is(err, store.ErrAgentStationHasWork):
		apiError(w, http.StatusConflict, "agent_station_has_work", "Create an empty private original-only station for this pilot; existing creator drafts and publications are preserved.")
	default:
		s.fail(w, err)
	}
}

func (s *Server) getAgentSource(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	value, err := s.Store.AgentSource(r.Context(), r.PathValue("id"), actor, localAdmin(r))
	if err != nil {
		s.agentFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) saveAgentSource(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.creatorActor(w, r)
	if !ok || !s.requirePlan(w, r, plans.CreateSources) {
		return
	}
	var request domain.AgentSourceRequest
	if !decode(w, r, &request) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	value, channel, err := s.Store.SaveAgentSource(r.Context(), r.PathValue("id"), actor, localAdmin(r), s.Auth != nil, request, s.now())
	if err != nil {
		s.agentFailure(w, err)
		return
	}
	producer, err := s.channelProducer(r.Context(), channel.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	producer.SetChannel(channel)
	writeJSON(w, http.StatusOK, map[string]any{"source": value, "station": s.stationResponse(channel, r)})
}

func (s *Server) rotateAgentCredential(w http.ResponseWriter, r *http.Request) {
	s.agentCredentialChange(w, r, false)
}
func (s *Server) revokeAgentCredential(w http.ResponseWriter, r *http.Request) {
	s.agentCredentialChange(w, r, true)
}

func (s *Server) agentCredentialChange(w http.ResponseWriter, r *http.Request, revoke bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	var request struct {
		Revision int `json:"revision"`
	}
	if !decode(w, r, &request) {
		return
	}
	value, token, err := s.Store.RotateAgentCredential(r.Context(), r.PathValue("id"), actor, localAdmin(r), request.Revision, revoke, s.now())
	if err != nil {
		s.agentFailure(w, err)
		return
	}
	result := map[string]any{"source": value}
	if !revoke {
		result["token"] = token
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) ingestAgentReports(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	parts := strings.Split(r.Header.Get("Authorization"), " ")
	if len(parts) != 2 || parts[0] != "Bearer" || parts[1] == "" {
		s.agentFailure(w, store.ErrAgentCredential)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, domain.AgentBodyLimit))
	if err != nil {
		apiError(w, http.StatusRequestEntityTooLarge, "agent_batch_too_large", "Keep an agent batch within 256 KiB.")
		return
	}
	var batch domain.AgentBatch
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&batch); err != nil || decoder.Decode(new(any)) != io.EOF {
		apiError(w, http.StatusBadRequest, "invalid_agent_batch", "Send one normalized JSON batch with known fields.")
		return
	}
	// bool defaults are intentionally unavailable at this ingestion boundary.
	var fields struct {
		Reports []map[string]json.RawMessage `json:"reports"`
	}
	if err = json.Unmarshal(body, &fields); err != nil {
		apiError(w, http.StatusBadRequest, "invalid_agent_batch", "Send normalized report fields.")
		return
	}
	for _, report := range fields.Reports {
		var material bool
		if raw, exists := report["material"]; !exists || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &material) != nil {
			apiError(w, http.StatusBadRequest, "invalid_agent_batch", "Declare material explicitly for each reviewed report.")
			return
		}
	}
	receipt, err := s.Store.IngestAgentBatch(r.Context(), r.PathValue("id"), parts[1], batch, domain.SHA256(body), s.now())
	if err != nil {
		s.agentFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) getAgentReports(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	values, err := s.Store.AgentReports(r.Context(), r.PathValue("id"), actor, localAdmin(r))
	if err != nil {
		s.agentFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, values)
}

func (s *Server) getAgentReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	value, err := s.Store.AgentReport(r.Context(), r.PathValue("id"), r.PathValue("event"), actor, localAdmin(r))
	if err != nil {
		s.agentFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}
