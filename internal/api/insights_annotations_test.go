package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func TestInsightAnnotationsAPIAdministratorValidationAndPrivateResponses(t *testing.T) {
	f := invitedFixture(t)
	path := "/v1/admin/insights/annotations"
	window := "?from=2026-10-01T00:00:00Z&to=2026-10-02T00:00:00Z"
	secureRequest(t, f.handler, f.bobCookie, "GET", path+window, nil, 403, nil)
	secureRequest(t, f.handler, f.bobCookie, "POST", path, map[string]string{"kind": "note", "label": "Denied"}, 403, nil)
	admin := auth.Account{Principal: auth.Principal{AccountID: "annotation-admin-account", ListenerID: "annotation-admin-listener", Handle: "annotation-admin", Role: "admin"}, Active: true, BaseTier: plans.Free, CreatedAt: now}
	if err := f.server.Store.CreateAccount(context.Background(), admin); err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	for _, input := range []any{
		map[string]any{"kind": "note", "label": "Test", "extra": true},
		map[string]any{"kind": "brief", "label": "Test"},
		map[string]any{"kind": "note", "label": strings.Repeat("x", 121)},
		map[string]any{"kind": "note", "label": "Test", "ref": strings.Repeat("x", 201)},
		map[string]any{"kind": "note", "label": "Test", "at": "yesterday"},
	} {
		secureRequest(t, f.handler, cookie, "POST", path, input, 400, nil)
	}
	for _, query := range []string{"", "?from=no&to=no", "?from=2026-10-02T00:00:00Z&to=2026-10-01T00:00:00Z", window + "&other=1", window + "&from=2026-10-01T00:00:00Z", "?from=2024-01-01T00:00:00Z&to=2026-01-01T00:00:00Z"} {
		secureRequest(t, f.handler, cookie, "GET", path+query, nil, 400, nil)
	}
	input := map[string]string{"kind": "deploy", "label": "Release 123456789abc", "ref": "release.tar.gz", "at": "2026-10-01T12:00:00Z"}
	first := secureRequest(t, f.handler, cookie, "POST", path, input, 200, nil)
	second := secureRequest(t, f.handler, cookie, "POST", path, input, 200, nil)
	if first.Body.String() != second.Body.String() || first.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("retry or caching contract", first.Body.String(), second.Body.String(), first.Header())
	}
	response := secureRequest(t, f.handler, cookie, "GET", path+window, nil, 200, nil)
	if response.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("annotations cached", response.Header())
	}
	for _, identity := range []string{admin.AccountID, admin.ListenerID, admin.Handle, f.bob.AccountID} {
		if strings.Contains(response.Body.String(), identity) {
			t.Fatal("annotation exposed audit identity", response.Body.String())
		}
	}
	var value struct {
		Annotations []store.InsightAnnotation `json:"annotations"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil || len(value.Annotations) != 1 || value.Annotations[0].Kind != "deploy" {
		t.Fatal("saved annotation missing", response.Body.String(), err)
	}
}

func TestInsightAnnotationsLocalAdminAndOperator(t *testing.T) {
	_, handler := setup(t, providers.DisabledSpeech{})
	path := "/v1/admin/insights/annotations"
	secureRequest(t, handler, nil, "POST", path, map[string]string{"kind": "note", "label": "Local marker"}, 200, map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"})
	_, client, _ := operatorFixture(t)
	marker := operatorRequest(t, client, "POST", path, map[string]string{"kind": "deploy", "label": "Operator release", "ref": "operator.tar.gz"}, 200)
	if strings.Contains(marker.Body.String(), auth.OperatorID) {
		t.Fatal("operator identity exposed", marker.Body.String())
	}
	window := "?from=" + now.Add(-time.Hour).Format(time.RFC3339) + "&to=" + now.Add(time.Hour).Format(time.RFC3339)
	operatorRequest(t, client, "GET", path+window, nil, 200)
}
