package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
)

func TestPreviewAndPublisherEditsAreReadOnlyForProviders(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	show := importedShow(t, s, h)
	s.Producer.Text = unusedMeteredText{}
	channel := s.Producer.SnapshotChannel()
	stories, err := s.Store.Stories(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	publisher := stories[0].Sources[0].Publisher
	policy := channel.CurationSettings()
	policy.Sources = []domain.SourcePreference{{Publisher: publisher, Weight: 1.5}}
	request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", map[string]any{"settings_version": channel.SettingsVersion, "labels": channel.Labels, "curation": policy}, 200)
	saved, err := s.Store.Channel(context.Background(), channel.ID)
	if err != nil || len(saved.CurationSettings().Sources) != 1 || saved.CurationSettings().Sources[0].Weight != 1.5 {
		t.Fatal("publisher preference did not persist")
	}
	w := request(t, h, http.MethodGet, "/v1/channels/ai-tech/curation-preview", nil, 200)
	var preview editorial.Preview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if len(preview.Items) == 0 || len(preview.Publishers) == 0 || preview.SettingsVersion != saved.SettingsVersion {
		t.Fatal("missing inspectable decision or catalog")
	}
	if preview.Items[0].Selection.Score.SourcePreference <= 0 {
		t.Fatal("preview omitted source priority")
	}
	active, err := s.Store.LatestShow(context.Background(), channel.ID)
	if err != nil || active.ID != show.ID {
		t.Fatal("preview or preferences replaced the selected show")
	}
	request(t, h, http.MethodGet, "/v1/channels/other/curation-preview", nil, 404)
	for _, sources := range [][]domain.SourcePreference{
		{{Publisher: "Not a known newsroom", Weight: 1.5}},
		{{Publisher: publisher, Weight: 99}},
		{{Publisher: publisher, Weight: 1.5}, {Publisher: publisher, Weight: 0.5}},
	} {
		policy.Sources = sources
		request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", map[string]any{"settings_version": saved.SettingsVersion, "labels": saved.Labels, "curation": policy}, 400)
	}
	if domain.JSONHash(s.Producer.SnapshotChannel()) != domain.JSONHash(saved) {
		t.Fatal("invalid source edit changed preferences")
	}
}
