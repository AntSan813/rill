package curation_test

import (
	"math"
	"testing"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
)

func TestMatchPolicyBoundaries(t *testing.T) {
	for _, test := range []struct {
		name      string
		p         float64
		threshold float64
		want      string
	}{
		{"below shadow", math.Nextafter(domain.StoryMatchShadowThreshold, 0), domain.StoryMatchAttachThreshold, "none"},
		{"at shadow", domain.StoryMatchShadowThreshold, domain.StoryMatchAttachThreshold, "low_confidence"},
		{"below attach", math.Nextafter(domain.StoryMatchAttachThreshold, 0), domain.StoryMatchAttachThreshold, "low_confidence"},
		{"at attach", domain.StoryMatchAttachThreshold, domain.StoryMatchAttachThreshold, "matched"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := curation.MatchStatus(test.p, test.threshold); got != test.want {
				t.Fatalf("MatchStatus(%v, %v) = %q, want %q", test.p, test.threshold, got, test.want)
			}
		})
	}
}

func TestBestMatchUsesFirstMaximumAndSkipsMissingScores(t *testing.T) {
	probability := func(value float64) *float64 { return &value }
	for _, test := range []struct {
		name       string
		candidates []domain.StoryMatchCandidate
		want       int
	}{
		{"empty", nil, -1},
		{"nil scores", []domain.StoryMatchCandidate{{StoryID: "a"}, {StoryID: "b"}}, -1},
		{"first maximum wins ties", []domain.StoryMatchCandidate{{StoryID: "a", PSameEvent: probability(.9)}, {StoryID: "b", PSameEvent: probability(.9)}, {StoryID: "c", PSameEvent: probability(.8)}}, 0},
		{"larger later score wins", []domain.StoryMatchCandidate{{StoryID: "a", PSameEvent: probability(.6)}, {StoryID: "b", PSameEvent: probability(.95)}}, 1},
		{"nil before score", []domain.StoryMatchCandidate{{StoryID: "a"}, {StoryID: "b", PSameEvent: probability(.7)}}, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := curation.BestMatch(test.candidates); got != test.want {
				t.Fatalf("BestMatch() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestSavedMatchUsesConfiguredAndLegacyThresholds(t *testing.T) {
	article := domain.Article{ID: "report", AcquisitionScope: "owner"}
	story := domain.Story{ID: "story", AcquisitionScope: "owner"}
	decision := domain.StoryMatchDecision{ArticleID: article.ID, EvidenceKey: curation.MatchEvidenceKey(article), AcquisitionScope: article.AcquisitionScope, CandidateIDs: []string{story.ID}, StoryID: story.ID, Status: "matched"}
	confidence := math.Nextafter(domain.StoryMatchLegacyAttachThreshold, 0)
	decision.Confidence = &confidence
	if decision.EffectiveThreshold() != domain.StoryMatchLegacyAttachThreshold || curation.SavedMatchIndex(article, []domain.Story{story}, decision) != -1 {
		t.Fatal("legacy receipt did not retain its original attach threshold")
	}
	decision.AttachThreshold = domain.StoryMatchShadowThreshold
	if curation.SavedMatchIndex(article, []domain.Story{story}, decision) != 0 {
		t.Fatal("configured threshold rejected a qualifying saved match")
	}
	decision.AttachThreshold = domain.StoryMatchAttachThreshold
	if curation.SavedMatchIndex(article, []domain.Story{story}, decision) != -1 {
		t.Fatal("saved match below its own attach threshold was accepted")
	}
	decision.AttachThreshold = math.Nextafter(domain.StoryMatchShadowThreshold, 0)
	confidence = 1
	if curation.SavedMatchIndex(article, []domain.Story{story}, decision) != -1 {
		t.Fatal("saved match accepted a configured threshold below the .5 floor")
	}
}
