package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerReportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/reports", s.submitListenerReport)
	mux.HandleFunc("GET /v1/admin/reports", s.listenerReports)
	mux.HandleFunc("PATCH /v1/admin/reports/{report}", s.triageListenerReport)
	mux.HandleFunc("PUT /v1/listeners/{id}/ratings/{publication}", s.putSegmentRating)
}

func (s *Server) reportError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, store.ErrReportInvalid):
		apiError(w, 400, "invalid_report", "Supply a supported report kind, category, bounded description and structured context.")
	case errors.Is(err, store.ErrReportRequestChanged):
		apiError(w, 409, "report_request_changed", "This request ID already identifies a different report.")
	case errors.Is(err, store.ErrReportChanged):
		apiError(w, 409, "report_changed", "Read the report's current revision before changing it.")
	case err != nil:
		s.fail(w, err)
	default:
		return false
	}
	return true
}

func (s *Server) submitListenerReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		apiError(w, http.StatusUnauthorized, "report_identity_required", "Sign in to report a problem or idea.")
		return
	}
	var input domain.ListenerReportInput
	if !decode(w, r, &input) {
		return
	}
	if !s.takeReport(principal.AccountID) {
		w.Header().Set("Retry-After", "3600")
		apiError(w, http.StatusTooManyRequests, "rate_limited", "Too many reports. Try again later.")
		return
	}
	value, created, err := s.Store.SubmitListenerReport(r.Context(), principal.AccountID, principal.ListenerID, localAdmin(r), input, s.now())
	if s.reportError(w, err) {
		return
	}
	if created {
		s.Auth.NotifyReport(r.Context(), value.ID, value.Kind, value.Category, value.StationID)
	}
	writeJSON(w, http.StatusOK, value.Receipt())
}

func (s *Server) takeReport(account string) bool {
	return s.telemetryLimits.Take(s.now(), "reports:"+account, time.Hour, insights.TelemetryLimitKeysMax, domain.ReportsPerHour, 1) != 0
}

func (s *Server) listenerReports(w http.ResponseWriter, r *http.Request) {
	if !feedbackAdmin(w, r) {
		return
	}
	q := r.URL.Query()
	limit := 0
	if q.Get("limit") != "" {
		var err error
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 || limit > domain.ReportsPageMax {
			s.reportError(w, store.ErrReportInvalid)
			return
		}
	}
	value, err := s.Store.ListenerReports(r.Context(), store.ReportFilter{Status: q.Get("status"), Kind: q.Get("kind"), Station: q.Get("station"), Cursor: q.Get("cursor"), Limit: limit})
	if !s.reportError(w, err) {
		writeJSON(w, http.StatusOK, value)
	}
}

func (s *Server) listenerReport(w http.ResponseWriter, r *http.Request) {
	value, err := s.Store.ListenerReport(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		// This path predates listener reports and also serves acquired source
		// reports. Preserve that exact detail contract for existing callers.
		s.reportDetail(w, r)
		return
	}
	if !feedbackAdmin(w, r) {
		return
	}
	if s.reportError(w, err) {
		return
	}
	revisions, err := s.Store.ListenerReportRevisions(r.Context(), value.ID)
	if s.reportError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": value, "revisions": revisions})
}

func (s *Server) triageListenerReport(w http.ResponseWriter, r *http.Request) {
	if !feedbackAdmin(w, r) {
		return
	}
	var body struct {
		Status   string `json:"status"`
		Revision int    `json:"revision"`
		Note     string `json:"note,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	actor := "local-admin"
	if principal, ok := auth.FromContext(r.Context()); ok {
		actor = principal.AccountID
	}
	value, err := s.Store.TriageListenerReport(r.Context(), r.PathValue("report"), body.Revision, body.Status, actor, body.Note, s.now())
	if !s.reportError(w, err) {
		writeJSON(w, http.StatusOK, value)
	}
}

func (s *Server) putSegmentRating(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !matchingListener(w, r) {
		return
	}
	var body domain.SegmentRatingInput
	if !decode(w, r, &body) {
		return
	}
	account := ""
	if principal, ok := auth.FromContext(r.Context()); ok {
		account = principal.AccountID
	}
	budgetAccount := account
	if budgetAccount == "" {
		budgetAccount = "local:" + r.PathValue("id")
	}
	value, reports, err := s.Store.SaveSegmentRating(r.Context(), r.PathValue("id"), account, localAdmin(r), r.PathValue("publication"), body, s.now(), func() bool { return s.takeReport(budgetAccount) })
	switch {
	case errors.Is(err, store.ErrRatingsDisabled):
		apiError(w, http.StatusConflict, "feature_disabled", "Segment ratings are currently disabled.")
	case errors.Is(err, store.ErrRatingInvalid):
		apiError(w, http.StatusBadRequest, "invalid_rating", "Choose a supported rating, matching reasons and bounded note and position.")
	case err != nil:
		s.fail(w, err)
	default:
		for _, report := range reports {
			s.Auth.NotifyReport(r.Context(), report.ID, report.Kind, report.Category, report.StationID)
		}
		writeJSON(w, http.StatusOK, struct {
			domain.SegmentRating
			ReportCreated bool `json:"report_created"`
		}{value, len(reports) != 0})
	}
}
