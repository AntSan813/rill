package domain_test

import (
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestAutomaticCoverageRetainsStationKeyAndAgeOnRecap(t *testing.T) {
	at := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	first := domain.AutomaticCoverage("a", "story", "new", nil, at.Add(-48*time.Hour))
	first.GlobalDevelopment = 87
	style := domain.AutomaticCoverage("a", "story", "recap", &first, at)
	if style.Coverage != first.Coverage || style.CoverageID != first.CoverageID || !style.FirstEligibleAt.Equal(first.FirstEligibleAt) || style.Coverage.Development != 1 {
		t.Fatalf("recap/cast/context rewrite advanced global development: %+v", style)
	}
	update := domain.AutomaticCoverage("a", "story", "update", &first, at)
	if update.Coverage.Development != 2 || update.CoverageID == first.CoverageID || !update.FirstEligibleAt.Equal(at) {
		t.Fatalf("scoped update failed to advance local lineage: %+v", update)
	}
	other := domain.AutomaticCoverage("b", "story", "new", &first, at)
	if other.Coverage.StationID != "b" || other.Coverage.Development != 1 || other.CoverageID == first.CoverageID {
		t.Fatal("station A coverage suppressed station B")
	}
	pub := domain.Publication{ID: "new-treatment", StationID: "a", SegmentID: "exact", StoryID: "story", Development: 1, TreatmentEpoch: 1, FirstEligibleAt: first.FirstEligibleAt, PublishedAt: at}
	creator := domain.CreatorCoverage(pub)
	if !creator.FirstEligibleAt.Equal(first.FirstEligibleAt) || creator.Coverage.TreatmentEpoch != 1 {
		t.Fatal("creator treatment reset reporting age")
	}
}
