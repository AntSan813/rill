package api

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/workflows"
)

type workflowHealthResponse struct {
	workflows.Status
	Operations                store.WorkflowCounts `json:"operations"`
	OldestPendingAgeSeconds   *float64             `json:"oldest_pending_age_seconds"`
	OldestRunningAgeSeconds   *float64             `json:"oldest_running_age_seconds"`
	OldestWaitingAgeSeconds   *float64             `json:"oldest_waiting_age_seconds"`
	ProductionDeadlineSeconds float64              `json:"production_deadline_seconds"`
}

func (s *Server) workflowHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !localWorkflowHealthRequest(r) {
		apiError(w, http.StatusForbidden, "local_only", "Workflow health is available only to local operators.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	health, err := s.Store.WorkflowHealth(ctx)
	if err != nil {
		apiError(w, http.StatusServiceUnavailable, "workflow_health_unavailable", "Workflow health is temporarily unavailable.")
		return
	}
	now := s.now()
	response := workflowHealthResponse{
		Operations: health.Operations, ProductionDeadlineSeconds: s.workflowProductionDeadline().Seconds(),
		OldestPendingAgeSeconds: workflowAgeSeconds(now, health.OldestPending),
		OldestRunningAgeSeconds: workflowAgeSeconds(now, health.OldestRunning),
		OldestWaitingAgeSeconds: workflowAgeSeconds(now, health.OldestWaiting),
	}
	if s.Workflows != nil {
		response.Status = s.Workflows.Status()
	}
	writeJSON(w, http.StatusOK, response)
}

func workflowAgeSeconds(now time.Time, oldest *time.Time) *float64 {
	if oldest == nil {
		return nil
	}
	age := max(0, now.Sub(*oldest).Seconds())
	return &age
}

func localWorkflowHealthRequest(r *http.Request) bool {
	// Nginx itself connects over loopback. Refuse forwarded requests even when
	// their socket peer is local, so the public reverse proxy cannot expose this.
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Real-IP", "X-Forwarded-Host", "X-Forwarded-Proto"} {
		if len(r.Header.Values(name)) != 0 {
			return false
		}
	}
	if auth.IsOperator(r.Context()) {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	peer := net.ParseIP(host)
	return err == nil && peer != nil && peer.IsLoopback()
}
