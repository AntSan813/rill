package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthcheckURLNormalization(t *testing.T) {
	for _, tc := range []struct {
		addr string
		want string
		fail bool
	}{
		{addr: "127.0.0.1:8768", want: "http://127.0.0.1:8768/health"},
		{addr: "0.0.0.0:8768", want: "http://127.0.0.1:8768/health"},
		{addr: ":8768", want: "http://127.0.0.1:8768/health"},
		{addr: "[::]:8768", want: "http://127.0.0.1:8768/health"},
		{addr: "[::1]:8768", want: "http://[::1]:8768/health"},
		{addr: "localhost:9000", want: "http://localhost:9000/health"},
		{addr: "missing-port", fail: true},
	} {
		got, err := healthcheckURL(tc.addr)
		if tc.fail {
			if err == nil {
				t.Fatalf("addr %q: expected error, got %q", tc.addr, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("addr %q: got %q (%v), want %q", tc.addr, got, err, tc.want)
		}
	}
}

func TestCheckHealthResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		wantOK bool
	}{
		{name: "ok", status: http.StatusOK, body: `{"status":"ok"}`, wantOK: true},
		{name: "non-200", status: http.StatusServiceUnavailable, body: `{"status":"ok"}`, wantOK: false},
		{name: "wrong status field", status: http.StatusOK, body: `{"status":"degraded"}`, wantOK: false},
		{name: "malformed json", status: http.StatusOK, body: `ok`, wantOK: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/health" {
					t.Errorf("unexpected path %q", r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			err := checkHealth(context.Background(), srv.Client(), srv.URL+"/health")
			if tc.wantOK && err != nil {
				t.Fatalf("expected healthy, got error: %v", err)
			}
			if !tc.wantOK && err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestRunHealthcheckEndToEnd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	if code := runHealthcheck(addr); code != 0 {
		t.Fatalf("expected exit code 0 for healthy server, got %d", code)
	}
	srv.Close()
	if code := runHealthcheck(addr); code != 1 {
		t.Fatalf("expected exit code 1 for closed server, got %d", code)
	}
}
