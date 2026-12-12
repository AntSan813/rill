// Package auth owns application principals and opaque invited-account sessions.
// It has no identity-provider dependency and never accepts prototype identifiers
// as credentials. An operator-issued one-use code is the initial beta adapter.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/plans"
)

const CookieName = "__Host-finalfm-session"
const DefaultSessionTTL = 7 * 24 * time.Hour
const DefaultCodeTTL = 30 * time.Minute

var ErrUnauthorized = errors.New("authentication required")
var ErrAccountNotFound = errors.New("account not found")

type Principal struct {
	AccountID  string `json:"account_id"`
	ListenerID string `json:"listener_id"`
	Role       string `json:"role"`
	Handle     string `json:"handle"`
}

// The operator role is created only by the protected Unix listener. Keep its
// distinct attribution while sharing administrator authorization everywhere.
func (p Principal) IsAdmin() bool { return p.Role == "admin" || p.Role == "operator" }

type Account struct {
	Principal
	CreatedAt   time.Time     `json:"created_at"`
	Active      bool          `json:"active"`
	Email       string        `json:"email,omitempty"`
	Status      string        `json:"status"`
	Revision    int64         `json:"revision"`
	BaseTier    plans.Tier    `json:"base_tier"`
	ActivatedAt *time.Time    `json:"activated_at,omitempty"`
	Grant       *AdminGrant   `json:"grant,omitempty"`
	Access      *plans.Access `json:"access,omitempty"`
}

type Session struct {
	Principal Principal `json:"principal"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Repository makes the session boundary independently testable. A future sign-in
// adapter can create the same server sessions without changing domain ownership.
type Repository interface {
	CreateAccount(context.Context, Account) error
	Account(context.Context, string) (Account, error)
	SaveLoginCode(context.Context, string, string, time.Time, time.Time) error
	ExchangeLoginCode(context.Context, string, string, time.Time, time.Time) (Session, error)
	AuthSession(context.Context, string, time.Time) (Session, error)
	RevokeAuthSession(context.Context, string, time.Time) error
	RevokeAccount(context.Context, string, time.Time) error
}

type Service struct {
	Repository      Repository
	Origin          string
	SessionTTL      time.Duration
	Now             func() time.Time
	Delivery        Delivery
	securityOnce    sync.Once
	passwordSlots   chan struct{}
	recoverySlots   chan struct{}
	recoveryContext context.Context
	recoveryCancel  context.CancelFunc
	recoveryMu      sync.Mutex
	recoveryClosed  bool
	recoveryWork    sync.WaitGroup
	limits          requestLimits

	accessRequestSlots chan struct{}
	accessRequestWork  sync.WaitGroup
	reportNoticeWork   sync.WaitGroup
}

// New requires a single HTTPS origin. TLS may terminate at a trusted reverse
// proxy; forwarded headers do not choose the origin or relax cookie security.
func New(repository Repository, origin string) (*Service, error) {
	if repository == nil {
		return nil, fmt.Errorf("invited mode requires a session repository")
	}
	if err := ValidateOrigin(origin); err != nil {
		return nil, err
	}
	return &Service{Repository: repository, Origin: origin, SessionTTL: DefaultSessionTTL}, nil
}

func ValidateOrigin(origin string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.String() != origin {
		return fmt.Errorf("invited mode requires an exact HTTPS public origin without a path")
	}
	return nil
}

// ValidateMode runs before opening data so an invalid production launch cannot
// create schema/settings or expose the trusted prototype by accident.
func ValidateMode(mode, origin string, production bool) error {
	if mode != "local" && mode != "invited" {
		return fmt.Errorf("access mode must be local or invited")
	}
	if production && mode != "invited" {
		return fmt.Errorf("production requires invited account access")
	}
	if mode == "invited" {
		return ValidateOrigin(origin)
	}
	if origin != "" {
		return fmt.Errorf("a public origin requires invited account access")
	}
	return nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

var listenerID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
var handle = regexp.MustCompile(`^[A-Za-z0-9_-]{1,60}$`)

// CreateAccount is an operator operation, never an unauthenticated HTTP signup.
// A nonempty legacy listener is an explicit, previously verified mapping; no
// existing local identity or history is automatically assigned to an account.
func (s *Service) CreateAccount(ctx context.Context, publicHandle, role, legacyListener string) (Account, error) {
	if !handle.MatchString(publicHandle) || role != "listener" && role != "admin" || legacyListener != "" && (!listenerID.MatchString(legacyListener) || legacyListener == "system") {
		return Account{}, fmt.Errorf("use a public handle of 1–60 letters, numbers, underscores or hyphens, role listener/admin and a verified legacy listener ID when mapping history")
	}
	secret, err := randomSecret()
	if err != nil {
		return Account{}, err
	}
	id := "account-" + HashSecret(secret)[:32]
	listener := id
	if legacyListener != "" {
		listener = legacyListener
	}
	now := s.now()
	account := Account{Principal: Principal{AccountID: id, ListenerID: listener, Role: role, Handle: publicHandle}, Active: true, Status: "active", Revision: 1, BaseTier: plans.Studio, CreatedAt: now, ActivatedAt: &now}
	return account, s.Repository.CreateAccount(ctx, account)
}

// IssueCode returns the secret once. Only its hash reaches the repository.
func (s *Service) IssueCode(ctx context.Context, accountID string, ttl time.Duration) (string, time.Time, error) {
	if ttl < time.Minute || ttl > 24*time.Hour {
		return "", time.Time{}, fmt.Errorf("login code lifetime must be 1 minute–24 hours")
	}
	account, err := s.Repository.Account(ctx, accountID)
	if err != nil {
		return "", time.Time{}, err
	}
	if !account.Active {
		return "", time.Time{}, ErrUnauthorized
	}
	code, err := randomSecret()
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.now()
	expires := now.Add(ttl)
	return code, expires, s.Repository.SaveLoginCode(ctx, HashSecret(code), accountID, now, expires)
}

func (s *Service) Exchange(ctx context.Context, code string) (Session, *http.Cookie, error) {
	if !validSecret(code) {
		return Session{}, nil, ErrUnauthorized
	}
	token, err := randomSecret()
	if err != nil {
		return Session{}, nil, err
	}
	ttl := s.SessionTTL
	if ttl == 0 {
		ttl = DefaultSessionTTL
	}
	if ttl < time.Minute || ttl > 30*24*time.Hour {
		return Session{}, nil, fmt.Errorf("invalid session lifetime")
	}
	now := s.now()
	session, err := s.Repository.ExchangeLoginCode(ctx, HashSecret(code), HashSecret(token), now, now.Add(ttl))
	if err != nil {
		return Session{}, nil, err
	}
	cookie := &http.Cookie{Name: CookieName, Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(ttl.Seconds()), Expires: session.ExpiresAt}
	return session, cookie, nil
}

func (s *Service) Resolve(r *http.Request) (Session, error) {
	cookies := r.CookiesNamed(CookieName)
	if len(cookies) != 1 || !validSecret(cookies[0].Value) {
		return Session{}, ErrUnauthorized
	}
	return s.Repository.AuthSession(r.Context(), HashSecret(cookies[0].Value), s.now())
}

func (s *Service) Logout(r *http.Request) error {
	cookies := r.CookiesNamed(CookieName)
	if len(cookies) == 1 && validSecret(cookies[0].Value) {
		return s.Repository.RevokeAuthSession(r.Context(), HashSecret(cookies[0].Value), s.now())
	}
	return nil
}

func ExpiredCookie() *http.Cookie {
	return &http.Cookie{Name: CookieName, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1, Expires: time.Unix(1, 0).UTC()}
}

func (s *Service) ValidOrigin(r *http.Request) bool {
	values := r.Header.Values("Origin")
	return len(values) == 1 && values[0] == s.Origin
}

func randomSecret() (string, error) {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value[:]), nil
}

func validSecret(value string) bool {
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	return err == nil && len(decoded) == 32 && len(value) == 43 && !strings.ContainsAny(value, "\r\n")
}

func HashSecret(value string) string {
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

type principalKey struct{}

func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, principal)
}

func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}
