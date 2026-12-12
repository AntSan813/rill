package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestExplicitSourceSelectionPreservesCompatibleLegacyConversation(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	sources, _ := stationCatalog(t, s)
	importStationReports(t, s, sources[0], []domain.Article{{URL: "https://example.com/legacy-scope", Publisher: sources[0].Name, Title: "AI research evaluation results released", Excerpt: "The researchers document their evaluation method and the observed limitations.", PublishedAt: now.Add(-time.Hour)}})
	writer := &countingWriter{}
	s.Producer.Text = writer
	firstResponse := preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]any{"count": 1}, 200)
	var first domain.Show
	if err := json.Unmarshal(firstResponse.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	segment, err := s.Store.Segment(context.Background(), first.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	station := s.Producer.SnapshotChannel()
	request(t, h, "PATCH", "/v1/channels/ai-tech/curation", map[string]any{"settings_version": station.SettingsVersion, "topic_ids": station.TopicIDs, "source_ids": []string{sources[0].ID, sources[1].ID}, "curation": station.CurationSettings()}, 200)
	nextResponse := preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]any{"count": 1}, 200)
	var next domain.Show
	if err := json.Unmarshal(nextResponse.Body.Bytes(), &next); err != nil {
		t.Fatal(err)
	}
	if next.Items[0].SegmentID != segment.ID || next.Items[0].Mode != "recap" || writer.calls.Load() != 1 {
		t.Fatal("selecting compatible catalog sources invalidated a reusable legacy conversation")
	}
	reloaded, err := s.Store.Segment(context.Background(), segment.ID)
	if err != nil || domain.JSONHash(reloaded) != domain.JSONHash(segment) {
		t.Fatal("source-selection migration rewrote the immutable segment")
	}
}

type scopedUpdateWriter struct{ forbidden string }

func (p scopedUpdateWriter) Info() providers.Info {
	return providers.Info{Name: "scoped-update-fixture", Mode: "preview"}
}
func (p scopedUpdateWriter) GenerateJSON(ctx context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	brief := r.Input.(providers.Brief)
	if brief.Previous != nil {
		for _, source := range brief.Previous.Sources {
			if source.Publisher == p.forbidden {
				return nil, fmt.Errorf("deselected historical evidence reached the writer")
			}
		}
	}
	return (providers.Preview{}).GenerateJSON(ctx, r)
}

func TestScopedUpdateDoesNotSupplyDeselectedHistoricalEvidenceToWriter(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	sources, topics := stationCatalog(t, s)
	selected, excluded := sources[0], sources[1]
	importStationReports(t, s, selected, []domain.Article{{URL: "https://example.com/scoped-update", Publisher: selected.Name, Title: "AI research benchmark evaluation released", Excerpt: "The paper documents a small evaluation dataset.", PublishedAt: now.Add(-time.Hour)}})
	importStationReports(t, s, excluded, []domain.Article{{URL: "https://example.com/scoped-update-extra", Publisher: excluded.Name, Title: "AI research benchmark evaluation released", Excerpt: "Another report describes a separate deployment experiment.", PublishedAt: now.Add(-time.Hour)}})
	s.Producer.Text = scopedUpdateWriter{forbidden: excluded.Name}
	station := newStation(t, h, "alice", "private", "Scoped update", []string{selected.ID, excluded.ID}, []string{topics["Research"].ID})
	path := "/v1/channels/" + station.ID
	firstResponse := preparedActorRequest(t, s, h, "alice", "POST", path+"/produce", map[string]any{"count": 1}, 200)
	var first domain.Show
	if err := json.Unmarshal(firstResponse.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	station = decodeStation(t, actorRequest(t, h, "alice", "PATCH", path+"/curation", map[string]any{"settings_version": station.SettingsVersion, "topic_ids": station.TopicIDs, "source_ids": []string{selected.ID}, "curation": station.CurationSettings()}, 200))
	importStationReports(t, s, selected, []domain.Article{{URL: "https://example.com/scoped-update", Publisher: selected.Name, Title: "AI research benchmark evaluation released", Excerpt: "Correction: the paper used a larger evaluation dataset and documents the revised sample.", PublishedAt: now.Add(-time.Hour)}})
	nextResponse := preparedActorRequest(t, s, h, "alice", "POST", path+"/produce", map[string]any{"count": 1}, 200)
	var next domain.Show
	if err := json.Unmarshal(nextResponse.Body.Bytes(), &next); err != nil {
		t.Fatal(err)
	}
	if next.Items[0].Mode != "recap" || next.Items[0].SegmentID == first.Items[0].SegmentID {
		t.Fatal("selected meaningful development did not receive a scoped update")
	}
	old, err := s.Store.Segment(context.Background(), first.Items[0].SegmentID)
	if err != nil || len(old.Sources) != 2 {
		t.Fatal("source selection rewrote historical evidence")
	}
	updated, err := s.Store.Segment(context.Background(), next.Items[0].SegmentID)
	if err != nil || updated.Mode != "update" || len(updated.Sources) != 1 || updated.Sources[0].Publisher != selected.Name {
		t.Fatal("new update cites deselected evidence")
	}
}
