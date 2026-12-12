package domain_test

import (
	"github.com/AntSan813/rill/internal/domain"
	"testing"
	"time"
)

func frameTarget(n int) domain.FrameTarget {
	at := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	return domain.FrameTarget{Coverage: domain.CoverageKey{StationID: "station", StoryID: "frame", Development: n}, DevelopmentID: domain.Hash("approved", string(rune(n))), Sequence: n, Frame: domain.StoryFrame{ID: "frame", StationID: "station", Question: "Which misuse controls differ?", Members: []domain.FrameMember{{StoryID: "A", Development: 1, EvidenceRevision: 1, ReportIDs: []string{"reportA"}, Relationship: "specified controls"}}}, PromisedPoints: []string{"current-answer"}, OrientationPoints: []string{"original-question"}, EvidenceHash: "evidence", ApprovedAt: at}
}
func explanations(target domain.FrameTarget, baselines ...domain.FrameTarget) (domain.FrameExplanation, *domain.FrameExplanation) {
	full := domain.FrameExplanation{Kind: domain.ExplanationFull, DeliveredPoints: []string{"current-answer", "original-question"}}
	follow := domain.FrameExplanation{Kind: domain.ExplanationFollowUp, DeliveredPoints: []string{"current-answer"}}
	for _, b := range baselines {
		follow.Baselines = append(follow.Baselines, domain.FrameBaseline{Coverage: b.Coverage, Sequence: b.Sequence, ProvedPoints: []string{"original-question"}})
	}
	return full, &follow
}
func TestStorylineChronologyComparison(t *testing.T) {
	current := frameTarget(1)
	current.Frame.Members = append(current.Frame.Members, domain.FrameMember{StoryID: "B", Development: 1, EvidenceRevision: 1, ReportIDs: []string{"reportB"}, Relationship: "comparable specified controls"})
	if err := current.Validate(); err != nil {
		t.Fatal(err)
	}
	unrelated := domain.FrameMember{StoryID: "pricing", Development: 1, EvidenceRevision: 1, ReportIDs: []string{"price"}}
	current.Frame.Members = append(current.Frame.Members, unrelated)
	if current.Validate() == nil {
		t.Fatal("company overlap without a supported relationship grouped pricing")
	}
	current.Frame.Members[2].Relationship = "asserted comparison"
	current.Frame.Members[2].AcquisitionScope = "another-owner"
	if current.Validate() == nil {
		t.Fatal("cross-scope composition accepted")
	}
}
func TestStorylineChronologyStatementResponse(t *testing.T) {
	d1, d2 := frameTarget(1), frameTarget(2)
	full, follow := explanations(d2, d1)
	for _, tc := range []struct {
		name  string
		heard map[string]bool
		kind  string
	}{{"heard finding", map[string]bool{d1.Coverage.ID(): true}, domain.ExplanationFollowUp}, {"unheard", nil, domain.ExplanationFull}, {"another station", map[string]bool{(domain.CoverageKey{StationID: "other", StoryID: "frame", Development: d1.Coverage.Development}).ID(): true}, domain.ExplanationFull}, {"old event", map[string]bool{(domain.CoverageKey{StationID: "station", StoryID: "A", Development: 1}).ID(): true}, domain.ExplanationFull}} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := domain.SelectFrameExplanation(d2, full, follow, tc.heard)
			if err != nil || v.Kind != tc.kind {
				t.Fatalf("%+v %v", v, err)
			}
		})
	}
	follow.DeliveredPoints = nil
	if v, err := domain.SelectFrameExplanation(d2, full, follow, map[string]bool{d1.Coverage.ID(): true}); err != nil || v.Kind != domain.ExplanationFull {
		t.Fatal("missing response points were silently omitted")
	}
}
func TestStorylineChronologyCorroboration(t *testing.T) {
	d1 := frameTarget(1)
	corroborated := d1
	corroborated.EvidenceHash = "new-paraphrase"
	corroborated.Frame.Members = append([]domain.FrameMember{}, d1.Frame.Members...)
	corroborated.Frame.Members[0].EvidenceRevision = 2
	if d1.Coverage.ID() != corroborated.Coverage.ID() || !d1.ApprovedAt.Equal(corroborated.ApprovedAt) {
		t.Fatal("corroboration changed development or age")
	}
	full, _ := explanations(d1)
	if domain.FramePreparationKey(d1, full, "settings", "cast", "provider") == domain.FramePreparationKey(corroborated, full, "settings", "cast", "provider") {
		t.Fatal("exact evidence omitted from preparation identity")
	}
	if d1.Coverage.ID() == (domain.CoverageKey{StationID: "station", StoryID: "A", Development: 1}).ID() {
		t.Fatal("legacy event hearing became frame hearing")
	}
}
func TestStorylineChronologyLateEvidenceAndMissedVersions(t *testing.T) {
	d1, d2, d3, d5 := frameTarget(1), frameTarget(2), frameTarget(3), frameTarget(5)
	full2, follow2 := explanations(d2, d1)
	activeKey := domain.FramePreparationKey(d2, *follow2, "settings", "cast", "provider")
	full5, follow5 := explanations(d5, d1, d2, d3)
	v, err := domain.SelectFrameExplanation(d5, full5, follow5, map[string]bool{d1.Coverage.ID(): true})
	if err != nil || v.Kind != domain.ExplanationFollowUp {
		t.Fatal("missed intermediate targets prevented contextual follow-up")
	}
	b, err := domain.SelectFrameExplanation(d2, full2, follow2, nil)
	if err != nil || b.Kind != domain.ExplanationFull {
		t.Fatal("generated, partial or skipped D1 granted baseline")
	}
	if activeKey != domain.FramePreparationKey(d2, *follow2, "settings", "cast", "provider") || d2.Coverage.ID() == d3.Coverage.ID() {
		t.Fatal("new target mutated active identity")
	}
	if activeKey == domain.FramePreparationKey(d2, full2, "settings", "cast", "provider") {
		t.Fatal("variants share job/audio identity")
	}
	invalid := *follow5
	invalid.Baselines = append([]domain.FrameBaseline{}, follow5.Baselines...)
	invalid.Baselines[0].Coverage.TreatmentEpoch++
	v, err = domain.SelectFrameExplanation(d5, full5, &invalid, map[string]bool{invalid.Baselines[0].Coverage.ID(): true})
	if err != nil || v.Kind != domain.ExplanationFull {
		t.Fatal("unproved treatment accepted as baseline")
	}
}
