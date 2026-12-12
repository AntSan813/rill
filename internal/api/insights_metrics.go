package api

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/insights"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerInsightMetricRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/admin/insights/catalog", s.insightCatalog)
	mux.HandleFunc("GET /v1/admin/insights/metrics", s.insightMetrics)
	mux.HandleFunc("GET /v1/admin/insights/metrics/{metric}/breakdown", s.insightBreakdown)
	mux.HandleFunc("GET /v1/admin/insights/metrics/{metric}/records", s.insightRecords)
}

func insightAdmin(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "private, no-store")
	return feedbackAdmin(w, r)
}

// Reject unknown, duplicated and malformed parameters, just as request bodies
// reject unknown fields. Identity is resolved by authentication, never a query.
func insightParams(w http.ResponseWriter, r *http.Request, allowed ...string) bool {
	// ParseQuery reports invalid escapes that URL.Query intentionally discards.
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		apiError(w, 400, "invalid_insight_query", "Supply a valid query string.")
		return false
	}
	names := map[string]bool{}
	for _, name := range allowed {
		names[name] = true
	}
	for name, values := range query {
		if !names[name] || len(values) != 1 {
			apiError(w, 400, "invalid_insight_query", "Unknown or repeated query parameter.")
			return false
		}
	}
	return true
}

func (s *Server) insightWindow(w http.ResponseWriter, r *http.Request) (insights.Query, bool) {
	values := r.URL.Query()
	from, errFrom := time.Parse(time.RFC3339, values.Get("from"))
	to, errTo := time.Parse(time.RFC3339, values.Get("to"))
	cohort := values.Get("cohort")
	if cohort == "" {
		cohort = "real"
	}
	q := insights.Query{From: from.UTC(), To: to.UTC(), Actor: requestActor(r), Station: values.Get("station"), Cohort: cohort}
	if errFrom != nil || errTo != nil || !q.Valid() {
		apiError(w, 400, "invalid_insight_window", "Supply from and to RFC 3339 instants in an increasing window of at most 400 days, and cohort real, all or guests.")
		return insights.Query{}, false
	}
	return q, true
}

func (s *Server) insightCatalog(w http.ResponseWriter, r *http.Request) {
	if !insightAdmin(w, r) || !insightParams(w, r) {
		return
	}
	writeJSON(w, 200, insights.Catalog())
}

func (s *Server) insightMetrics(w http.ResponseWriter, r *http.Request) {
	if !insightAdmin(w, r) || !insightParams(w, r, "ids", "from", "to", "compare", "station", "cohort") {
		return
	}
	q, ok := s.insightWindow(w, r)
	if !ok {
		return
	}
	ids := []string{}
	if raw, exists := r.URL.Query()["ids"]; exists {
		seen := map[string]bool{}
		for _, id := range strings.Split(raw[0], ",") {
			if _, valid := insights.Lookup(id); !valid || seen[id] {
				apiError(w, 400, "invalid_insight_metric", "Supply known, distinct metric IDs.")
				return
			}
			seen[id] = true
			ids = append(ids, id)
		}
	} else {
		for _, m := range insights.Catalog() {
			ids = append(ids, m.ID)
		}
	}
	compare := r.URL.Query().Get("compare")
	if compare == "" {
		compare = "previous"
	}
	if compare != "previous" && compare != "none" {
		apiError(w, 400, "invalid_insight_compare", "Choose previous or none.")
		return
	}
	value, err := s.Store.InsightMetrics(r.Context(), ids, q, compare == "previous", s.now())
	if err != nil {
		s.insightError(w, err)
		return
	}
	writeJSON(w, 200, value)
}

func (s *Server) insightMetric(w http.ResponseWriter, r *http.Request) (insights.Metric, bool) {
	m, ok := insights.Lookup(r.PathValue("metric"))
	if !ok {
		apiError(w, 400, "invalid_insight_metric", "Choose a known metric ID.")
		return insights.Metric{}, false
	}
	return m, true
}

func (s *Server) insightBreakdown(w http.ResponseWriter, r *http.Request) {
	if !insightAdmin(w, r) || !insightParams(w, r, "by", "from", "to", "station", "cohort") {
		return
	}
	m, ok := s.insightMetric(w, r)
	if !ok {
		return
	}
	by := r.URL.Query().Get("by")
	if !m.Allows(by) {
		apiError(w, 400, "invalid_insight_breakdown", "Choose one of this metric's allowed breakdowns.")
		return
	}
	q, ok := s.insightWindow(w, r)
	if !ok {
		return
	}
	value, err := s.Store.InsightBreakdown(r.Context(), m.ID, by, q)
	if err != nil {
		s.insightError(w, err)
		return
	}
	writeJSON(w, 200, value)
}

func (s *Server) insightRecords(w http.ResponseWriter, r *http.Request) {
	if !insightAdmin(w, r) || !insightParams(w, r, "from", "to", "station", "cohort", "by", "key", "cursor", "limit") {
		return
	}
	m, ok := s.insightMetric(w, r)
	if !ok {
		return
	}
	q, ok := s.insightWindow(w, r)
	if !ok {
		return
	}
	params := r.URL.Query()
	by, key := params.Get("by"), params.Get("key")
	if by == "" && params.Has("key") || by != "" && (!m.Allows(by) || !params.Has("key")) {
		apiError(w, 400, "invalid_insight_breakdown", "Supply an allowed breakdown and its key together.")
		return
	}
	limit := insights.InsightRecordsPageMax
	if raw, exists := params["limit"]; exists {
		var err error
		limit, err = strconv.Atoi(raw[0])
		if err != nil || limit < 1 || limit > insights.InsightRecordsPageMax {
			apiError(w, 400, "invalid_insight_limit", "Choose a positive page size no greater than 100.")
			return
		}
	}
	value, err := s.Store.InsightRecords(r.Context(), m.ID, q, by, key, params.Get("cursor"), limit)
	if err != nil {
		s.insightError(w, err)
		return
	}
	writeJSON(w, 200, value)
}

func (s *Server) insightError(w http.ResponseWriter, err error) {
	if errors.Is(err, insights.ErrQuery) {
		apiError(w, 400, "invalid_insight_query", "Invalid metric, range, filter or cursor.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		apiError(w, 404, "not_found", "This station is unavailable.")
		return
	}
	s.fail(w, err)
}
