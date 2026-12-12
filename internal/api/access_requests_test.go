package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/store"
)

type accessMailCapture struct {
	messages chan auth.DeliveryMessage
	err      error
}

type accessMailReservation struct {
	category string
	id       int64
}

type observedAccessStore struct {
	*store.Store
	reservations chan accessMailReservation
	submissions  chan bool
}

func observeAccessStore(repository *store.Store) observedAccessStore {
	return observedAccessStore{repository, make(chan accessMailReservation, 10), make(chan bool, 10)}
}

func (repository observedAccessStore) RecordAccessRequest(ctx context.Context, request auth.AccessRequest) (auth.AccessRequestSubmission, error) {
	result, err := repository.Store.RecordAccessRequest(ctx, request)
	repository.submissions <- result.ReceiptAllowed
	return result, err
}

func nextAccessSubmission(t *testing.T, repository observedAccessStore) bool {
	t.Helper()
	select {
	case allowed := <-repository.submissions:
		return allowed
	case <-time.After(5 * time.Second):
		t.Fatal("background submission was not recorded")
		return false
	}
}

func (repository observedAccessStore) ReserveAccessRequestMail(ctx context.Context, category, hash string, at time.Time) (int64, error) {
	id, err := repository.Store.ReserveAccessRequestMail(ctx, category, hash, at)
	repository.reservations <- accessMailReservation{category, id}
	return id, err
}

func nextAccessReservation(t *testing.T, repository observedAccessStore) accessMailReservation {
	t.Helper()
	select {
	case reservation := <-repository.reservations:
		return reservation
	case <-time.After(5 * time.Second):
		t.Fatal("access-request delivery reservation did not finish")
		return accessMailReservation{}
	}
}

func (capture accessMailCapture) Send(_ context.Context, message auth.DeliveryMessage) error {
	capture.messages <- message
	return capture.err
}

func accessRequest(t *testing.T, handler http.Handler, email string) *httptest.ResponseRecorder {
	t.Helper()
	return secureRequest(t, handler, nil, "POST", "/v1/auth/access-requests", map[string]string{"email": email}, 202, nil)
}

func pendingAccessRequests(t *testing.T, handler http.Handler, cookie *http.Cookie) []auth.AccessRequest {
	t.Helper()
	w := secureRequest(t, handler, cookie, "GET", "/v1/admin/access-requests", nil, 200, nil)
	var result auth.AccessRequestList
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Requests
}

func capturedAccessMail(service *auth.Service, capture accessMailCapture) []auth.DeliveryMessage {
	service.Close()
	var messages []auth.DeliveryMessage
	for {
		select {
		case message := <-capture.messages:
			messages = append(messages, message)
		default:
			return messages
		}
	}
}

func nextAccessMail(t *testing.T, capture accessMailCapture) auth.DeliveryMessage {
	t.Helper()
	select {
	case message := <-capture.messages:
		return message
	case <-time.After(5 * time.Second):
		t.Fatal("access-request mail did not reach the delivery adapter")
		return auth.DeliveryMessage{}
	}
}

func TestAccessRequestResponsesDoNotEnumerateAddresses(t *testing.T) {
	_, handler, _, adminCookie := accountAPIFixture(t)
	account := accountInvite(t, handler, adminCookie, "existing-access@example.test")
	acceptAccountInvite(t, handler, account, "existing-access")
	accountInvite(t, handler, adminCookie, "invited-access@example.test")
	var response string
	for _, email := range []string{" New-Access@Example.test ", "new-access@example.test", "existing-access@example.test", "invited-access@example.test"} {
		w := accessRequest(t, handler, email)
		if response == "" {
			response = w.Body.String()
		}
		if w.Body.String() != response || strings.TrimSpace(response) != `{"status":"accepted"}` || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("access request response exposed account state or was cacheable")
		}
	}
	requests := pendingAccessRequests(t, handler, adminCookie)
	if len(requests) != 1 || requests[0].Email != "new-access@example.test" {
		t.Fatal("normalization or known-address suppression failed")
	}
	for _, email := range []string{"not-an-address", "Name <name@example.test>", "name@example.test\r\nBcc: other@example.test"} {
		secureRequest(t, handler, nil, "POST", "/v1/auth/access-requests", map[string]string{"email": email}, 400, nil)
	}
	secureRequest(t, handler, nil, "POST", "/v1/auth/access-requests", map[string]string{"email": "other@example.test"}, 403, map[string]string{"Origin": "https://elsewhere.example"})
}

func TestAccessRequestStoresAndNotifiesActiveAdministrators(t *testing.T) {
	server, handler, _, adminCookie := accountAPIFixture(t)
	ctx := context.Background()
	for i, administrator := range []struct {
		role   string
		active bool
		email  string
	}{{"admin", true, "first-admin@example.test"}, {"admin", true, "second-admin@example.test"}, {"admin", false, "inactive-admin@example.test"}, {"listener", true, "ordinary@example.test"}, {"admin", true, ""}} {
		id := fmt.Sprintf("notice-account-%d", i)
		if err := server.Store.CreateAccount(ctx, auth.Account{Principal: auth.Principal{AccountID: id, ListenerID: id, Handle: id, Role: administrator.role}, Email: administrator.email, Active: administrator.active, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	capture := accessMailCapture{messages: make(chan auth.DeliveryMessage, 10)}
	server.Auth.Delivery = capture
	accessRequest(t, handler, " New-Request@Example.test ")
	requests := pendingAccessRequests(t, handler, adminCookie)
	if len(requests) != 1 || requests[0].Email != "new-request@example.test" || requests[0].Status != "pending" || !requests[0].FirstRequestedAt.Equal(now) || !requests[0].LastRequestedAt.Equal(now) {
		t.Fatal("new access request was not stored")
	}
	recipients := map[string]int{}
	for range 3 {
		message := nextAccessMail(t, capture)
		recipients[message.To]++
		switch message.Kind {
		case auth.AccessRequestReceipt:
			if message.To != "new-request@example.test" {
				t.Fatal("receipt went to the wrong mailbox")
			}
		case auth.AccessRequestNotice:
			if message.Email != "new-request@example.test" || message.Link != secureOrigin+"/admin/accounts" {
				t.Fatal("notice lost its validated address or accounts link")
			}
		default:
			t.Fatal("unexpected access-request message kind")
		}
	}
	if len(recipients) != 3 || recipients["new-request@example.test"] != 1 || recipients["first-admin@example.test"] != 1 || recipients["second-admin@example.test"] != 1 {
		t.Fatal("new request did not send exactly one receipt and notice per active administrator")
	}
	if extra := capturedAccessMail(server.Auth, capture); len(extra) != 0 {
		t.Fatal("request sent extra messages")
	}
	stored, err := server.Store.AccessRequest(ctx, requests[0].ID)
	if err != nil || stored.ReceiptSentAt == nil || !stored.ReceiptSentAt.Equal(now) {
		t.Fatal("successful receipt was not recorded", err)
	}
}

func TestAccessRequestReceiptCooldownAndLatestTime(t *testing.T) {
	server, handler, _, adminCookie := accountAPIFixture(t)
	repository := observeAccessStore(server.Store)
	server.Auth.Repository = repository
	capture := accessMailCapture{messages: make(chan auth.DeliveryMessage, 10)}
	server.Auth.Delivery = capture
	accessRequest(t, handler, "repeat-access@example.test")
	if nextAccessMail(t, capture).Kind != auth.AccessRequestReceipt {
		t.Fatal("new request did not receive its receipt")
	}
	nextAccessReservation(t, repository)
	capturedAccessMail(server.Auth, capture)
	first := pendingAccessRequests(t, handler, adminCookie)[0]
	for _, elapsed := range []time.Duration{23 * time.Hour, 24 * time.Hour} {
		service, err := auth.New(repository, secureOrigin)
		if err != nil {
			t.Fatal(err)
		}
		service.Now = func() time.Time { return now.Add(elapsed) }
		service.Delivery = capture
		server.Auth = service
		accessRequest(t, handler, "REPEAT-ACCESS@example.test")
		reservation := nextAccessReservation(t, repository)
		if elapsed == 23*time.Hour && reservation.id != 0 || elapsed == 24*time.Hour && reservation.id == 0 {
			t.Fatal("persistent 24-hour receipt cooldown was not enforced")
		}
		if elapsed == 24*time.Hour && nextAccessMail(t, capture).Kind != auth.AccessRequestReceipt {
			t.Fatal("receipt cooldown did not expire")
		}
		if messages := capturedAccessMail(service, capture); len(messages) != 0 {
			t.Fatal("repeat sent a second receipt within 24 hours or repeated admin notices")
		}
		requests := pendingAccessRequests(t, handler, adminCookie)
		if len(requests) != 1 || requests[0].ID != first.ID || !requests[0].FirstRequestedAt.Equal(first.FirstRequestedAt) || !requests[0].LastRequestedAt.Equal(now.Add(elapsed)) {
			t.Fatal("repeat replaced the request or lost its latest time")
		}
	}
}

func TestAccessRequestExistingAccountAndOpenInvitationMail(t *testing.T) {
	server, handler, _, adminCookie := accountAPIFixture(t)
	invite := accountInvite(t, handler, adminCookie, "already-access@example.test")
	acceptAccountInvite(t, handler, invite, "already-access")
	accountInvite(t, handler, adminCookie, "open-invite@example.test")
	capture := accessMailCapture{messages: make(chan auth.DeliveryMessage, 10)}
	repository := observeAccessStore(server.Store)
	server.Auth.Repository = repository
	server.Auth.Delivery = capture
	accessRequest(t, handler, "already-access@example.test")
	message := nextAccessMail(t, capture)
	if message.Kind != auth.AccessAlreadyGranted || message.To != "already-access@example.test" || message.Link != secureOrigin+"/sign-in" {
		t.Fatal("existing account did not receive sign-in/recovery guidance")
	}
	nextAccessReservation(t, repository)
	accessRequest(t, handler, "ALREADY-ACCESS@example.test")
	if nextAccessReservation(t, repository).id != 0 {
		t.Fatal("existing-access mail did not share the per-address cooldown")
	}
	accessRequest(t, handler, "open-invite@example.test")
	if messages := capturedAccessMail(server.Auth, capture); len(messages) != 0 {
		t.Fatal("known address sent duplicate mail or an open invitation sent mail")
	}
	if len(pendingAccessRequests(t, handler, adminCookie)) != 0 {
		t.Fatal("known address created a request")
	}
}

func TestAccessRequestHoneypot(t *testing.T) {
	server, handler, _, adminCookie := accountAPIFixture(t)
	capture := accessMailCapture{messages: make(chan auth.DeliveryMessage, 10)}
	server.Auth.Delivery = capture
	for _, email := range []string{"bot-access@example.test", "invalid-bot-email"} {
		w := secureRequest(t, handler, nil, "POST", "/v1/auth/access-requests", map[string]string{"email": email, "website": "bot-filled"}, 202, nil)
		if strings.TrimSpace(w.Body.String()) != `{"status":"accepted"}` {
			t.Fatal("honeypot response differs")
		}
	}
	if len(pendingAccessRequests(t, handler, adminCookie)) != 0 || len(capturedAccessMail(server.Auth, capture)) != 0 {
		t.Fatal("honeypot stored a request or sent mail")
	}
}

func TestAccessRequestAttemptLimits(t *testing.T) {
	t.Run("address", func(t *testing.T) {
		server, _, _, _ := accountAPIFixture(t)
		for i := range 5 {
			if err := server.Auth.AllowAttempt("access-request", fmt.Sprintf("peer-%d", i), "limited@example.test"); err != nil {
				t.Fatal("address limit rejected too early", err)
			}
		}
		if err := server.Auth.AllowAttempt("access-request", "another-peer", " LIMITED@example.test "); !errors.Is(err, auth.ErrRateLimited) {
			t.Fatal("address limit not enforced", err)
		}
	})
	t.Run("peer", func(t *testing.T) {
		_, handler, _, adminCookie := accountAPIFixture(t)
		for i := range 20 {
			accessRequest(t, handler, fmt.Sprintf("peer-limited-%d@example.test", i))
		}
		accessRequest(t, handler, "peer-blocked@example.test")
		requests := pendingAccessRequests(t, handler, adminCookie)
		if len(requests) != 20 {
			t.Fatal("peer limit failed to bound stored requests")
		}
		for _, request := range requests {
			if request.Email == "peer-blocked@example.test" {
				t.Fatal("rate-limited submission was stored")
			}
		}
	})
	t.Run("address submission", func(t *testing.T) {
		server, handler, _, adminCookie := accountAPIFixture(t)
		for i := range 5 {
			if err := server.Auth.AllowAttempt("access-request", fmt.Sprintf("peer-%d", i), "blocked@example.test"); err != nil {
				t.Fatal(err)
			}
		}
		accessRequest(t, handler, "BLOCKED@example.test")
		if len(pendingAccessRequests(t, handler, adminCookie)) != 0 {
			t.Fatal("per-address admission did not suppress storage")
		}
	})
}

func TestAccessRequestSiteMailCapsPreserveRequests(t *testing.T) {
	server, handler, _, adminCookie := accountAPIFixture(t)
	ctx := context.Background()
	if err := server.Store.CreateAccount(ctx, auth.Account{Principal: auth.Principal{AccountID: "cap-admin", ListenerID: "cap-admin", Handle: "cap-admin", Role: "admin"}, Email: "cap-admin@example.test", Active: true, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for i := range auth.AccessSubmissionHourly {
		result, err := server.Store.RecordAccessRequest(ctx, auth.AccessRequest{ID: fmt.Sprint("cap-", i), Email: fmt.Sprintf("cap-%d@example.test", i), FirstRequestedAt: now, LastRequestedAt: now})
		if err != nil || !result.ReceiptAllowed || !result.NoticeAllowed {
			t.Fatal("site gates rejected an eligible submission", err)
		}
	}
	capture := accessMailCapture{messages: make(chan auth.DeliveryMessage, 10)}
	repository := observeAccessStore(server.Store)
	server.Auth.Repository = repository
	server.Auth.Delivery = capture
	accessRequest(t, handler, "site-cap@example.test")
	if nextAccessSubmission(t, repository) {
		t.Fatal("hourly cap admitted mail")
	}
	if len(capturedAccessMail(server.Auth, capture)) != 0 || len(repository.reservations) != 0 {
		t.Fatal("over-cap submission attempted requester or administrator mail")
	}
	response := secureRequest(t, handler, adminCookie, "GET", "/v1/admin/access-requests", nil, 200, nil)
	var result auth.AccessRequestList
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != auth.AccessSubmissionHourly+1 || len(result.Requests) != 100 {
		t.Fatal("mail cap lost storage or the bounded administrator list")
	}
}

func TestAccessRequestDeliveryFailureAndAbsencePreserveRequests(t *testing.T) {
	for _, delivery := range []string{"none", "failure"} {
		t.Run(delivery, func(t *testing.T) {
			server, handler, _, adminCookie := accountAPIFixture(t)
			capture := accessMailCapture{messages: make(chan auth.DeliveryMessage, 10), err: errors.New("private transport failure")}
			if delivery == "failure" {
				server.Auth.Delivery = capture
			}
			accessRequest(t, handler, "no-delivery@example.test")
			if delivery == "failure" {
				nextAccessMail(t, capture)
			}
			capturedAccessMail(server.Auth, capture)
			requests := pendingAccessRequests(t, handler, adminCookie)
			if len(requests) != 1 || requests[0].ReceiptSentAt != nil {
				t.Fatal("email failure lost the request or claimed successful mail")
			}
		})
	}
}

func TestAccessRequestSlowDeliveryDoesNotBlockResponse(t *testing.T) {
	server, handler, _, adminCookie := accountAPIFixture(t)
	messages := make(chan auth.DeliveryMessage, 3)
	release := make(chan struct{})
	server.Auth.Delivery = recoveryCapture{Messages: messages, Release: release}
	done := make(chan struct{})
	go func() {
		accessRequest(t, handler, "slow-access@example.test")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("request response waited for SMTP")
	}
	if len(pendingAccessRequests(t, handler, adminCookie)) != 1 {
		t.Fatal("slow email prevented persistence")
	}
	select {
	case <-messages:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("background mail was not started")
	}
	server.Auth.Close()
	close(release)
}

func TestAccessRequestAdminDecisionsAndAuthorization(t *testing.T) {
	server, handler, admin, adminCookie := accountAPIFixture(t)
	account := accountInvite(t, handler, adminCookie, "request-listener@example.test")
	listenerCookie := acceptAccountInvite(t, handler, account, "request-listener")
	accessRequest(t, handler, "invite-request@example.test")
	accessRequest(t, handler, "dismiss-request@example.test")
	requests := pendingAccessRequests(t, handler, adminCookie)
	if len(requests) != 2 {
		t.Fatal("requests missing before decision")
	}
	byEmail := map[string]auth.AccessRequest{}
	for _, request := range requests {
		byEmail[request.Email] = request
	}
	inviteID, dismissID := byEmail["invite-request@example.test"].ID, byEmail["dismiss-request@example.test"].ID
	for _, target := range []struct{ method, path string }{{"GET", "/v1/admin/access-requests"}, {"POST", "/v1/admin/access-requests/" + inviteID + "/invite"}, {"POST", "/v1/admin/access-requests/" + dismissID + "/dismiss"}} {
		secureRequest(t, handler, nil, target.method, target.path, map[string]string{}, 401, nil)
		secureRequest(t, handler, listenerCookie, target.method, target.path, map[string]string{}, 403, map[string]string{"X-FinalFM-Admin": "true"})
	}
	invited := secureRequest(t, handler, adminCookie, "POST", "/v1/admin/access-requests/"+inviteID+"/invite", map[string]string{}, 200, nil)
	var result auth.InvitationDelivery
	if err := json.Unmarshal(invited.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Invitation.Email != "invite-request@example.test" || result.Invitation.Tier != "studio" || result.Invitation.DurationDays != 30 || !result.Invitation.ExpiresAt.Equal(now.Add(168*time.Hour)) || result.DeliveryStatus != "copied" || result.AcceptanceURL == "" {
		t.Fatal("request invitation lost normal invitation defaults or copy fallback")
	}
	stored, err := server.Store.AccessRequest(context.Background(), inviteID)
	if err != nil || stored.Status != "invited" || stored.InvitationID != result.Invitation.ID || stored.DecidedBy != admin.AccountID || stored.DecidedAt == nil {
		t.Fatal("invitation was not atomically linked to its request", err)
	}
	acceptAccountInvite(t, handler, result, "requested-access")
	secureRequest(t, handler, adminCookie, "POST", "/v1/admin/access-requests/"+dismissID+"/dismiss", map[string]string{}, 200, nil)
	stored, err = server.Store.AccessRequest(context.Background(), dismissID)
	if err != nil || stored.Status != "dismissed" || stored.DecidedBy != admin.AccountID || stored.DecidedAt == nil || stored.InvitationID != "" {
		t.Fatal("dismiss decision was not saved", err)
	}
	for _, id := range []string{inviteID, dismissID} {
		for _, action := range []string{"invite", "dismiss"} {
			secureRequest(t, handler, adminCookie, "POST", "/v1/admin/access-requests/"+id+"/"+action, map[string]string{}, 409, nil)
		}
	}
	if len(pendingAccessRequests(t, handler, adminCookie)) != 0 {
		t.Fatal("decided requests remained pending")
	}
	invitations, err := server.Store.Invitations(context.Background(), now)
	if err != nil || len(invitations) != 2 {
		t.Fatal("stale actions created duplicate invitations", err)
	}
}

func TestAccessRequestMailCapacityDoesNotRevealInvitationState(t *testing.T) {
	for _, state := range []string{"new", "active", "invited"} {
		t.Run(state, func(t *testing.T) {
			server, handler, _, adminCookie := accountAPIFixture(t)
			occupant := accountInvite(t, handler, adminCookie, "capacity-recovery@example.test")
			acceptAccountInvite(t, handler, occupant, "capacity-recovery")
			if state != "new" {
				candidate := accountInvite(t, handler, adminCookie, "capacity-request@example.test")
				if state == "active" {
					acceptAccountInvite(t, handler, candidate, "capacity-request")
				}
			}
			messages := make(chan auth.DeliveryMessage, 4)
			server.Auth.Delivery = recoveryCapture{Messages: messages, Release: make(chan struct{})}
			// Hold one of the two recovery workers in SMTP. Previously a new or
			// active address consumed the remaining slot, but an invitation did not.
			secureRequest(t, handler, nil, "POST", "/v1/auth/password/forgot", map[string]string{"email": occupant.Account.Email}, 202, nil)
			select {
			case <-messages:
			case <-time.After(5 * time.Second):
				t.Fatal("recovery worker did not reach delivery")
			}
			request := accessRequest(t, handler, "capacity-request@example.test")
			probe := secureRequest(t, handler, nil, "POST", "/v1/auth/password/forgot", map[string]string{"email": "unknown-probe@example.test"}, 202, nil)
			if request.Body.String() != probe.Body.String() || request.Header().Get("Retry-After") != "" || probe.Header().Get("Retry-After") != "" {
				t.Fatal("public acknowledgement or admission exposed submitted address state")
			}
		})
	}
}

func TestAccessRequestUnacceptedInvitationGetsNormalReceiptAndSingleNotice(t *testing.T) {
	for _, state := range []string{"expired", "revoked"} {
		t.Run(state, func(t *testing.T) {
			server, handler, admin, adminCookie := accountAPIFixture(t)
			ctx := context.Background()
			if err := server.Store.CreateAccount(ctx, auth.Account{Principal: auth.Principal{AccountID: "reinvite-admin", ListenerID: "reinvite-admin", Handle: "reinvite-admin", Role: "admin"}, Email: "reinvite-admin@example.test", Active: true, CreatedAt: now}); err != nil {
				t.Fatal(err)
			}
			invite := accountInvite(t, handler, adminCookie, "unaccepted-request@example.test")
			if state == "expired" {
				server.Auth.Now = func() time.Time { return invite.Invitation.ExpiresAt }
			} else {
				if _, err := server.Store.RevokeInvitation(ctx, admin.AccountID, invite.Invitation.ID, invite.Invitation.Revision, now); err != nil {
					t.Fatal(err)
				}
			}
			repository := observeAccessStore(server.Store)
			server.Auth.Repository = repository
			capture := accessMailCapture{messages: make(chan auth.DeliveryMessage, 10)}
			server.Auth.Delivery = capture
			accessRequest(t, handler, invite.Account.Email)
			if message := nextAccessMail(t, capture); message.Kind != auth.AccessRequestReceipt {
				t.Fatal("unaccepted invitation received already-have-access guidance")
			}
			if message := nextAccessMail(t, capture); message.Kind != auth.AccessRequestNotice {
				t.Fatal("newly pending request did not notify administrators")
			}
			for range 2 {
				if nextAccessReservation(t, repository).id == 0 {
					t.Fatal("new request mail was unexpectedly suppressed")
				}
			}
			requests := pendingAccessRequests(t, handler, adminCookie)
			if len(requests) != 1 {
				t.Fatal("unaccepted invitation did not become visible to administrators")
			}
			accessRequest(t, handler, invite.Account.Email)
			if reservation := nextAccessReservation(t, repository); reservation.category != "receipt" || reservation.id != 0 {
				t.Fatal("repeat bypassed the persistent receipt cooldown")
			}
			response := secureRequest(t, handler, adminCookie, "POST", "/v1/admin/access-requests/"+requests[0].ID+"/invite", map[string]string{}, 200, nil)
			var reissued auth.InvitationDelivery
			if err := json.Unmarshal(response.Body.Bytes(), &reissued); err != nil {
				t.Fatal(err)
			}
			if reissued.Account.AccountID != invite.Account.AccountID || reissued.Invitation.ID == invite.Invitation.ID || reissued.DeliveryStatus != "sent" {
				t.Fatal("administrator invitation did not reissue on the pending account")
			}
			mail := capturedAccessMail(server.Auth, capture)
			if len(mail) != 1 || mail[0].Kind != "invitation" {
				t.Fatal("repeat sent another receipt or administrator notice")
			}
		})
	}
}

func TestAccessRequestDailyRowCapSuppressesPublicStorageAndMail(t *testing.T) {
	server, handler, _, adminCookie := accountAPIFixture(t)
	for i := range 200 {
		_, err := server.Store.RecordAccessRequest(context.Background(), auth.AccessRequest{ID: fmt.Sprint("daily-", i), Email: fmt.Sprintf("daily-%d@example.test", i), FirstRequestedAt: now, LastRequestedAt: now})
		if err != nil {
			t.Fatal(err)
		}
	}
	capture := accessMailCapture{messages: make(chan auth.DeliveryMessage, 10)}
	repository := observeAccessStore(server.Store)
	server.Auth.Repository = repository
	server.Auth.Delivery = capture
	accessRequest(t, handler, "daily-overflow@example.test")
	if nextAccessSubmission(t, repository) {
		t.Fatal("daily limit allowed mail")
	}
	response := secureRequest(t, handler, adminCookie, "GET", "/v1/admin/access-requests", nil, 200, nil)
	var result auth.AccessRequestList
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != 200 || len(result.Requests) != 100 {
		t.Fatal("daily cap or bounded administrator response failed", result.Total, len(result.Requests))
	}
	if len(capturedAccessMail(server.Auth, capture)) != 0 {
		t.Fatal("daily row cap sent mail for an unstored request")
	}
}
