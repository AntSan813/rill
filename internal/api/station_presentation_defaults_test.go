package api_test

import (
	"reflect"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestNewStationPresentationDefaultsDoNotInheritTemplate(t *testing.T) {
	s, h := setup(t, &catalogSpeech{})
	sources, topics := stationCatalog(t, s)
	s.Producer.Text = unusedMeteredText{}
	template := s.Producer.SnapshotChannel()
	policy := template.CurationSettings()
	policy.AllowedFormats = []string{domain.FormatCritique}
	policy.PreferredDepth = "deep"
	policy.NarratorHostID = template.Hosts[1].ID
	template.Curation = &policy
	s.Producer.SetChannel(template)
	station := newStation(t, h, "alice", "private", "A fresh station", []string{sources[0].ID}, []string{topics["Research"].ID})
	got := station.CurationSettings()
	want := []string{domain.FormatExplainer, domain.FormatDiscussion, domain.FormatQuickTake}
	if !reflect.DeepEqual(got.AllowedFormats, want) || got.PreferredDepth != "auto" || got.NarratorHostID != "" {
		t.Fatalf("new station did not get Slice 1 defaults: %+v", got)
	}
	if domain.JSONHash(s.Producer.SnapshotChannel()) != domain.JSONHash(template) {
		t.Fatal("creation changed the existing template station")
	}
}
