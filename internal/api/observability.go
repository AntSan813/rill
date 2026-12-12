package api

import (
	"crypto/rand"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/auth"
)

// requestObservation records metadata only. URLs, query strings, bodies,
// account identities and caller-supplied request IDs are never log fields.
type requestObservation struct {
	http.ResponseWriter
	id     string
	code   string
	cause  string
	status int
	bytes  int64
}

func (w *requestObservation) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *requestObservation) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	if status >= 200 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *requestObservation) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(data)
	w.bytes += int64(n)
	return n, err
}

func (w *requestObservation) diagnosticReference() string  { return w.id }
func (w *requestObservation) diagnosticCode(code string)   { w.code = code }
func (w *requestObservation) diagnosticCause(cause string) { w.cause = cause }

func requestLogLevel(method string, status int) slog.Level {
	if status >= 500 {
		return slog.LevelError
	}
	if status >= 400 {
		return slog.LevelWarn
	}
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

func diagnosticMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return "OTHER"
	}
}

func (s *Server) observeRequests(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observation := &requestObservation{ResponseWriter: w, id: rand.Text()}
		w.Header().Set("X-Request-ID", observation.id)
		// Match the registered pattern before authentication can clone r. A
		// missing route stays "unmatched" rather than exposing the raw path.
		var route string
		if diagnosticMethod(r.Method) != "OTHER" {
			_, route = mux.Handler(r)
		}
		if route == "" {
			route = "unmatched"
		}
		started := time.Now()
		next.ServeHTTP(observation, r)
		status := observation.status
		if status == 0 {
			status = http.StatusOK
		}
		// Successful health checks, polling and media reads stay at DEBUG.
		// The normal INFO level retains mutations and failures without logging
		// every poll or turning playback into high-volume access telemetry.
		peer, operator := auth.OperatorPeerFromContext(r.Context())
		if s.Logger != nil && (operator || strings.HasPrefix(r.URL.Path, "/v1/") || status >= 400) {
			attrs := []any{"event", "http_request", "request_id", observation.id, "method", diagnosticMethod(r.Method), "route", route, "status", status, "duration_ms", time.Since(started).Milliseconds(), "response_bytes", observation.bytes}
			if observation.code != "" {
				attrs = append(attrs, "error_code", observation.code)
			}
			if observation.cause != "" {
				attrs = append(attrs, "cause", observation.cause)
			}
			level := requestLogLevel(r.Method, status)
			if operator {
				attrs = append(attrs, "actor_id", auth.OperatorID, "role", "operator", "peer_uid", peer.UID, "peer_gid", peer.GID, "peer_pid", peer.PID)
				level = max(level, slog.LevelInfo)
			}
			s.Logger.Log(r.Context(), level, "Request completed", attrs...)
		}
	})
}
