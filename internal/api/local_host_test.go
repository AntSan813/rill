package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/providers"
)

func TestLocalModeHostValidationDefendsAgainstDNSRebinding(t *testing.T) {
	s, _ := setup(t, providers.DisabledSpeech{})
	s.AllowedHosts = []string{"192.168.1.50:8768", "lan-box.local"}
	s.AllowedOrigins = []string{"http://localhost:5173", "http://192.168.1.60:8768"}
	h := s.Handler()

	for _, tc := range []struct {
		name   string
		host   string
		path   string
		status int
	}{
		{name: "localhost with port", host: "localhost:8768", path: "/v1/admin/production", status: http.StatusOK},
		{name: "localhost bare", host: "localhost", path: "/v1/admin/production", status: http.StatusOK},
		{name: "IPv4 loopback", host: "127.0.0.1:8768", path: "/v1/admin/production", status: http.StatusOK},
		{name: "IPv6 loopback with port", host: "[::1]:8768", path: "/v1/admin/production", status: http.StatusOK},
		{name: "IPv6 loopback bare", host: "[::1]", path: "/v1/admin/production", status: http.StatusOK},
		{name: "configured LAN host exact port", host: "192.168.1.50:8768", path: "/v1/admin/production", status: http.StatusOK},
		{name: "configured LAN host wrong port rejected", host: "192.168.1.50:9999", path: "/v1/admin/production", status: http.StatusForbidden},
		{name: "configured LAN hostname any port", host: "lan-box.local:8768", path: "/v1/admin/production", status: http.StatusOK},
		{name: "host derived from AllowedOrigins", host: "192.168.1.60:8768", path: "/v1/admin/production", status: http.StatusOK},
		{name: "rebound attacker domain blocked without Origin", host: "attacker.example:8768", path: "/v1/admin/production", status: http.StatusForbidden},
		{name: "subdomain spoofing localhost blocked", host: "localhost.attacker.example:8768", path: "/v1/admin/production", status: http.StatusForbidden},
		{name: "subdomain spoofing loopback blocked", host: "127.0.0.1.attacker.example:8768", path: "/v1/stories", status: http.StatusForbidden},
		{name: "empty host blocked", host: "", path: "/v1/stories", status: http.StatusForbidden},
		{name: "malformed host blocked", host: "127.0.0.1:8768@evil.example", path: "/v1/stories", status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8768"+tc.path, nil)
			r.Host = tc.host
			r.Header.Set("X-FinalFM-Admin", "true")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("host %q on %s got %d, want %d: %s", tc.host, tc.path, w.Code, tc.status, w.Body.String())
			}
			if tc.status == http.StatusForbidden && !strings.Contains(w.Body.String(), `"host_not_allowed"`) {
				t.Fatalf("expected host_not_allowed error code, got %s", w.Body.String())
			}
		})
	}

	t.Run("invited mode uses configured origin rather than local host filter", func(t *testing.T) {
		invited, _ := setup(t, providers.DisabledSpeech{})
		service, err := auth.New(invited.Store, "https://radio.example")
		if err != nil {
			t.Fatal(err)
		}
		defer service.Close()
		invited.Auth = service
		r := httptest.NewRequest(http.MethodGet, "https://radio.example/health", nil)
		w := httptest.NewRecorder()
		invited.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("invited mode /health got %d: %s", w.Code, w.Body.String())
		}
	})
}
