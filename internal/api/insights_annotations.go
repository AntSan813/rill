package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/insights"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerInsightAnnotationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/admin/insights/annotations", s.createInsightAnnotation)
	mux.HandleFunc("GET /v1/admin/insights/annotations", s.insightAnnotations)
}

func (s *Server) createInsightAnnotation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !feedbackAdmin(w, r) {
		return
	}
	if r.URL.RawQuery != "" {
		apiError(w, 400, "invalid_annotation", "Annotation creation accepts a JSON body without query parameters.")
		return
	}
	var body store.InsightAnnotationInput
	if !decode(w, r, &body) {
		return
	}
	actor := accountActor(r)
	if auth.IsOperator(r.Context()) {
		actor = auth.OperatorID
	} else if actor == "" {
		actor = "local-admin"
	}
	value, err := s.Store.CreateInsightAnnotation(r.Context(), body, actor, s.now())
	if errors.Is(err, store.ErrInsightAnnotation) {
		apiError(w, 400, "invalid_annotation", "Use kind deploy or note, a nonempty label of at most 120 characters, a reference of at most 200 characters, and an optional RFC 3339 instant.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, value)
}

func (s *Server) insightAnnotations(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !feedbackAdmin(w, r) {
		return
	}
	if !insightParams(w, r, "from", "to") {
		return
	}
	query := r.URL.Query()
	from, fromErr := time.Parse(time.RFC3339Nano, query.Get("from"))
	to, toErr := time.Parse(time.RFC3339Nano, query.Get("to"))
	if fromErr != nil || toErr != nil || !to.After(from) || to.Sub(from) > time.Duration(insights.InsightWindowMaxDays)*24*time.Hour {
		apiError(w, 400, "invalid_window", "Use an increasing RFC 3339 window no longer than 400 days.")
		return
	}
	value, err := s.Store.InsightAnnotations(r.Context(), requestActor(r), from, to)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"annotations": value})
}
