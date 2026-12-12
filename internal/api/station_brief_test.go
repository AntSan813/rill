package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestStationBriefVersionedMetadataAndPrivateProjection(t *testing.T) {
	f := invitedFixture(t)
	path := "/v1/channels/" + f.station.ID
	response := secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"settings_version": f.station.SettingsVersion, "brief": "  AI research. No ticket sales.  ", "writing_instructions": " Explain supported context. "}, 200, nil)
	var saved domain.Channel
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Brief != "AI research. No ticket sales." || saved.WritingInstructions != "Explain supported context." || saved.SettingsVersion != f.station.SettingsVersion+1 {
		t.Fatal("brief not saved with metadata version", saved)
	}
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"settings_version": f.station.SettingsVersion, "brief": "stale"}, 409, nil)
	identical := secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"settings_version": saved.SettingsVersion, "brief": saved.Brief, "writing_instructions": saved.WritingInstructions}, 200, nil)
	var same domain.Channel
	json.Unmarshal(identical.Body.Bytes(), &same)
	if same.SettingsVersion != saved.SettingsVersion {
		t.Fatal("identical brief advanced settings")
	}
	updated := secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"settings_version": saved.SettingsVersion, "visibility": "community"}, 200, nil)
	json.Unmarshal(updated.Body.Bytes(), &saved)
	if saved.Brief != "AI research. No ticket sales." || saved.WritingInstructions != "Explain supported context." {
		t.Fatal("omission erased station instructions")
	}
	other := secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil)
	if strings.Contains(other.Body.String(), "ticket sales") || strings.Contains(other.Body.String(), "Explain supported context") {
		t.Fatal("shared station leaked private editorial settings", other.Body.String())
	}
	secureRequest(t, f.handler, f.bobCookie, "PATCH", path, map[string]any{"settings_version": saved.SettingsVersion, "brief": "unauthorized"}, 403, nil)
	clear := secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"settings_version": saved.SettingsVersion, "brief": "", "writing_instructions": ""}, 200, nil)
	saved = domain.Channel{}
	json.Unmarshal(clear.Body.Bytes(), &saved)
	if saved.Brief != "" || saved.WritingInstructions != "" {
		t.Fatal("clearing brief retained text")
	}
	ledger, err := f.server.Store.UsageEvents(context.Background(), now, "")
	if err != nil || len(ledger) != 0 {
		t.Fatal("metadata saves called providers", ledger, err)
	}
}

func TestStationBriefUnicodeLimits(t *testing.T) {
	f := invitedFixture(t)
	path := "/v1/channels/" + f.station.ID
	for _, field := range []string{"brief", "writing_instructions"} {
		secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"settings_version": f.station.SettingsVersion, field: strings.Repeat("🚀", 1001)}, 400, nil)
	}
	result := secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"settings_version": f.station.SettingsVersion, "brief": strings.Repeat("🚀", 1000), "writing_instructions": strings.Repeat("界", 1000)}, 200, nil)
	var saved domain.Channel
	json.Unmarshal(result.Body.Bytes(), &saved)
	if len([]rune(saved.Brief)) != 1000 || len([]rune(saved.WritingInstructions)) != 1000 {
		t.Fatal("valid Unicode brief rejected or truncated")
	}
}

func TestAdministratorStoryJudgeSwitchPreservesFundingAndRejectsStaleEdits(t *testing.T) {
	f := invitedFixture(t)
	admin, err := f.server.Auth.CreateAccount(context.Background(), "judge-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	policy, _ := f.server.Store.ProductionPolicy(context.Background())
	read := secureRequest(t, f.handler, cookie, "GET", "/v1/admin/production", nil, 200, nil)
	if !strings.Contains(read.Body.String(), `"ai_story_judge":true`) {
		t.Fatal("judge default is not on", read.Body.String())
	}
	secureRequest(t, f.handler, f.bobCookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "ai_story_judge": false}, 403, map[string]string{"X-FinalFM-Admin": "true"})
	save := secureRequest(t, f.handler, cookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "ai_story_judge": false}, 200, nil)
	if !strings.Contains(save.Body.String(), `"ai_story_judge":false`) {
		t.Fatal(save.Body.String())
	}
	after, _ := f.server.Store.ProductionPolicy(context.Background())
	if after.StoryJudgeEnabled() || after.Stopped != policy.Stopped || domain.JSONHash(after.Limits) != domain.JSONHash(policy.Limits) || domain.JSONHash(after.OwnerCaps) != domain.JSONHash(policy.OwnerCaps) || domain.JSONHash(after.StationCaps) != domain.JSONHash(policy.StationCaps) {
		t.Fatal("judge switch changed funding or Stop", after)
	}
	secureRequest(t, f.handler, cookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "ai_story_judge": true}, 409, nil)
	secureRequest(t, f.handler, cookie, "PATCH", "/v1/admin/production", map[string]any{"version": after.Version, "stopped": true}, 200, nil)
	after, _ = f.server.Store.ProductionPolicy(context.Background())
	if after.StoryJudgeEnabled() {
		t.Fatal("Stop-only edit cleared disabled judge")
	}
}
