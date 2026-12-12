package api

import (
	"net/http"
	"strings"

	"github.com/AntSan813/rill/internal/auth"
)

// Socket administrators have no personal account/session or listener state.
// All other routes use the API's existing administrator and resource checks.
func (s *Server) operatorAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth.IsOperator(r.Context()) && (strings.HasPrefix(r.URL.Path, "/v1/auth/") || strings.HasPrefix(r.URL.Path, "/v1/me/") || strings.HasPrefix(r.URL.Path, "/v1/listeners/")) {
			apiError(w, http.StatusForbidden, "operator_personal_route_denied", "This operation requires a signed-in person's account or listening session.")
			return
		}
		next.ServeHTTP(w, r)
	})
}
