package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/providers"
)

func TestRequestReferenceRetainsOnlySafeMetadata(t *testing.T) {
	service, handler := setup(t, providers.DisabledSpeech{})
	var logs bytes.Buffer
	service.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8768/v1/channels/private-station-marker/produce?token=private-query-marker", strings.NewReader(`{"count":1,"private":"private-body-marker"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Cookie", "secret=private-cookie-marker")
	r.Header.Set("Authorization", "Bearer private-authorization-marker")
	r.Header.Set("X-Request-ID", "private-client-reference-marker")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code < 400 {
		t.Fatalf("expected a failed request: %d", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	reference := w.Header().Get("X-Request-ID")
	if reference == "" || body["request_id"] != reference {
		t.Fatalf("error response reference does not match its header: %v", body)
	}
	var event map[string]any
	if err := json.Unmarshal(logs.Bytes(), &event); err != nil {
		t.Fatal(err)
	}
	if event["request_id"] != reference || event["route"] != "POST /v1/channels/{id}/produce" || event["status"] != float64(w.Code) || event["error_code"] != body["error"] {
		t.Fatalf("untraceable request: %v", event)
	}
	for _, secret := range []string{"private-station-marker", "private-query-marker", "private-body-marker", "private-cookie-marker", "private-authorization-marker", "private-client-reference-marker"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("request log contains forbidden input %q", secret)
		}
	}
	next := request(t, handler, "GET", "/health", nil, 200)
	if next.Header().Get("X-Request-ID") == reference {
		t.Fatal("unrelated requests reused one reference")
	}
}

func TestPollingDoesNotProduceInfoAccessLogs(t *testing.T) {
	service, handler := setup(t, providers.DisabledSpeech{})
	var logs bytes.Buffer
	service.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	request(t, handler, "GET", "/health", nil, 200)
	request(t, handler, "GET", "/v1/auth/session", nil, 200)
	if logs.Len() != 0 {
		t.Fatalf("routine polling generated default-level log volume: %s", logs.String())
	}
	request(t, handler, "PATCH", "/v1/listeners/example/preferences", map[string]any{"volume": 0.4}, 200)
	var event map[string]any
	if err := json.Unmarshal(logs.Bytes(), &event); err != nil || event["route"] != "PATCH /v1/listeners/{id}/preferences" || event["level"] != "INFO" {
		t.Fatalf("explicit mutation is missing from diagnostics: %s (%v)", logs.String(), err)
	}
}

type privateFailureText struct{}

func (privateFailureText) Info() providers.Info {
	return providers.Info{Name: "fixture", Model: "private-failure-fixture", Mode: "generated"}
}
func (privateFailureText) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	return nil, errors.New("private-provider-prompt-and-secret-marker")
}

func TestProviderFailureIsCorrelatedWithoutRawErrorText(t *testing.T) {
	service, handler := setup(t, testSpeech{})
	importedShow(t, service, handler)
	service.Producer.Text = privateFailureText{}
	var logs bytes.Buffer
	service.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	report := domain.Article{URL: "https://example.com/story", Publisher: "Example", Title: "A fictional AI research story", Excerpt: "Correction: researchers have canceled the previously announced trial.", PublishedAt: now.Add(-time.Hour)}
	request(t, handler, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{report}}, 200)
	selection := readSelection(t, request(t, handler, "GET", "/v1/listeners/alice/stations/ai-tech/selection", nil, 200).Body.Bytes())
	w := request(t, handler, "POST", "/v1/listeners/alice/stations/ai-tech/prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID}, 500)
	if strings.Contains(logs.String()+w.Body.String(), "private-provider-prompt-and-secret-marker") {
		t.Fatal("private provider failure leaked into diagnostics")
	}
	if !strings.Contains(logs.String(), w.Header().Get("X-Request-ID")) || !strings.Contains(logs.String(), `"error_code":"operation_failed"`) {
		t.Fatalf("sanitized failure lost its request reference: %s", logs.String())
	}
}

type overlongDialogueText struct{}

func (overlongDialogueText) Info() providers.Info {
	return providers.Info{Name: "fixture", Model: "overlong-fixture", Mode: "generated"}
}
func (overlongDialogueText) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	turns := make([]map[string]any, limits.MaxScriptTurns+1)
	for i := range turns {
		turns[i] = map[string]any{"host_id": "private-provider-marker", "kind": "commentary", "text": "private-provider-marker", "source_ids": []string{}}
	}
	return json.Marshal(map[string]any{"turns": turns})
}

func TestRejectedGenerationLogsItsNamedCause(t *testing.T) {
	service, handler := setup(t, testSpeech{})
	importedShow(t, service, handler)
	service.Producer.Text = overlongDialogueText{}
	var logs bytes.Buffer
	service.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	report := domain.Article{URL: "https://example.com/story", Publisher: "Example", Title: "A fictional AI research story", Excerpt: "Correction: researchers have canceled the previously announced trial.", PublishedAt: now.Add(-time.Hour)}
	request(t, handler, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{report}}, 200)
	selection := readSelection(t, request(t, handler, "GET", "/v1/listeners/alice/stations/ai-tech/selection", nil, 200).Body.Bytes())
	w := request(t, handler, "POST", "/v1/listeners/alice/stations/ai-tech/prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID}, 500)
	if !strings.Contains(logs.String(), w.Header().Get("X-Request-ID")) || !strings.Contains(logs.String(), fmt.Sprintf(`"cause":"dialogue needs 2-%d turns"`, limits.MaxScriptTurns)) {
		t.Fatalf("rejected generation lost its cause: %s", logs.String())
	}
	if strings.Contains(logs.String()+w.Body.String(), "private-provider-marker") {
		t.Fatal("generated text leaked into diagnostics")
	}
}

func TestObservedMediaPreservesRangeAndConditionalReads(t *testing.T) {
	s, handler := setup(t, testSpeech{})
	show := importedShow(t, s, handler)
	path := "/v1/segments/" + show.Items[0].SegmentID + "/audio"
	request(t, handler, "POST", path, map[string]any{}, 200)
	full := request(t, handler, "GET", path, nil, 200)
	r := httptest.NewRequest("GET", "http://127.0.0.1:8768"+path, nil)
	r.Header.Set("Range", "bytes=0-15")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusPartialContent || !bytes.Equal(w.Body.Bytes(), full.Body.Bytes()[:16]) || w.Header().Get("Content-Range") == "" {
		t.Fatalf("request diagnostics changed media range delivery: %d %v", w.Code, w.Header())
	}
	r = httptest.NewRequest("GET", "http://127.0.0.1:8768"+path, nil)
	r.Header.Set("If-None-Match", full.Header().Get("ETag"))
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusNotModified || w.Body.Len() != 0 || w.Header().Get("X-Request-ID") == "" {
		t.Fatalf("conditional playback read changed: %d %v", w.Code, w.Header())
	}
}
