package api

import (
	"net/http"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/store"
)

type sourceCaptureStatsResponse struct {
	From    time.Time                  `json:"from"`
	To      time.Time                  `json:"to"`
	Sources []store.SourceCaptureStats `json:"sources"`
}

// Keep one actor's response, rather than an unbounded cache of account keys.
// Authorization is always checked before reading it; browser caching stays off.
type sourceCaptureStatsCache struct {
	mu    sync.Mutex
	actor string
	until time.Time
	value *sourceCaptureStatsResponse
}

func (s *Server) sourceCaptureStats(w http.ResponseWriter, r *http.Request) {
	if !fullerEvidenceAdmin(w, r) {
		return
	}
	to := s.now()
	actor := requestActor(r)
	cache := &s.captureStats
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.value != nil && cache.actor == actor && !to.Before(cache.value.To) && to.Before(cache.until) {
		writeJSON(w, http.StatusOK, cache.value)
		return
	}
	from := to.Add(-7 * 24 * time.Hour)
	values, err := s.Store.SourceCaptureStats(r.Context(), actor, from, to)
	if err != nil {
		s.fail(w, err)
		return
	}
	cache.actor, cache.until = actor, to.Add(30*time.Second)
	cache.value = &sourceCaptureStatsResponse{From: from, To: to, Sources: values}
	writeJSON(w, http.StatusOK, cache.value)
}
