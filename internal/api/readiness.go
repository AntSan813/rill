package api

import "net/http"

// MarkReady is called only after startup has constructed all request services.
// A standby is ready to serve even though another process holds leadership.
func (s *Server) MarkReady() { s.ready.Store(true) }

func (s *Server) BeginDrain() { s.draining.Store(true) }

func (s *Server) readiness(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// The exact JSON body lets the promoter tell this contract apart from a
	// pre-lease release, whose SPA fallback answers this path with HTML.
	// No provider, database, slot, identity or configuration information.
	if s.ready.Load() && !s.draining.Load() {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
		return
	}
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
}
