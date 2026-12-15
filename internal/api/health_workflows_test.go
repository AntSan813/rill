package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/client"
)

type healthWorkflowRuntime struct {
	status workflows.Status
}

func (f healthWorkflowRuntime) Status() workflows.Status { return f.status }
func (healthWorkflowRuntime) Execute(context.Context, string, string, any) (client.WorkflowRun, error) {
	panic("health read must not dispatch a workflow")
}

func healthRequest(handler http.Handler, peer string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8768/health/workflows", nil)
	r.RemoteAddr = peer
	for name, value := range headers {
		r.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestWorkflowHealthReportsConnectionAndOnlyAggregateOperationData(t *testing.T) {
	s, handler := setup(t, testSpeech{})
	s.Auth = &auth.Service{} // Health requires no browser account/session.
	for i, status := range []string{"pending", "running", "waiting", "done", "failed"} {
		createdAt := now.Add(-time.Duration(i+1) * time.Minute)
		_, _, err := s.Store.EnsureWorkflow(context.Background(), domain.WorkflowOperation{
			ID: "private-operation-" + status, Kind: "station_preparation", StationID: "private-station", ResourceID: "private-story",
			Status: status, CreatedAt: createdAt, Deadline: createdAt.Add(workflows.DefaultProductionDeadline), UpdatedAt: now,
			Input: json.RawMessage(`{"evidence":"private-source","prompt":"private-prompt"}`), Result: json.RawMessage(`{"transcript":"private-transcript"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	since := now.Add(-5 * time.Minute)
	for _, status := range []workflows.Status{
		{Enabled: true, Connected: true, Polling: true, ConnectedSince: &since},
		{Enabled: true, Connected: true, Polling: true, ActivitySaturated: true, ConnectedSince: &since},
		{Enabled: true, DisconnectedSince: &since},
		{},
	} {
		s.Workflows = healthWorkflowRuntime{status: status}
		response := healthRequest(handler, "127.0.0.1:8768", nil)
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("local health unavailable or cacheable", response.Code, response.Body.String())
		}
		var decoded struct {
			workflows.Status
			Operations                map[string]int `json:"operations"`
			OldestPendingAgeSeconds   float64        `json:"oldest_pending_age_seconds"`
			OldestRunningAgeSeconds   float64        `json:"oldest_running_age_seconds"`
			OldestWaitingAgeSeconds   float64        `json:"oldest_waiting_age_seconds"`
			ProductionDeadlineSeconds float64        `json:"production_deadline_seconds"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(decoded.Status, status) {
			t.Fatal("readiness did not preserve connection state", decoded.Status, status)
		}
		if !reflect.DeepEqual(decoded.Operations, map[string]int{"pending": 1, "running": 1, "waiting": 1}) || decoded.OldestPendingAgeSeconds != 60 || decoded.OldestRunningAgeSeconds != 120 || decoded.OldestWaitingAgeSeconds != 180 || decoded.ProductionDeadlineSeconds != workflows.DefaultProductionDeadline.Seconds() {
			t.Fatal("health lost literal operation counts or original admission ages", response.Body.String())
		}
		var fields map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &fields); err != nil || len(fields) != 11 {
			t.Fatal("health contract contains unexpected fields", response.Body.String(), err)
		}
		for _, forbidden := range []string{"id", "station_id", "resource_id", "input", "result", "prompt", "transcript", "private-"} {
			if _, present := fields[forbidden]; present || strings.Contains(response.Body.String(), forbidden) {
				t.Fatal("health disclosed private operation data", response.Body.String())
			}
		}
	}
	// The deployment promoter's public liveness contract remains unchanged.
	liveness := request(t, handler, http.MethodGet, "/health", nil, http.StatusOK)
	if strings.TrimSpace(liveness.Body.String()) != `{"status":"ok"}` {
		t.Fatal("workflow readiness changed liveness", liveness.Body.String())
	}
}

func TestWorkflowHealthUsesRuntimeProductionDeadline(t *testing.T) {
	s, handler := setup(t, testSpeech{})
	for _, deadline := range []time.Duration{0, 17 * time.Minute, 8 * time.Hour} {
		t.Run(deadline.String(), func(t *testing.T) {
			runtime := workflows.New(workflows.Config{Enabled: true, ProductionDeadline: deadline}, nil, nil)
			s.Workflows = runtime
			response := healthRequest(handler, "127.0.0.1:8768", nil)
			var decoded struct {
				ProductionDeadlineSeconds float64 `json:"production_deadline_seconds"`
			}
			if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &decoded) != nil {
				t.Fatal("local health unavailable", response.Code, response.Body.String())
			}
			if decoded.ProductionDeadlineSeconds != runtime.ProductionDeadline().Seconds() {
				t.Fatal("health deadline differs from configured production deadline", response.Body.String(), runtime.ProductionDeadline())
			}
		})
	}
}

func TestWorkflowHealthRestrictsSocketPeersAndRejectsReverseProxyRequests(t *testing.T) {
	_, handler := setup(t, testSpeech{})
	for _, fixture := range []struct {
		name, peer string
		headers    map[string]string
		status     int
	}{
		{name: "IPv4 loopback", peer: "127.0.0.1:8768", status: 200},
		{name: "IPv6 loopback", peer: "[::1]:8768", status: 200},
		{name: "IPv4-mapped loopback", peer: "[::ffff:127.0.0.1]:8768", status: 200},
		{name: "external IPv4", peer: "198.51.100.1:8768", status: 403},
		{name: "external IPv6", peer: "[2001:db8::1]:8768", status: 403},
		{name: "missing peer", peer: "", status: 403},
		{name: "nginx external peer", peer: "127.0.0.1:8768", headers: map[string]string{"X-Forwarded-For": "198.51.100.1"}, status: 403},
		{name: "spoofed loopback forwarding", peer: "127.0.0.1:8768", headers: map[string]string{"X-Forwarded-For": "127.0.0.1"}, status: 403},
		{name: "standard forwarding", peer: "127.0.0.1:8768", headers: map[string]string{"Forwarded": "for=198.51.100.1"}, status: 403},
		{name: "real IP", peer: "127.0.0.1:8768", headers: map[string]string{"X-Real-IP": "198.51.100.1"}, status: 403},
		{name: "proxy protocol", peer: "127.0.0.1:8768", headers: map[string]string{"X-Forwarded-Proto": "https"}, status: 403},
		{name: "empty proxy header", peer: "127.0.0.1:8768", headers: map[string]string{"X-Forwarded-For": ""}, status: 403},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			response := healthRequest(handler, fixture.peer, fixture.headers)
			if response.Code != fixture.status {
				t.Fatalf("unexpected access: got %d want %d: %s", response.Code, fixture.status, response.Body.String())
			}
		})
	}
}

func TestWorkflowHealthEmptyAgesAreUnknown(t *testing.T) {
	_, handler := setup(t, testSpeech{})
	response := healthRequest(handler, "127.0.0.1:8768", nil)
	var fields map[string]any
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &fields) != nil {
		t.Fatal(response.Code, response.Body.String())
	}
	for _, name := range []string{"oldest_pending_age_seconds", "oldest_running_age_seconds", "oldest_waiting_age_seconds", "connected_since", "disconnected_since"} {
		if value, present := fields[name]; !present || value != nil {
			t.Fatal("absent observations were inferred or omitted", name, fields)
		}
	}
}
