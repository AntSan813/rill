package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
)

type sessionResponse struct {
	Mode              string          `json:"mode"`
	Authenticated     bool            `json:"authenticated"`
	Principal         *auth.Principal `json:"principal,omitempty"`
	ExpiresAt         *time.Time      `json:"expires_at,omitempty"`
	RecoveryAvailable bool            `json:"recovery_available"`
	Access            *plans.Access   `json:"access,omitempty"`
}

func invitedSession(session auth.Session) sessionResponse {
	return sessionResponse{Mode: "invited", Authenticated: true, Principal: &session.Principal, ExpiresAt: &session.ExpiresAt}
}

func (s *Server) writeInvitedSession(w http.ResponseWriter, r *http.Request, session auth.Session) {
	access, err := s.Store.AccountAccess(r.Context(), session.Principal.AccountID, s.now())
	if err != nil {
		s.accountError(w, err)
		return
	}
	response := invitedSession(session)
	response.RecoveryAvailable = s.Auth.Delivery != nil
	response.Access = &access
	writeJSON(w, 200, response)
}

func (s *Server) authSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Auth == nil {
		writeJSON(w, 200, sessionResponse{Mode: "local"})
		return
	}
	session, err := s.Auth.Resolve(r)
	if errors.Is(err, auth.ErrUnauthorized) {
		writeJSON(w, 200, sessionResponse{Mode: "invited", RecoveryAvailable: s.Auth.Delivery != nil})
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeInvitedSession(w, r, session)
}

func (s *Server) exchangeLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Auth == nil {
		apiError(w, 404, "not_found", "Invited-account sign-in is unavailable in local mode.")
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !s.accountAttempt(w, r, "code", body.Code) {
		return
	}
	session, cookie, err := s.Auth.Exchange(r.Context(), body.Code)
	if errors.Is(err, auth.ErrUnauthorized) {
		apiError(w, 401, "invalid_login_code", "This sign-in code is invalid, expired or already used.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	// Replacing this browser's session does not revoke another device. Device
	// takeover and session limits are an explicit, still-open product policy.
	if err := s.Auth.Logout(r); err != nil {
		s.fail(w, err)
		return
	}
	http.SetCookie(w, cookie)
	s.writeInvitedSession(w, r, session)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Auth == nil {
		writeJSON(w, 200, sessionResponse{Mode: "local"})
		return
	}
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	if err := s.Auth.Logout(r); err != nil {
		s.fail(w, err)
		return
	}
	http.SetCookie(w, auth.ExpiredCookie())
	writeJSON(w, 200, sessionResponse{Mode: "invited", RecoveryAvailable: s.Auth.Delivery != nil})
}

func (s *Server) revokeAccount(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	principal, _ := auth.FromContext(r.Context())
	account, err := s.Store.Account(r.Context(), r.PathValue("id"))
	if err == nil {
		_, err = s.Store.MutateAccount(r.Context(), principal.AccountID, account.AccountID, "suspend", account.Revision, s.now())
	}
	if err != nil {
		if errors.Is(err, auth.ErrAccountNotFound) {
			apiError(w, 404, "not_found", "This account does not exist.")
		} else {
			s.accountError(w, err)
		}
		return
	}
	writeJSON(w, 200, map[string]string{"status": "revoked"})
}

func adminRoute(r *http.Request) bool {
	path := r.URL.Path
	return strings.HasPrefix(path, "/v1/admin/") || path == "/v1/usage" || path == "/v1/settings/pricing" || path == "/v1/sources/import" || path == "/v1/sources/refresh" || r.Method == http.MethodPatch && strings.HasPrefix(path, "/v1/stories/") && strings.HasSuffix(path, "/editorial")
}

// invitedAccess guards every API route, including HEAD/range/cache reads. Local
// headers and media query IDs never participate in this authentication path.
func (s *Server) invitedAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			w.Header().Set("Cache-Control", "private, no-store")
		}
		if auth.IsOperator(r.Context()) {
			next.ServeHTTP(w, r)
			return
		}
		if queryCredential(r) && strings.HasPrefix(r.URL.Path, "/v1/") {
			apiError(w, http.StatusBadRequest, "query_credential_rejected", "Send credentials only in the Authorization header.")
			return
		}
		if agentIngestRoute(r) {
			// The pilot handler retains its independent station-restricted
			// credential and immutable ingestion receipt. Creator tokens do
			// not gain ingestion rights from this exception.
			next.ServeHTTP(w, r)
			return
		}
		if len(r.Header.Values("Authorization")) != 0 {
			w.Header().Set("Cache-Control", "private, no-store")
			var ok bool
			r, ok = s.creatorBearerAccess(w, r)
			if ok {
				next.ServeHTTP(w, r)
			}
			return
		}
		if s.Auth == nil {
			next.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.Auth.ValidOrigin(r) {
			apiError(w, 403, "origin_not_allowed", "Send this request from the app's configured HTTPS origin.")
			return
		}
		if publicAccountRoute(r.URL.Path) || publicListeningRoute(r) {
			next.ServeHTTP(w, r)
			return
		}
		session, err := s.Auth.Resolve(r)
		if errors.Is(err, auth.ErrUnauthorized) {
			apiError(w, 401, "authentication_required", "Sign in with an invited account.")
			return
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		r = r.WithContext(auth.WithPrincipal(r.Context(), session.Principal))
		if adminRoute(r) && !session.Principal.IsAdmin() {
			apiError(w, 403, "admin_required", "Only an administrator can use this operation.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// recheckAccess fences the response to a long render/production operation. It
// does not discard shared completed work; new audio reads require fresh access.
func (s *Server) recheckAccess(w http.ResponseWriter, r *http.Request, channelID string, edit bool) bool {
	if s.Auth == nil {
		return true
	}
	if !auth.IsOperator(r.Context()) {
		if _, err := s.Auth.Resolve(r); err != nil {
			if errors.Is(err, auth.ErrUnauthorized) {
				apiError(w, 401, "authentication_required", "Sign in with an invited account.")
			} else {
				s.fail(w, err)
			}
			return false
		}
	}
	_, ok := s.requestChannel(w, r, channelID, edit)
	return ok
}
