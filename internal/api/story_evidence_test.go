package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

func TestPublishedSegmentSeparatesReportingForAllRolesWithoutMutatingSnapshot(t *testing.T) {
	report := domain.Article{ID: "report", Publisher: "Reporting outlet", AcquisitionScope: "private-owner", FullerEvidence: &domain.FullerEvidence{SourceID: "private-source", Text: "Published report text"}}
	background := domain.Article{ID: "background", Publisher: "Background outlet", AcquisitionScope: "private-owner", FullerEvidence: &domain.FullerEvidence{SourceID: "background-source", Text: "Published background text"}}
	segment := domain.Segment{Sources: []domain.Article{report, background}, ReportIDs: []string{report.ID}, Memories: []domain.Memory{{AcquisitionScope: "private-owner", StoryID: "earlier-story", Title: "Earlier coverage", Sources: []domain.Article{background}}}, Turns: []domain.Turn{{SourceIDs: []string{background.ID}}}}
	before := domain.JSONHash(segment)
	for _, invited := range []bool{false, true} {
		s := &Server{}
		if invited {
			s.Auth = &auth.Service{}
		}
		got := s.publishedSegment(segment, httptest.NewRequest("GET", "/v1/segments/example", nil))
		if got.ReportingSources == nil || len(*got.ReportingSources) != 1 || (*got.ReportingSources)[0].ID != report.ID || len(got.Sources) != 2 || len(got.Memories) != 1 || got.Memories[0].Sources[0].ID != background.ID {
			t.Fatalf("invited=%v: reporting includes background or lost memory: %+v", invited, got)
		}
		if got.Turns[0].SourceIDs[0] != background.ID || got.Sources[0].FullerEvidence.Text != report.FullerEvidence.Text || got.Memories[0].Sources[0].FullerEvidence.Text != background.FullerEvidence.Text {
			t.Fatal("projection changed citations or published article text")
		}
		if got.Sources[0].Publisher != report.Publisher || got.Sources[1].Publisher != background.Publisher || got.Sources[1].ID != got.Turns[0].SourceIDs[0] {
			t.Fatal("turn citation lost its frozen outlet, including background citations")
		}
		if invited && (got.Sources[0].AcquisitionScope != "" || got.Sources[0].FullerEvidence.SourceID != "" || got.Sources[1].AcquisitionScope != "" || (*got.ReportingSources)[0].AcquisitionScope != "" || (*got.ReportingSources)[0].FullerEvidence.SourceID != "" || got.Memories[0].AcquisitionScope != "" || got.Memories[0].Sources[0].FullerEvidence.SourceID != "") {
			t.Fatal("reporting or background leaked private provenance")
		}
	}
	if domain.JSONHash(segment) != before {
		t.Fatal("reading reporting changed the immutable segment")
	}
}

func TestPublishedSegmentRetainsCopiedCitationPoolAndExplicitEmptyReporting(t *testing.T) {
	segment := domain.Segment{Sources: []domain.Article{{ID: "report"}, {ID: "background", URL: "https://example.com/background"}}, ReportIDs: []string{"report"}, Memories: []domain.Memory{}, Turns: []domain.Turn{{SourceIDs: []string{"background"}}}, SourceReview: "model-reviewed"}
	before := domain.JSONHash(segment)
	s := &Server{}
	got := s.publishedSegment(segment, httptest.NewRequest("GET", "/v1/segments/copied", nil))
	if got.ReportingSources == nil || len(*got.ReportingSources) != 1 || len(got.Sources) != 2 || got.Sources[1].ID != got.Turns[0].SourceIDs[0] || got.Sources[1].URL != segment.Sources[1].URL {
		t.Fatal("copied background citation disappeared or became primary reporting", got)
	}
	if domain.JSONHash(segment) != before {
		t.Fatal("read projection changed the stored copied transcript")
	}
	segment.ReportIDs = []string{"missing"}
	raw, err := json.Marshal(s.publishedSegment(segment, httptest.NewRequest("GET", "/v1/segments/copied", nil)))
	if err != nil || !strings.Contains(string(raw), `"reporting_sources":[]`) {
		t.Fatal("empty reporting projection is missing or null", string(raw), err)
	}
}
