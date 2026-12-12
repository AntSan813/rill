package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
)

const apiAccountPassword = "one careful API fixture password"

func accountAPIFixture(t *testing.T) (*api.Server, http.Handler, auth.Account, *http.Cookie) {
	t.Helper()
	server, _ := setup(t, testSpeech{})
	service, err := auth.New(server.Store, secureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	service.Now = func() time.Time { return now }
	t.Cleanup(service.Close)
	server.Auth = service
	admin, err := service.CreateAccount(context.Background(), "beta-operator", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	return server, handler, admin, loginCookie(t, server, handler, admin)
}
func accountInvite(t *testing.T, handler http.Handler, cookie *http.Cookie, email string) auth.InvitationDelivery {
	t.Helper()
	w := secureRequest(t, handler, cookie, "POST", "/v1/admin/invitations", map[string]any{"email": email, "duration_days": 30, "expires_in_hours": 24, "delivery": "copy"}, 201, nil)
	var result auth.InvitationDelivery
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
func accountInviteToken(result auth.InvitationDelivery) string {
	return strings.TrimPrefix(result.AcceptanceURL, secureOrigin+"/#invite=")
}
func acceptAccountInvite(t *testing.T, handler http.Handler, invite auth.InvitationDelivery, handle string) *http.Cookie {
	t.Helper()
	w := secureRequest(t, handler, nil, "POST", "/v1/auth/invitations/accept", map[string]string{"token": accountInviteToken(invite), "handle": handle, "password": apiAccountPassword}, 200, nil)
	if !strings.Contains(w.Body.String(), `"effective_tier":"studio"`) || !strings.Contains(w.Body.String(), invite.Account.AccountID) || strings.Contains(w.Body.String(), apiAccountPassword) {
		t.Fatal("activation response lost access/identity or exposed password", w.Body.String())
	}
	return w.Result().Cookies()[0]
}

func TestEmailInvitationSigninGrantAndSuspensionAPI(t *testing.T) {
	server, handler, admin, adminCookie := accountAPIFixture(t)
	invite := accountInvite(t, handler, adminCookie, "api-invite@example.com")
	if invite.Account.Status != "pending" || invite.Account.BaseTier != plans.Free || invite.Invitation.Tier != plans.Studio {
		t.Fatal("invitation default plan/state incorrect", invite)
	}
	listing := secureRequest(t, handler, adminCookie, "GET", "/v1/admin/accounts?q=api-invite", nil, 200, nil)
	if strings.Contains(listing.Body.String(), accountInviteToken(invite)) || strings.Contains(listing.Body.String(), "password_hash") {
		t.Fatal("account listing exposed secrets")
	}
	cookie := acceptAccountInvite(t, handler, invite, "api-listener")
	for _, path := range []string{"/v1/admin/accounts", "/v1/admin/invitations", "/v1/admin/account-actions"} {
		secureRequest(t, handler, cookie, "GET", path, nil, 403, map[string]string{"X-FinalFM-Admin": "true"})
	}
	secureRequest(t, handler, cookie, "PUT", "/v1/admin/accounts/"+invite.Account.AccountID+"/grant", map[string]any{"revision": 1, "tier": "studio", "duration_days": 60}, 403, nil)
	secureRequest(t, handler, nil, "POST", "/v1/auth/signup", map[string]string{"email": "uninvited@example.com", "password": apiAccountPassword}, 401, nil)
	for _, origin := range []string{"", "https://attacker.example"} {
		secureRequest(t, handler, nil, "POST", "/v1/auth/sign-in", map[string]string{"email": "api-invite@example.com", "password": apiAccountPassword}, 403, map[string]string{"Origin": origin})
	}
	signed := secureRequest(t, handler, nil, "POST", "/v1/auth/sign-in", map[string]string{"email": "API-INVITE@example.com", "password": apiAccountPassword}, 200, nil)
	second := signed.Result().Cookies()[0]
	secureRequest(t, handler, cookie, "GET", "/v1/auth/session", nil, 200, nil)
	for _, email := range []string{"api-invite@example.com", "unknown@example.com"} {
		w := secureRequest(t, handler, nil, "POST", "/v1/auth/sign-in", map[string]string{"email": email, "password": "wrong fixture passphrase"}, 401, nil)
		if !strings.Contains(w.Body.String(), `"error":"invalid_credentials"`) || strings.Contains(w.Body.String(), email) {
			t.Fatal("signin failure disclosed account state")
		}
	}
	grant := secureRequest(t, handler, adminCookie, "PUT", "/v1/admin/accounts/"+invite.Account.AccountID+"/grant", map[string]any{"revision": 1, "tier": "creator", "duration_days": 7}, 200, nil)
	if !strings.Contains(grant.Body.String(), `"effective_tier":"creator"`) {
		t.Fatal("grant replacement did not affect session plan")
	}
	secureRequest(t, handler, adminCookie, "PUT", "/v1/admin/accounts/"+invite.Account.AccountID+"/grant", map[string]any{"revision": 1, "tier": "studio", "duration_days": 7}, 409, nil)
	secureRequest(t, handler, adminCookie, "POST", "/v1/admin/accounts/"+invite.Account.AccountID+"/grant/revoke", map[string]any{"revision": 2}, 200, nil)
	session := secureRequest(t, handler, cookie, "GET", "/v1/auth/session", nil, 200, nil)
	if !strings.Contains(session.Body.String(), `"effective_tier":"free"`) || !strings.Contains(session.Body.String(), `"role":"listener"`) {
		t.Fatal("grant revoke changed role or left paid access")
	}
	account, err := server.Store.Account(context.Background(), invite.Account.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	secureRequest(t, handler, adminCookie, "POST", "/v1/admin/accounts/"+account.AccountID+"/sessions/revoke", map[string]any{"revision": account.Revision}, 200, nil)
	secureRequest(t, handler, cookie, "GET", "/v1/channels", nil, 401, nil)
	secureRequest(t, handler, second, "GET", "/v1/channels", nil, 401, nil)
	account, _ = server.Store.Account(context.Background(), account.AccountID)
	secureRequest(t, handler, adminCookie, "POST", "/v1/admin/accounts/"+account.AccountID+"/suspend", map[string]any{"revision": account.Revision}, 200, nil)
	secureRequest(t, handler, nil, "POST", "/v1/auth/sign-in", map[string]string{"email": account.Email, "password": apiAccountPassword}, 401, nil)
	secureRequest(t, handler, adminCookie, "POST", "/v1/admin/accounts/"+account.AccountID+"/resume", map[string]any{"revision": account.Revision}, 409, nil)
	account, _ = server.Store.Account(context.Background(), account.AccountID)
	secureRequest(t, handler, adminCookie, "POST", "/v1/admin/accounts/"+account.AccountID+"/resume", map[string]any{"revision": account.Revision}, 200, nil)
	secureRequest(t, handler, nil, "POST", "/v1/auth/sign-in", map[string]string{"email": account.Email, "password": apiAccountPassword}, 200, nil)
	actions := secureRequest(t, handler, adminCookie, "GET", "/v1/admin/account-actions?account_id="+account.AccountID, nil, 200, nil)
	if !strings.Contains(actions.Body.String(), admin.AccountID) || !strings.Contains(actions.Body.String(), "grant_revoke") || strings.Contains(actions.Body.String(), accountInviteToken(invite)) {
		t.Fatal("audit lost administrator history or retained secrets")
	}
}

type recoveryCapture struct {
	Messages chan auth.DeliveryMessage
	Release  <-chan struct{}
}

func (capture recoveryCapture) Send(ctx context.Context, message auth.DeliveryMessage) error {
	capture.Messages <- message
	if capture.Release != nil {
		select {
		case <-capture.Release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func TestPasswordRecoveryAPIIsGenericBoundedAndSingleUse(t *testing.T) {
	server, handler, _, adminCookie := accountAPIFixture(t)
	invite := accountInvite(t, handler, adminCookie, "api-recovery@example.com")
	cookie := acceptAccountInvite(t, handler, invite, "recovery-listener")
	for _, email := range []string{"api-recovery@example.com", "unknown@example.com"} {
		w := secureRequest(t, handler, nil, "POST", "/v1/auth/password/forgot", map[string]string{"email": email}, 503, nil)
		if !strings.Contains(w.Body.String(), `"error":"recovery_unavailable"`) {
			t.Fatal("global sender absence disclosed account state")
		}
	}
	messages := make(chan auth.DeliveryMessage, 2)
	release := make(chan struct{})
	server.Auth.Delivery = recoveryCapture{Messages: messages, Release: release}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- secureRequest(t, handler, nil, "POST", "/v1/auth/password/forgot", map[string]string{"email": "api-recovery@example.com"}, 202, nil)
	}()
	var w *httptest.ResponseRecorder
	select {
	case w = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("public recovery blocked on mail delivery")
	}
	if strings.Contains(w.Body.String(), "token") || strings.Contains(w.Body.String(), "reset_url") || strings.Contains(w.Body.String(), invite.Account.AccountID) {
		t.Fatal("ordinary recovery returned secret/account data")
	}
	unknown := secureRequest(t, handler, nil, "POST", "/v1/auth/password/forgot", map[string]string{"email": "unknown@example.com"}, 202, nil)
	if unknown.Body.String() != w.Body.String() {
		t.Fatal("forgot response enumerated accounts")
	}
	var message auth.DeliveryMessage
	select {
	case message = <-messages:
	case <-time.After(2 * time.Second):
		t.Fatal("matching account did not reach delivery adapter")
	}
	close(release)
	token := strings.TrimPrefix(message.Link, secureOrigin+"/#reset=")
	if message.Kind != "password_reset" || message.To != "api-recovery@example.com" || token == message.Link {
		t.Fatal("recovery delivery contract incorrect", message.Kind)
	}
	newPassword := "another careful API fixture password"
	reset := secureRequest(t, handler, nil, "POST", "/v1/auth/password/reset", map[string]string{"token": token, "password": newPassword}, 200, nil)
	if len(reset.Result().Cookies()) != 1 || reset.Result().Cookies()[0].MaxAge != -1 {
		t.Fatal("reset did not clear previous browser cookie")
	}
	secureRequest(t, handler, cookie, "GET", "/v1/channels", nil, 401, nil)
	secureRequest(t, handler, nil, "POST", "/v1/auth/password/reset", map[string]string{"token": token, "password": newPassword}, 401, nil)
	secureRequest(t, handler, nil, "POST", "/v1/auth/sign-in", map[string]string{"email": message.To, "password": apiAccountPassword}, 401, nil)
	secureRequest(t, handler, nil, "POST", "/v1/auth/sign-in", map[string]string{"email": message.To, "password": newPassword}, 200, nil)
	if _, err := server.Auth.Resolve(sessionRequestForAPI(cookie)); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("reset retained previous cookie", err)
	}
}
func sessionRequestForAPI(cookie *http.Cookie) *http.Request {
	r := httptest.NewRequest("GET", secureOrigin+"/v1/channels", nil)
	r.AddCookie(cookie)
	return r
}
