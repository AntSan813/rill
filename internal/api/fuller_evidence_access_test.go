package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestFullerEvidenceSourceSettingsRetainOwnerScopeAndVersionChecks(t *testing.T) {
	f := invitedFixture(t)
	body := domain.Source{Name: "Permitted fixture source", Kind: "rss", URL: "https://news.example/feed", Access: "public", Enabled: true, FullerEvidence: &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"*.news.example"}}}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/sources", body, 400, nil)
	body.FullerEvidence.PermissionNote = "PRIVATE PERMISSION BASIS FOR SYNTHETIC FIXTURE"
	body.FullerEvidence.AllowedHosts = []string{" NEWS.example "}
	w := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/sources", body, 200, nil)
	var saved domain.Source
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.FullerEvidence == nil || saved.FullerEvidence.AllowedHosts[0] != "news.example" || !strings.Contains(w.Body.String(), body.FullerEvidence.PermissionNote) {
		t.Fatal("owner source response lost normalized permission configuration", w.Body.String())
	}
	live, err := f.server.Store.Source(context.Background(), saved.ID)
	if err != nil || live.OwnerID != f.alice.ListenerID {
		t.Fatal("opt-in bypassed persisted account ownership", live, err)
	}
	w = secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/sources", nil, 200, nil)
	if strings.Contains(w.Body.String(), saved.ID) || strings.Contains(w.Body.String(), body.FullerEvidence.PermissionNote) {
		t.Fatal("another account read private permission configuration", w.Body.String())
	}
	secureRequest(t, f.handler, f.bobCookie, "PATCH", "/v1/sources/"+saved.ID, saved, 404, nil)
	saved.FullerEvidence.Enabled = false
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/sources/"+saved.ID, saved, 200, nil)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/sources/"+saved.ID, saved, 409, nil)
	current, err := f.server.Store.Source(context.Background(), saved.ID)
	if err != nil || current.FullerEvidence.Enabled || current.Version != live.Version+1 {
		t.Fatal("opt-out did not retain ordinary optimistic versioning", current, err)
	}
}
