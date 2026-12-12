package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestStationFormatsAndDepthPersistWithoutProductionOrChangingHistory(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	show := importedShow(t, s, h)
	oldSegment, err := s.Store.Segment(context.Background(), show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	s.Producer.Text = unusedMeteredText{}
	channel := s.Producer.SnapshotChannel()
	policy := channel.CurationSettings()
	policy.AllowedFormats = []string{domain.FormatDiscussion, domain.FormatSolo, domain.FormatCritique}
	policy.PreferredDepth = "deep"
	policy.LongFormSeconds = 540
	body := map[string]any{"settings_version": channel.SettingsVersion, "labels": channel.Labels, "curation": map[string]any{
		"stories_per_show": policy.StoriesPerShow, "max_age_hours": policy.MaxAgeHours, "max_segment_seconds": policy.MaxSegmentSeconds,
		"long_form_seconds": 540, "diversity": policy.Diversity, "allowed_formats": policy.AllowedFormats, "preferred_depth": policy.PreferredDepth,
	}}
	w := request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", body, 200)
	var saved domain.Channel
	if err = json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Curation struct {
			LongFormSeconds int `json:"long_form_seconds"`
		} `json:"curation"`
	}
	if json.Unmarshal(w.Body.Bytes(), &wire) != nil || wire.Curation.LongFormSeconds != 540 {
		t.Fatal("long-form limit did not use the additive curation JSON key", w.Body.String())
	}
	persisted, err := s.Store.Channel(context.Background(), channel.ID)
	if err != nil || saved.SettingsVersion != channel.SettingsVersion+1 || persisted.CurationSettings().PreferredDepth != "deep" || persisted.CurationSettings().LongFormSeconds != 540 || saved.CurationSettings().LongFormSeconds != 540 || len(persisted.CurationSettings().AllowedFormats) != 3 {
		t.Fatal("format/depth save lost version or persistence", persisted, err)
	}
	after, err := s.Store.Segment(context.Background(), oldSegment.ID)
	if err != nil || domain.JSONHash(after) != domain.JSONHash(oldSegment) {
		t.Fatal("save rewrote immutable segment", err)
	}
	active, err := s.Store.LatestShow(context.Background(), channel.ID)
	if err != nil || active.ID != show.ID {
		t.Fatal("save replaced selected playback", err)
	}
	request(t, h, http.MethodGet, "/v1/channels", nil, 200)
	request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", body, 409)
	// An identical presentation save does not consume another settings version.
	body["settings_version"] = saved.SettingsVersion
	w = request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", body, 200)
	var same domain.Channel
	_ = json.Unmarshal(w.Body.Bytes(), &same)
	if same.SettingsVersion != saved.SettingsVersion {
		t.Fatal("identical save advanced version")
	}
}

func TestInvalidStationFormatsAndDepthAreRejectedWithoutProviderCalls(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.Producer.Text = unusedMeteredText{}
	before := s.Producer.SnapshotChannel()
	for _, presentation := range []map[string]any{
		{"allowed_formats": []string{}},
		{"allowed_formats": []string{"three_host"}},
		{"allowed_formats": []string{domain.FormatSolo, domain.FormatSolo}},
		{"preferred_depth": "unbounded"},
		{"long_form_seconds": 59},
		{"long_form_seconds": 901},
	} {
		policy := map[string]any{"stories_per_show": 5, "max_age_hours": 24, "max_segment_seconds": 180, "diversity": "balanced"}
		for key, value := range presentation {
			policy[key] = value
		}
		request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", map[string]any{"settings_version": before.SettingsVersion, "labels": before.Labels, "curation": policy}, 400)
	}
	if domain.JSONHash(before) != domain.JSONHash(s.Producer.SnapshotChannel()) {
		t.Fatal("invalid presentation changed station")
	}
}
