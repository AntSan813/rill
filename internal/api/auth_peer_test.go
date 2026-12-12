package api

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/AntSan813/rill/internal/auth"
)

func TestAccountPeerLoopbackClientsHaveIndependentLimits(t *testing.T) {
	for _, socket := range []string{"127.0.0.1:8768", "[::1]:8768"} {
		for _, operation := range []string{"sign-in", "forgot", "reset", "access-request"} {
			t.Run(socket+"/"+operation, func(t *testing.T) {
				service := &auth.Service{}
				t.Cleanup(service.Close)
				request := httptest.NewRequest("POST", "/", nil)
				request.RemoteAddr = socket
				request.Header.Set("X-Real-IP", "192.0.2.1")
				maximum := 60
				if operation == "forgot" || operation == "access-request" {
					maximum = 20
				}
				for i := range maximum {
					if err := service.AllowAttempt(operation, accountPeer(request), fmt.Sprint("identity-", i)); err != nil {
						t.Fatal("first visitor was limited early", err)
					}
				}
				if err := service.AllowAttempt(operation, accountPeer(request), "blocked"); !errors.Is(err, auth.ErrRateLimited) {
					t.Fatal("first visitor did not reach its peer limit", err)
				}
				request.Header.Set("X-Real-IP", "192.0.2.2")
				if err := service.AllowAttempt(operation, accountPeer(request), "second-visitor"); err != nil {
					t.Fatal("another visitor inherited the exhausted proxy peer limit", err)
				}
			})
		}
	}
}

func TestAccountPeerRejectsUntrustedOrAmbiguousHeaders(t *testing.T) {
	for _, fixture := range []struct {
		name, socket, want string
		headers            []string
	}{
		{"non-loopback forgery", "198.51.100.1:8768", "198.51.100.1", []string{"192.0.2.1"}},
		{"non-loopback IPv6 forgery", "[2001:db8::1]:8768", "2001:db8::1", []string{"192.0.2.1"}},
		{"missing", "127.0.0.1:8768", "127.0.0.1", nil},
		{"malformed", "127.0.0.1:8768", "127.0.0.1", []string{"not-an-ip"}},
		{"with port", "127.0.0.1:8768", "127.0.0.1", []string{"192.0.2.1:80"}},
		{"comma-separated", "127.0.0.1:8768", "127.0.0.1", []string{"192.0.2.1, 192.0.2.2"}},
		{"multiple fields", "127.0.0.1:8768", "127.0.0.1", []string{"192.0.2.1", "192.0.2.2"}},
		{"empty extra field", "127.0.0.1:8768", "127.0.0.1", []string{"192.0.2.1", ""}},
		{"valid IPv6", "127.0.0.1:8768", "2001:db8::1", []string{"2001:0db8::1"}},
		{"bare socket", "198.51.100.1", "198.51.100.1", []string{"192.0.2.1"}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			request := httptest.NewRequest("POST", "/", nil)
			request.RemoteAddr = fixture.socket
			for _, value := range fixture.headers {
				request.Header.Add("X-Real-IP", value)
			}
			if got := accountPeer(request); got != fixture.want {
				t.Fatalf("account peer = %q, want %q", got, fixture.want)
			}
		})
	}
}
