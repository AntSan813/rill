package domain_test

import (
	"reflect"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestSegmentReportingSourcesSeparatesBackgroundAndPreservesSnapshot(t *testing.T) {
	report := domain.Article{ID: "report", Publisher: "News", Title: "Current reporting"}
	background := domain.Article{ID: "background", Publisher: "Earlier News", Title: "Earlier reporting"}
	for _, tc := range []struct {
		name      string
		reportIDs []string
		memories  []domain.Memory
		want      []domain.Article
	}{
		{"pinned reports", []string{report.ID}, []domain.Memory{{Sources: []domain.Article{background}}}, []domain.Article{report}},
		{"report also in memory", []string{report.ID}, []domain.Memory{{Sources: []domain.Article{report, background}}}, []domain.Article{report}},
		{"legacy memory exclusion", nil, []domain.Memory{{Sources: []domain.Article{background}}}, []domain.Article{report}},
		{"legacy without memory", nil, nil, []domain.Article{report, background}},
		{"missing pinned report", []string{"missing"}, nil, []domain.Article{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			segment := domain.Segment{Sources: []domain.Article{report, background}, ReportIDs: tc.reportIDs, Memories: tc.memories}
			before := domain.JSONHash(segment)
			got := segment.ReportSources()
			if !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(store.SegmentStorySnapshot(segment).Sources, tc.want) {
				t.Fatalf("reporting and story snapshot disagree: got %+v, want %+v", got, tc.want)
			}
			if len(got) > 0 {
				got[0].Publisher = "Edited read projection"
			}
			if domain.JSONHash(segment) != before {
				t.Fatal("reading reporting changed the immutable segment")
			}
		})
	}
}
