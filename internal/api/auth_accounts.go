package api

import (
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
)

func publicAccountRoute(path string) bool {
	switch path {
	case "/v1/auth/session", "/v1/auth/exchange", "/v1/auth/logout", "/v1/auth/sign-in", "/v1/auth/invitations/accept", "/v1/auth/password/forgot", "/v1/auth/password/reset", "/v1/auth/access-requests":
		return true
	default:
		return false
	}
}
func (s *Server) registerAccountRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/auth/sign-in", s.passwordSignIn)
	mux.HandleFunc("POST /v1/auth/invitations/accept", s.acceptInvitation)
	mux.HandleFunc("POST /v1/auth/password/forgot", s.forgotPassword)
	mux.HandleFunc("POST /v1/auth/password/reset", s.resetPassword)
	mux.HandleFunc("POST /v1/auth/access-requests", s.requestAccess)
	if s.Auth == nil {
		return
	}
	mux.HandleFunc("GET /v1/admin/accounts", s.accounts)
	mux.HandleFunc("GET /v1/admin/access-requests", s.accessRequests)
	mux.HandleFunc("POST /v1/admin/access-requests/{id}/invite", s.inviteAccessRequest)
	mux.HandleFunc("POST /v1/admin/access-requests/{id}/dismiss", s.dismissAccessRequest)
	mux.HandleFunc("GET /v1/admin/invitations", s.invitations)
	mux.HandleFunc("POST /v1/admin/invitations", s.issueInvitation)
	mux.HandleFunc("POST /v1/admin/invitations/{id}/reissue", s.reissueInvitation)
	mux.HandleFunc("POST /v1/admin/invitations/{id}/revoke", s.revokeInvitation)
	mux.HandleFunc("POST /v1/admin/accounts/{id}/suspend", s.suspendAccount)
	mux.HandleFunc("POST /v1/admin/accounts/{id}/resume", s.resumeAccount)
	mux.HandleFunc("POST /v1/admin/accounts/{id}/sessions/revoke", s.revokeAccountSessions)
	mux.HandleFunc("POST /v1/admin/accounts/{id}/password-reset", s.issuePasswordReset)
	mux.HandleFunc("PUT /v1/admin/accounts/{id}/grant", s.assignGrant)
	mux.HandleFunc("POST /v1/admin/accounts/{id}/grant/extend", s.extendGrant)
	mux.HandleFunc("POST /v1/admin/accounts/{id}/grant/revoke", s.revokeGrant)
	mux.HandleFunc("GET /v1/admin/account-actions", s.accountActions)
}

// Auth operations never log repository/transport errors: those can contain
// credentials, addresses or a driver constraint. Clients receive stable codes.
func (s *Server) accountError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidInput):
		apiError(w, 400, "invalid_account_request", "Check the email, public handle, password and access duration. Passwords need 15–128 characters; durations must be 1–365 days and invitation deadlines 1–720 hours.")
	case errors.Is(err, auth.ErrAccountNotFound):
		apiError(w, 404, "not_found", "This account or invitation does not exist.")
	case errors.Is(err, auth.ErrConflict):
		apiError(w, 409, "account_conflict", "The account, invitation or grant changed, or this action is unavailable. Reload and try again.")
	case errors.Is(err, auth.ErrUnauthorized):
		apiError(w, 401, "authentication_required", "Sign in with an active account.")
	case errors.Is(err, auth.ErrDeliveryUnavailable):
		apiError(w, 503, "recovery_unavailable", "Email delivery is unavailable. Contact an administrator for an invitation or recovery link.")
	case errors.Is(err, auth.ErrBusy):
		w.Header().Set("Retry-After", "5")
		apiError(w, 503, "account_service_busy", "The account service is busy. Try again shortly.")
	case errors.Is(err, auth.ErrRateLimited):
		w.Header().Set("Retry-After", "900")
		apiError(w, 429, "account_rate_limited", "Too many account attempts. Try again later.")
	default:
		apiError(w, 500, "account_operation_failed", "The account operation could not finish. Try again later.")
	}
}
func (s *Server) accountMode(w http.ResponseWriter) bool {
	w.Header().Set("Cache-Control", "no-store")
	if s.Auth == nil {
		apiError(w, 404, "not_found", "Invited-account sign-in is unavailable in local mode.")
		return false
	}
	return true
}
func (s *Server) accountAttempt(w http.ResponseWriter, r *http.Request, operation, identifier string) bool {
	if err := s.Auth.AllowAttempt(operation, accountPeer(r), identifier); err != nil {
		s.accountError(w, err)
		return false
	}
	return true
}
func accountPeer(r *http.Request) string {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	if socket := net.ParseIP(peer); socket != nil && socket.IsLoopback() {
		if values := r.Header.Values("X-Real-IP"); len(values) == 1 {
			if forwarded := net.ParseIP(strings.TrimSpace(values[0])); forwarded != nil {
				return forwarded.String()
			}
		}
	}
	return peer
}
func (s *Server) establishSession(w http.ResponseWriter, r *http.Request, session auth.Session, cookie *http.Cookie) {
	if err := s.Auth.Logout(r); err != nil {
		s.accountError(w, err)
		return
	}
	http.SetCookie(w, cookie)
	s.writeInvitedSession(w, r, session)
}
func (s *Server) passwordSignIn(w http.ResponseWriter, r *http.Request) {
	if !s.accountMode(w) {
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decode(w, r, &body) || !s.accountAttempt(w, r, "sign-in", body.Email) {
		return
	}
	session, cookie, err := s.Auth.SignIn(r.Context(), body.Email, body.Password)
	if errors.Is(err, auth.ErrUnauthorized) {
		apiError(w, 401, "invalid_credentials", "The email or password is incorrect, or this account is unavailable.")
		return
	}
	if err != nil {
		s.accountError(w, err)
		return
	}
	s.establishSession(w, r, session, cookie)
}
func (s *Server) acceptInvitation(w http.ResponseWriter, r *http.Request) {
	if !s.accountMode(w) {
		return
	}
	var body struct {
		Token    string `json:"token"`
		Handle   string `json:"handle"`
		Password string `json:"password"`
	}
	if !decode(w, r, &body) || !s.accountAttempt(w, r, "accept", body.Token) {
		return
	}
	session, cookie, err := s.Auth.Accept(r.Context(), body.Token, body.Handle, body.Password)
	if errors.Is(err, auth.ErrUnauthorized) {
		apiError(w, 401, "invalid_invitation", "This invitation is invalid, expired, revoked or already accepted.")
		return
	}
	if err != nil {
		s.accountError(w, err)
		return
	}
	s.establishSession(w, r, session, cookie)
}
func (s *Server) forgotPassword(w http.ResponseWriter, r *http.Request) {
	if !s.accountMode(w) {
		return
	}
	var body struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &body) {
		return
	}
	// Availability is global and precedes email-specific admission/lookup.
	if s.Auth.Delivery == nil {
		s.accountError(w, auth.ErrDeliveryUnavailable)
		return
	}
	if !s.accountAttempt(w, r, "forgot", body.Email) {
		return
	}
	if err := s.Auth.Forgot(r.Context(), body.Email); err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"status": "accepted"})
}
func (s *Server) resetPassword(w http.ResponseWriter, r *http.Request) {
	if !s.accountMode(w) {
		return
	}
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !decode(w, r, &body) || !s.accountAttempt(w, r, "reset", body.Token) {
		return
	}
	if err := s.Auth.Reset(r.Context(), body.Token, body.Password); err != nil {
		if errors.Is(err, auth.ErrUnauthorized) {
			apiError(w, 401, "invalid_reset", "This recovery link is invalid, expired, revoked or already used.")
		} else {
			s.accountError(w, err)
		}
		return
	}
	http.SetCookie(w, auth.ExpiredCookie())
	writeJSON(w, 200, map[string]string{"status": "password_reset"})
}

func (s *Server) accounts(w http.ResponseWriter, r *http.Request) {
	values, err := s.Store.Accounts(r.Context(), r.URL.Query().Get("q"), s.now())
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"accounts": values})
}
func (s *Server) invitations(w http.ResponseWriter, r *http.Request) {
	values, err := s.Store.Invitations(r.Context(), s.now())
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"invitations": values})
}
func accountActor(r *http.Request) string {
	principal, _ := auth.FromContext(r.Context())
	return principal.AccountID
}
func (s *Server) issueInvitation(w http.ResponseWriter, r *http.Request) {
	var body auth.InvitationRequest
	if !decode(w, r, &body) {
		return
	}
	result, err := s.Auth.IssueInvitation(r.Context(), accountActor(r), body)
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, 201, result)
}
func (s *Server) reissueInvitation(w http.ResponseWriter, r *http.Request) {
	var body auth.ReissueRequest
	if !decode(w, r, &body) {
		return
	}
	result, err := s.Auth.Reissue(r.Context(), accountActor(r), r.PathValue("id"), body)
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, 200, result)
}
func (s *Server) revokeInvitation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Revision int64 `json:"revision"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Revision < 1 {
		s.accountError(w, auth.ErrInvalidInput)
		return
	}
	result, err := s.Store.RevokeInvitation(r.Context(), accountActor(r), r.PathValue("id"), body.Revision, s.now())
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, 200, result)
}
func (s *Server) accountMutation(w http.ResponseWriter, r *http.Request, action string) {
	var body struct {
		Revision int64 `json:"revision"`
	}
	if !decode(w, r, &body) {
		return
	}
	result, err := s.Store.MutateAccount(r.Context(), accountActor(r), r.PathValue("id"), action, body.Revision, s.now())
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, 200, result)
}
func (s *Server) suspendAccount(w http.ResponseWriter, r *http.Request) {
	s.accountMutation(w, r, "suspend")
}
func (s *Server) resumeAccount(w http.ResponseWriter, r *http.Request) {
	s.accountMutation(w, r, "resume")
}
func (s *Server) revokeAccountSessions(w http.ResponseWriter, r *http.Request) {
	s.accountMutation(w, r, "revoke_sessions")
}
func (s *Server) issuePasswordReset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Revision int64  `json:"revision"`
		Delivery string `json:"delivery"`
	}
	if !decode(w, r, &body) {
		return
	}
	result, err := s.Auth.IssueReset(r.Context(), accountActor(r), r.PathValue("id"), body.Revision, body.Delivery)
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, 200, result)
}
func (s *Server) grantMutation(w http.ResponseWriter, r *http.Request, action string) {
	var body struct {
		Revision     int64      `json:"revision"`
		Tier         plans.Tier `json:"tier"`
		DurationDays int        `json:"duration_days"`
	}
	if !decode(w, r, &body) {
		return
	}
	grant, err := s.Auth.ChangeGrant(r.Context(), accountActor(r), r.PathValue("id"), action, body.Revision, body.Tier, body.DurationDays)
	if err != nil {
		s.accountError(w, err)
		return
	}
	access, err := s.Store.AccountAccess(r.Context(), grant.AccountID, s.now())
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"grant": grant, "access": access})
}
func (s *Server) assignGrant(w http.ResponseWriter, r *http.Request) { s.grantMutation(w, r, "assign") }
func (s *Server) extendGrant(w http.ResponseWriter, r *http.Request) { s.grantMutation(w, r, "extend") }
func (s *Server) revokeGrant(w http.ResponseWriter, r *http.Request) { s.grantMutation(w, r, "revoke") }
func (s *Server) accountActions(w http.ResponseWriter, r *http.Request) {
	values, err := s.Store.AccountActions(r.Context(), r.URL.Query().Get("account_id"))
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"actions": values})
}
