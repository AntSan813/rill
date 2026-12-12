package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/plans"
)

var (
	ErrInvalidInput        = errors.New("invalid account request")
	ErrConflict            = errors.New("account revision or state conflict")
	ErrDeliveryUnavailable = errors.New("account email delivery unavailable")
	ErrDeliveryFailed      = errors.New("account email delivery failed")
	ErrBusy                = errors.New("account service busy")
	ErrRateLimited         = errors.New("account request limit reached")
)

type DeliveryMessage struct {
	Kind              string
	To                string
	Email             string
	Link              string
	ExpiresAt         time.Time
	ReportKind        string
	ReportCategory    string
	StationID         string
	ReportsNotEmailed int
}
type Delivery interface {
	Send(context.Context, DeliveryMessage) error
}

type Invitation struct {
	ID           string     `json:"id"`
	AccountID    string     `json:"account_id"`
	Email        string     `json:"email"`
	Tier         plans.Tier `json:"tier"`
	DurationDays int        `json:"duration_days"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	AcceptedAt   *time.Time `json:"accepted_at,omitempty"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	Revision     int64      `json:"revision"`
	Status       string     `json:"status"`
}

type AdminGrant struct {
	plans.Grant
	AccountID string `json:"account_id"`
	Revision  int64  `json:"revision"`
}
type AccountAction struct {
	ID        int64     `json:"id"`
	ActorID   string    `json:"actor_id"`
	AccountID string    `json:"account_id"`
	Action    string    `json:"action"`
	At        time.Time `json:"at"`
	Result    string    `json:"result"`
	Revision  int64     `json:"revision"`
}
type PasswordCredential struct {
	AccountID string
	Hash      string
	Version   int64
}

type EnrollmentRepository interface {
	ProvisionInvitation(context.Context, string, Account, Invitation, string) (Account, Invitation, error)
	ReissueInvitation(context.Context, string, string, int64, Invitation, string, time.Time) (Account, Invitation, error)
	RevokeInvitation(context.Context, string, string, int64, time.Time) (Invitation, error)
	Invitations(context.Context, time.Time) ([]Invitation, error)
	Accounts(context.Context, string, time.Time) ([]Account, error)
	AcceptInvitation(context.Context, string, string, string, string, time.Time, time.Time) (Session, error)
	PasswordCredential(context.Context, string) (PasswordCredential, error)
	CreatePasswordSession(context.Context, string, int64, string, time.Time, time.Time) (Session, error)
	SavePasswordReset(context.Context, string, string, int64, time.Time, time.Time, string, int64) (Account, error)
	ResetPassword(context.Context, string, string, time.Time) error
	MutateAccount(context.Context, string, string, string, int64, time.Time) (Account, error)
	ChangeAccountGrant(context.Context, string, string, string, int64, plans.Tier, time.Duration, string, time.Time) (AdminGrant, error)
	AccountActions(context.Context, string) ([]AccountAction, error)
}

type InvitationRequest struct {
	Email          string     `json:"email"`
	Tier           plans.Tier `json:"tier"`
	DurationDays   int        `json:"duration_days"`
	ExpiresInHours int        `json:"expires_in_hours"`
	Delivery       string     `json:"delivery"`
}
type ReissueRequest struct {
	Revision       int64      `json:"revision"`
	Tier           plans.Tier `json:"tier"`
	DurationDays   int        `json:"duration_days"`
	ExpiresInHours int        `json:"expires_in_hours"`
	Delivery       string     `json:"delivery"`
}
type InvitationDelivery struct {
	Account        Account    `json:"account"`
	Invitation     Invitation `json:"invitation"`
	DeliveryStatus string     `json:"delivery_status"`
	AcceptanceURL  string     `json:"acceptance_url,omitempty"`
}
type ResetDelivery struct {
	Account        Account   `json:"account"`
	DeliveryStatus string    `json:"delivery_status"`
	ResetURL       string    `json:"reset_url,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
}

func (s *Service) enrollment() (EnrollmentRepository, error) {
	repo, ok := s.Repository.(EnrollmentRepository)
	if !ok {
		return nil, ErrDeliveryUnavailable
	}
	return repo, nil
}

func NormalizeEmail(value string) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) > 254 || strings.ContainsAny(value, "\r\n") {
		return "", ErrInvalidInput
	}
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value || !strings.Contains(value, "@") {
		return "", ErrInvalidInput
	}
	return strings.ToLower(value), nil
}

func invitationPolicy(tier plans.Tier, days, hours int, delivery string) error {
	if !plans.ValidTier(tier) || days < 1 || days > 365 || hours < 1 || hours > 720 || delivery != "copy" && delivery != "email" {
		return ErrInvalidInput
	}
	return nil
}

func (s *Service) IssueInvitation(ctx context.Context, actor string, request InvitationRequest) (InvitationDelivery, error) {
	return s.issueInvitation(ctx, actor, request, "")
}

func (s *Service) issueInvitation(ctx context.Context, actor string, request InvitationRequest, accessRequestID string) (InvitationDelivery, error) {
	if request.Tier == "" {
		request.Tier = plans.Studio
	}
	email, err := NormalizeEmail(request.Email)
	if err != nil {
		return InvitationDelivery{}, err
	}
	if err = invitationPolicy(request.Tier, request.DurationDays, request.ExpiresInHours, request.Delivery); err != nil {
		return InvitationDelivery{}, err
	}
	if request.Delivery == "email" && s.Delivery == nil {
		return InvitationDelivery{}, ErrDeliveryUnavailable
	}
	repo, err := s.enrollment()
	if err != nil {
		return InvitationDelivery{}, err
	}
	token, err := randomSecret()
	if err != nil {
		return InvitationDelivery{}, err
	}
	identity, err := randomSecret()
	if err != nil {
		return InvitationDelivery{}, err
	}
	now := s.now()
	id := "account-" + HashSecret(identity)[:32]
	account := Account{Principal: Principal{AccountID: id, ListenerID: id, Role: "listener", Handle: "pending-" + HashSecret(identity)[:32]}, Email: email, Status: "pending", Revision: 1, BaseTier: plans.Free, CreatedAt: now}
	invitation := Invitation{ID: "invitation-" + HashSecret(token)[:32], Tier: request.Tier, DurationDays: request.DurationDays, CreatedAt: now, ExpiresAt: now.Add(time.Duration(request.ExpiresInHours) * time.Hour), Revision: 1}
	if accessRequestID == "" {
		account, invitation, err = repo.ProvisionInvitation(ctx, actor, account, invitation, HashSecret(token))
	} else {
		requests, lookupErr := s.accessRequests()
		if lookupErr != nil {
			return InvitationDelivery{}, lookupErr
		}
		account, invitation, err = requests.ProvisionAccessRequestInvitation(ctx, actor, accessRequestID, account, invitation, HashSecret(token))
	}
	if err != nil {
		return InvitationDelivery{}, err
	}
	return s.deliverInvitation(ctx, account, invitation, token, request.Delivery), nil
}

func (s *Service) Reissue(ctx context.Context, actor, id string, request ReissueRequest) (InvitationDelivery, error) {
	if request.Revision < 1 {
		return InvitationDelivery{}, ErrInvalidInput
	}
	if err := invitationPolicy(request.Tier, request.DurationDays, request.ExpiresInHours, request.Delivery); err != nil {
		return InvitationDelivery{}, err
	}
	if request.Delivery == "email" && s.Delivery == nil {
		return InvitationDelivery{}, ErrDeliveryUnavailable
	}
	repo, err := s.enrollment()
	if err != nil {
		return InvitationDelivery{}, err
	}
	token, err := randomSecret()
	if err != nil {
		return InvitationDelivery{}, err
	}
	now := s.now()
	value := Invitation{Tier: request.Tier, DurationDays: request.DurationDays, ExpiresAt: now.Add(time.Duration(request.ExpiresInHours) * time.Hour)}
	account, invitation, err := repo.ReissueInvitation(ctx, actor, id, request.Revision, value, HashSecret(token), now)
	if err != nil {
		return InvitationDelivery{}, err
	}
	return s.deliverInvitation(ctx, account, invitation, token, request.Delivery), nil
}

func (s *Service) deliverInvitation(ctx context.Context, account Account, invitation Invitation, token, delivery string) InvitationDelivery {
	result := InvitationDelivery{Account: account, Invitation: invitation, DeliveryStatus: "copied"}
	link := s.Origin + "/#invite=" + token
	if delivery == "copy" {
		result.AcceptanceURL = link
		return result
	}
	result.DeliveryStatus = "sent"
	if s.send(ctx, DeliveryMessage{Kind: "invitation", To: account.Email, Link: link, ExpiresAt: invitation.ExpiresAt}) != nil {
		result.DeliveryStatus = "failed"
	}
	return result
}

func (s *Service) send(ctx context.Context, message DeliveryMessage) error {
	if s.Delivery == nil {
		return ErrDeliveryUnavailable
	}
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.Delivery.Send(bounded, message); err != nil {
		return ErrDeliveryFailed
	}
	return nil
}

func (s *Service) sessionSecret() (string, time.Time, time.Time, error) {
	ttl := s.SessionTTL
	if ttl == 0 {
		ttl = DefaultSessionTTL
	}
	if ttl < time.Minute || ttl > 30*24*time.Hour {
		return "", time.Time{}, time.Time{}, fmt.Errorf("invalid session lifetime")
	}
	token, err := randomSecret()
	now := s.now()
	return token, now, now.Add(ttl), err
}
func sessionCookie(token string, session Session, now time.Time) *http.Cookie {
	return &http.Cookie{Name: CookieName, Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(session.ExpiresAt.Sub(now).Seconds()), Expires: session.ExpiresAt}
}

func (s *Service) Accept(ctx context.Context, token, publicHandle, password string) (Session, *http.Cookie, error) {
	if !validSecret(token) {
		return Session{}, nil, ErrUnauthorized
	}
	if !handle.MatchString(publicHandle) {
		return Session{}, nil, ErrInvalidInput
	}
	passwordHash, err := s.hashPassword(ctx, password)
	if err != nil {
		return Session{}, nil, err
	}
	repo, err := s.enrollment()
	if err != nil {
		return Session{}, nil, err
	}
	sessionToken, now, expires, err := s.sessionSecret()
	if err != nil {
		return Session{}, nil, err
	}
	session, err := repo.AcceptInvitation(ctx, HashSecret(token), publicHandle, passwordHash, HashSecret(sessionToken), now, expires)
	if err != nil {
		return Session{}, nil, err
	}
	return session, sessionCookie(sessionToken, session, now), nil
}

func (s *Service) SignIn(ctx context.Context, email, password string) (Session, *http.Cookie, error) {
	canonical, err := NormalizeEmail(email)
	if err != nil {
		canonical = ""
	}
	repo, err := s.enrollment()
	if err != nil {
		return Session{}, nil, err
	}
	credential, lookupErr := repo.PasswordCredential(ctx, canonical)
	if lookupErr != nil && !errors.Is(lookupErr, ErrUnauthorized) {
		return Session{}, nil, lookupErr
	}
	hash := credential.Hash
	if lookupErr != nil || hash == "" {
		hash = dummyPasswordHash
	}
	match, err := s.verifyPassword(ctx, password, hash)
	if err != nil {
		return Session{}, nil, err
	}
	if !match || lookupErr != nil || credential.Hash == "" {
		return Session{}, nil, ErrUnauthorized
	}
	token, now, expires, err := s.sessionSecret()
	if err != nil {
		return Session{}, nil, err
	}
	session, err := repo.CreatePasswordSession(ctx, credential.AccountID, credential.Version, HashSecret(token), now, expires)
	if err != nil {
		return Session{}, nil, err
	}
	return session, sessionCookie(token, session, now), nil
}

// Forgot never returns the recovery secret. The same response is used for
// unknown, pending and suspended accounts; an absent sender is global state.
func (s *Service) Forgot(ctx context.Context, email string) error {
	if s.Delivery == nil {
		return ErrDeliveryUnavailable
	}
	s.initSecurity()
	s.recoveryMu.Lock()
	if s.recoveryClosed {
		s.recoveryMu.Unlock()
		return ErrBusy
	}
	select {
	case s.recoverySlots <- struct{}{}:
	default:
		s.recoveryMu.Unlock()
		return ErrBusy
	}
	s.recoveryWork.Add(1)
	s.recoveryMu.Unlock()
	queued := false
	defer func() {
		if !queued {
			<-s.recoverySlots
			s.recoveryWork.Done()
		}
	}()
	repo, err := s.enrollment()
	if err != nil {
		return err
	}
	canonical, err := NormalizeEmail(email)
	if err != nil {
		return nil
	}
	credential, err := repo.PasswordCredential(ctx, canonical)
	if errors.Is(err, ErrUnauthorized) {
		return nil
	}
	if err != nil {
		return err
	}
	token, err := randomSecret()
	if err != nil {
		return err
	}
	now := s.now()
	expires := now.Add(30 * time.Minute)
	_, err = repo.SavePasswordReset(ctx, HashSecret(token), credential.AccountID, credential.Version, now, expires, "", 0)
	if errors.Is(err, ErrUnauthorized) {
		return nil
	}
	if err != nil {
		return err
	}
	// Deliver asynchronously after persistence. SMTP latency cannot distinguish
	// a known address from an unknown one in this HTTP response. At most two
	// deliveries run; both have a deadline and shutdown cancellation.
	queued = true
	go func() {
		defer func() { <-s.recoverySlots; s.recoveryWork.Done() }()
		_ = s.send(s.recoveryContext, DeliveryMessage{Kind: "password_reset", To: canonical, Link: s.Origin + "/#reset=" + token, ExpiresAt: expires})
	}()
	return nil
}

func (s *Service) IssueReset(ctx context.Context, actor, id string, revision int64, delivery string) (ResetDelivery, error) {
	if revision < 1 || delivery != "copy" && delivery != "email" {
		return ResetDelivery{}, ErrInvalidInput
	}
	if delivery == "email" && s.Delivery == nil {
		return ResetDelivery{}, ErrDeliveryUnavailable
	}
	repo, err := s.enrollment()
	if err != nil {
		return ResetDelivery{}, err
	}
	account, err := s.Repository.Account(ctx, id)
	if err != nil {
		return ResetDelivery{}, err
	}
	if !account.Active || account.Email == "" {
		return ResetDelivery{}, ErrConflict
	}
	token, err := randomSecret()
	if err != nil {
		return ResetDelivery{}, err
	}
	now := s.now()
	expires := now.Add(30 * time.Minute)
	account, err = repo.SavePasswordReset(ctx, HashSecret(token), id, 0, now, expires, actor, revision)
	if err != nil {
		return ResetDelivery{}, err
	}
	result := ResetDelivery{Account: account, DeliveryStatus: "copied", ExpiresAt: expires}
	link := s.Origin + "/#reset=" + token
	if delivery == "copy" {
		result.ResetURL = link
	} else {
		result.DeliveryStatus = "sent"
		if s.send(ctx, DeliveryMessage{Kind: "password_reset", To: account.Email, Link: link, ExpiresAt: expires}) != nil {
			result.DeliveryStatus = "failed"
		}
	}
	return result, nil
}

func (s *Service) Reset(ctx context.Context, token, password string) error {
	if !validSecret(token) {
		return ErrUnauthorized
	}
	hash, err := s.hashPassword(ctx, password)
	if err != nil {
		return err
	}
	repo, err := s.enrollment()
	if err != nil {
		return err
	}
	return repo.ResetPassword(ctx, HashSecret(token), hash, s.now())
}

func (s *Service) ChangeGrant(ctx context.Context, actor, id, action string, revision int64, tier plans.Tier, days int) (AdminGrant, error) {
	if revision < 0 || action != "revoke" && (days < 1 || days > 365) || action == "assign" && !plans.ValidTier(tier) || action != "assign" && action != "extend" && action != "revoke" {
		return AdminGrant{}, ErrInvalidInput
	}
	repo, err := s.enrollment()
	if err != nil {
		return AdminGrant{}, err
	}
	secret, err := randomSecret()
	if err != nil {
		return AdminGrant{}, err
	}
	return repo.ChangeAccountGrant(ctx, actor, id, action, revision, tier, time.Duration(days)*24*time.Hour, "grant-"+HashSecret(secret)[:32], s.now())
}
