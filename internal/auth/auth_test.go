package auth_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/store"
)

func TestSingleUseCodeSessionsExpiryAndRevocation(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	service, err := auth.New(db, "https://finalfm.example")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	service.Now = func() time.Time { return now }
	account, err := service.CreateAccount(context.Background(), "radio-alice", "listener", "")
	if err != nil || account.ListenerID != account.AccountID || account.AccountID == "radio-alice" {
		t.Fatalf("new identity is not opaque: %+v, %v", account, err)
	}
	code, _, err := service.IssueCode(context.Background(), account.AccountID, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, cookie, err := service.Exchange(context.Background(), code)
			if err == nil {
				successes.Add(1)
				if !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.Name != auth.CookieName || cookie.Value == code || cookie.Domain != "" {
					t.Error("session cookie lost its security or uses the login code")
				}
			} else if !errors.Is(err, auth.ErrUnauthorized) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("one code minted %d sessions", successes.Load())
	}
	code, _, err = service.IssueCode(context.Background(), account.AccountID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if _, _, err = service.Exchange(context.Background(), code); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("expired code was accepted", err)
	}
	code, _, _ = service.IssueCode(context.Background(), account.AccountID, time.Minute)
	session, cookie, err := service.Exchange(context.Background(), code)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "https://finalfm.example/v1/channels", nil)
	r.AddCookie(cookie)
	if actual, err := service.Resolve(r); err != nil || actual.Principal.AccountID != account.AccountID {
		t.Fatal("session failed", actual, err)
	}
	if err := service.Logout(r); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Resolve(r); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("revoked session accepted", err)
	}
	code, _, _ = service.IssueCode(context.Background(), account.AccountID, time.Minute)
	_, cookie, err = service.Exchange(context.Background(), code)
	if err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest("GET", "https://finalfm.example/v1/channels", nil)
	r.AddCookie(cookie)
	unused, _, _ := service.IssueCode(context.Background(), account.AccountID, time.Minute)
	if err := db.RevokeAccount(context.Background(), account.AccountID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Resolve(r); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("revoked account session accepted", err)
	}
	if _, _, err := service.Exchange(context.Background(), unused); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("revoked account code accepted", err)
	}
	// Another account's expiration is enforced by the server clock.
	other, _ := service.CreateAccount(context.Background(), "radio-bob", "listener", "")
	code, _, _ = service.IssueCode(context.Background(), other.AccountID, time.Minute)
	session, cookie, err = service.Exchange(context.Background(), code)
	if err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest("GET", "https://finalfm.example/v1/channels", nil)
	r.AddCookie(cookie)
	now = session.ExpiresAt
	if _, err := service.Resolve(r); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("expired session accepted", err)
	}
}

func TestAccessStartupValidation(t *testing.T) {
	for _, input := range []struct {
		mode, origin string
		production   bool
		valid        bool
	}{
		{"local", "", false, true},
		{"local", "", true, false},
		{"local", "https://finalfm.example", false, false},
		{"invited", "https://finalfm.example", true, true},
		{"invited", "", false, false},
		{"invited", "http://finalfm.example", true, false},
		{"invited", "https://finalfm.example/", false, false},
		{"invited", "https://user:pass@finalfm.example", false, false},
		{"invited", "https://finalfm.example?secret=x", false, false},
		{"unknown", "", false, false},
	} {
		err := auth.ValidateMode(input.mode, input.origin, input.production)
		if (err == nil) != input.valid {
			t.Errorf("startup %+v: %v", input, err)
		}
	}
}
