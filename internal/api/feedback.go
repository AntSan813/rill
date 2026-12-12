package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/analytics"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func (s *Server) registerFeedbackRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/channels/{id}/feedback", s.submitFeedback)
	mux.HandleFunc("GET /v1/channels/{id}/owner-insights", s.ownerInsights)
	mux.HandleFunc("GET /v1/admin/insights", s.systemInsights)
	mux.HandleFunc("GET /v1/admin/feedback", s.feedbackReports)
	mux.HandleFunc("GET /v1/admin/feedback/{report}", s.feedbackReport)
	mux.HandleFunc("PATCH /v1/admin/feedback/{report}", s.triageFeedback)
}

func (s *Server) submitFeedback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	if actor == "" {
		apiError(w, 401, "feedback_identity_required", "Sign in or use an explicit local listener identity to report a problem.")
		return
	}
	submitter := "local:" + actor
	if principal, ok := auth.FromContext(r.Context()); ok {
		submitter = "account:" + principal.AccountID
	}
	var body domain.FeedbackInput
	if !decode(w, r, &body) {
		return
	}
	body, err := domain.NormalizeFeedback(body)
	if err != nil {
		apiError(w, 400, "invalid_feedback", err.Error())
		return
	}
	value, err := s.Store.SubmitFeedback(r.Context(), r.PathValue("id"), submitter, actor, localAdmin(r), body, s.now())
	if errors.Is(err, store.ErrFeedbackRequestChanged) {
		apiError(w, 409, "feedback_request_changed", "This report request ID was already used for a different segment or description.")
		return
	}
	if errors.Is(err, store.ErrFeedbackInvalid) {
		apiError(w, 400, "invalid_feedback", "Supply an exact segment, a stable request ID and a supported category.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, value)
}

func feedbackAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !localAdmin(r) {
		apiError(w, 403, "admin_required", "Only an administrator can read or triage problem reports.")
		return false
	}
	w.Header().Set("Cache-Control", "private, no-store")
	return true
}

func (s *Server) feedbackReports(w http.ResponseWriter, r *http.Request) {
	if !feedbackAdmin(w, r) {
		return
	}
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "open"
	}
	value, err := s.Store.FeedbackReports(r.Context(), status)
	if errors.Is(err, store.ErrFeedbackInvalid) {
		apiError(w, 400, "invalid_feedback_status", "Choose open, resolved or all reports.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, value)
}

// Context is observed now, not reconstructed incident-time state. Only typed
// codes/counts/times and usage aggregates are included; provider/source error
// text and private publication content never become feedback analytics.
type feedbackCurrentProduction struct {
	ControlsEnabled  bool      `json:"controls_enabled"`
	State            string    `json:"state"`
	Block            string    `json:"block,omitempty"`
	Stopped          *bool     `json:"stopped,omitempty"`
	Producing        bool      `json:"producing"`
	FailureCode      string    `json:"failure_code,omitempty"`
	RetryAt          time.Time `json:"retry_at,omitzero"`
	InFlightJobs     int       `json:"in_flight_jobs"`
	InFlightAttempts int       `json:"in_flight_attempts"`
	ConcurrencyScope string    `json:"concurrency_scope"`
}

type feedbackCurrentContext struct {
	ObservedAt             time.Time                 `json:"observed_at"`
	UsageFrom              time.Time                 `json:"usage_from"`
	UsageTo                time.Time                 `json:"usage_to"`
	UsageScope             string                    `json:"usage_scope"`
	StationUsage           usage.Summary             `json:"station_usage"`
	SegmentUsage           usage.Summary             `json:"segment_usage"`
	UsageRecordingFailures int64                     `json:"usage_recording_failures"`
	Production             feedbackCurrentProduction `json:"production"`
}

func (s *Server) feedbackReport(w http.ResponseWriter, r *http.Request) {
	if !feedbackAdmin(w, r) {
		return
	}
	report, err := s.Store.FeedbackReport(r.Context(), r.PathValue("report"))
	if err != nil {
		s.fail(w, err)
		return
	}
	now := s.now()
	from, to := domain.OwnerWindow(now)
	events, err := s.Store.UsageEvents(r.Context(), from, report.StationID)
	if err != nil {
		s.fail(w, err)
		return
	}
	stationEvents, segmentEvents := []usage.Event{}, []usage.Event{}
	for _, event := range events {
		if event.At.After(to) {
			continue
		}
		stationEvents = append(stationEvents, event)
		if event.ResourceID == report.SegmentID {
			segmentEvents = append(segmentEvents, event)
		}
	}
	production := feedbackCurrentProduction{State: "local_uncontrolled", ConcurrencyScope: "single_service_process"}
	if s.Production != nil {
		production.ControlsEnabled = true
		state, err := s.productionAdmissionState(r.Context(), report.StationID)
		if blocked, ok := usage.Blocked(err); ok {
			production.State, production.Block = "blocked", blocked.Code
		} else if err != nil {
			s.fail(w, err)
			return
		} else {
			production.State = "ready"
		}
		production.Stopped = &state.Policy.Stopped
		if !s.hasGeneratedProviders() {
			production.State, production.Block = "non_generated", ""
		}
		running := s.Production.Running()
		production.InFlightJobs, production.InFlightAttempts = running.Jobs, running.Attempts
	}
	current := feedbackCurrentContext{ObservedAt: now, UsageFrom: from, UsageTo: to, UsageScope: "recent_station_and_exact_segment_attempts", StationUsage: usage.Summarize(stationEvents), SegmentUsage: usage.Summarize(segmentEvents), UsageRecordingFailures: s.Store.UsageFailures(), Production: production}
	writeJSON(w, 200, map[string]any{"report": report, "context": current})
}

func (s *Server) triageFeedback(w http.ResponseWriter, r *http.Request) {
	if !feedbackAdmin(w, r) {
		return
	}
	var body struct {
		Revision int    `json:"revision"`
		Status   string `json:"status"`
	}
	if !decode(w, r, &body) {
		return
	}
	value, err := s.Store.TriageFeedback(r.Context(), r.PathValue("report"), body.Revision, body.Status, s.now())
	if errors.Is(err, store.ErrFeedbackChanged) {
		apiError(w, 409, "feedback_changed", "This report was triaged elsewhere. Read its current revision before changing it.")
		return
	}
	if errors.Is(err, store.ErrFeedbackInvalid) {
		apiError(w, 400, "invalid_feedback_status", "Supply a positive revision and status open or resolved.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, value)
}

func (s *Server) ownerInsights(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	days, ok := analyticsDays(w, r)
	if !ok {
		return
	}
	value, err := s.Store.OwnerAnalytics(r.Context(), r.PathValue("id"), actor, localAdmin(r), days, s.now())
	if errors.Is(err, store.ErrOwnerRequired) {
		apiError(w, 403, "owner_required", "Only this station's owner or an administrator can read its audience totals.")
		return
	}
	if err != nil {
		if errors.Is(err, analytics.ErrPeriod) {
			apiError(w, 400, "invalid_period", "Choose 7, 30 or 90 days.")
			return
		}
		s.fail(w, err)
		return
	}
	if !s.requirePlan(w, r, plans.OwnerAnalytics) {
		return
	}
	writeJSON(w, 200, value)
}
