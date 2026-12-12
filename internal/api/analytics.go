package api

import (
	"net/http"
	"strconv"
)

func analyticsDays(w http.ResponseWriter, r *http.Request) (int, bool) {
	days := 30
	if input := r.URL.Query().Get("days"); input != "" {
		var err error
		days, err = strconv.Atoi(input)
		if err != nil || days != 7 && days != 30 && days != 90 {
			apiError(w, 400, "invalid_period", "Choose 7, 30 or 90 days.")
			return 0, false
		}
	}
	return days, true
}

func (s *Server) systemInsights(w http.ResponseWriter, r *http.Request) {
	if !feedbackAdmin(w, r) {
		return
	}
	days, ok := analyticsDays(w, r)
	if !ok {
		return
	}
	value, err := s.Store.SystemAnalytics(r.Context(), days, s.now())
	if err != nil {
		s.fail(w, err)
		return
	}
	// These values are current process observations, not a reconstruction of
	// the incident-time state or historical job concurrency.
	if s.Production != nil {
		value.Operational.ControlsEnabled = true
		running := s.Production.Running()
		value.Operational.InFlightJobs, value.Operational.InFlightAttempts = running.Jobs, running.Attempts
		policy, err := s.Store.ProductionPolicy(r.Context())
		if err != nil {
			s.fail(w, err)
			return
		}
		value.Operational.ProductionStopped = &policy.Stopped
	}
	writeJSON(w, 200, value)
}
