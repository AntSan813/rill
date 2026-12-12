package domain_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
)

func TestCreatorContentWritesOnlyRollbackCompatibleTurns(t *testing.T) {
	for count := limits.MaxGeneratedScriptTurns; count <= limits.MaxScriptTurns+1; count++ {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			content := domain.CreatorContent{Title: "Authored conversation", Turns: make([]domain.Turn, count)}
			for i := range content.Turns {
				content.Turns[i] = domain.Turn{HostID: "mara", Kind: "commentary", Text: "A saved explanation."}
			}
			normalized, err := domain.NormalizeCreatorContent(content)
			if count <= limits.MaxGeneratedScriptTurns {
				if err != nil || len(normalized.Turns) != count {
					t.Fatalf("rollback-compatible content with %d turns rejected: %v", count, err)
				}
			} else if err == nil {
				t.Fatal("authored content exceeded the rollback write limit")
			}
		})
	}
}

func TestCreatorCoverageDevelopmentPreservesGlobalProvenanceAndLegacyFallback(t *testing.T) {
	current := domain.Publication{ID: "mapped", StationID: "station", StoryID: "story", Development: 87, CoverageDevelopment: 1, TreatmentEpoch: 2, FirstEligibleAt: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)}
	for _, next := range []domain.Publication{
		{StationID: "station", StoryID: "story", Development: 87},
		{StationID: "station", StoryID: "story", Development: 88, CoverageDevelopment: 1},
	} {
		style, err := domain.PlanCreatorPublication(&current, next, "style", current.FirstEligibleAt.Add(time.Hour))
		if err != nil || style.Coverage() != current.Coverage() || style.Development != next.Development || !style.FirstEligibleAt.Equal(current.FirstEligibleAt) {
			t.Fatalf("style confused global provenance with station coverage: %+v %v", style, err)
		}
	}
	var old domain.Publication
	if err := json.Unmarshal([]byte(`{"station_id":"station","story_id":"story","development":87}`), &old); err != nil {
		t.Fatal(err)
	}
	style, err := domain.PlanCreatorPublication(&old, domain.Publication{StationID: "station", StoryID: "story", Development: 87}, "style", current.FirstEligibleAt)
	if err != nil || style.CoverageDevelopment != 0 || style.Coverage().Development != 87 {
		t.Fatalf("old publication fallback changed: %+v %v", style, err)
	}
}

func TestCreatorPublicationCoverageAndCorrectionLineage(t *testing.T) {
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	initial := domain.Publication{ID: "one", StationID: "station-a", StoryID: "story", Development: 1, FirstEligibleAt: now.Add(-time.Hour)}
	style, err := domain.PlanCreatorPublication(&initial, domain.Publication{ID: "two", StationID: initial.StationID, StoryID: initial.StoryID, Development: 1, FirstEligibleAt: now}, "style", now)
	if err != nil || style.Coverage() != initial.Coverage() || !style.FirstEligibleAt.Equal(initial.FirstEligibleAt) {
		t.Fatalf("style manufactured coverage/freshness: %+v %v", style, err)
	}
	correction, err := domain.PlanCreatorPublication(&style, domain.Publication{ID: "three", StationID: initial.StationID, StoryID: initial.StoryID, Development: 1, FirstEligibleAt: now}, "correction", now.Add(time.Minute))
	if err != nil || correction.Coverage() != initial.Coverage() || correction.CorrectionReview != "pending" || correction.CorrectionRequestedAt.IsZero() {
		t.Fatalf("owner correction became verified coverage: %+v %v", correction, err)
	}
	styledCorrection, err := domain.PlanCreatorPublication(&correction, domain.Publication{ID: "four", StationID: initial.StationID, StoryID: initial.StoryID, Development: 1}, "style", now.Add(2*time.Minute))
	if err != nil || styledCorrection.CorrectionReview != correction.CorrectionReview || !styledCorrection.CorrectionRequestedAt.Equal(correction.CorrectionRequestedAt) || styledCorrection.Coverage() != correction.Coverage() {
		t.Fatalf("style lost correction lineage: %+v %v", styledCorrection, err)
	}
	treatment, err := domain.PlanCreatorPublication(&styledCorrection, domain.Publication{ID: "five", StationID: initial.StationID, StoryID: initial.StoryID, Development: 1}, "treatment", now.Add(3*time.Minute))
	if err != nil || treatment.TreatmentEpoch != 1 || treatment.Development != 1 || treatment.CorrectionEpoch != 0 || !treatment.FirstEligibleAt.Equal(initial.FirstEligibleAt) {
		t.Fatalf("distinct treatment has wrong lineage: %+v %v", treatment, err)
	}
	other := treatment
	other.StationID = "station-b"
	if other.Coverage() == treatment.Coverage() {
		t.Fatal("coverage is not station-scoped")
	}
}

func TestCreatorReferencePreservesArticleURLAndRejectsCredentialParameters(t *testing.T) {
	valid := "https://news.example/article?id=42&section=technology#evidence"
	if got, err := domain.PublicReferenceURL(valid); err != nil || got != valid {
		t.Fatalf("normal URL changed: %q %v", got, err)
	}
	for _, raw := range []string{"https://user:secret@example.com/article", "https://example.com/article?access_token=private", "https://example.com/article?API-Key=private", "https://example.com/?X-Amz-Signature=secret", "file:///tmp/private", "javascript:alert(1)"} {
		if _, err := domain.PublicReferenceURL(raw); err == nil {
			t.Fatalf("unsafe reference accepted: %s", raw)
		}
	}
}

func TestCreatorPublicationEligibilityAndAccess(t *testing.T) {
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	channel := domain.Channel{ID: "station", OwnerID: "alice", Visibility: "community", PublicationMode: domain.PublicationManual, SourceMode: domain.SourcesOriginalOnly}
	pub := domain.Publication{StationID: channel.ID, Origin: domain.OriginCreator, Audience: "community", FirstEligibleAt: now}
	if !domain.PublicationEligible(channel, pub, now) || !domain.CanReadPublication(channel, pub, "bob", false) {
		t.Fatal("current shared original is not available")
	}
	pub.Audience = "private"
	if domain.CanReadPublication(channel, pub, "bob", false) || !domain.CanReadPublication(channel, pub, "alice", false) {
		t.Fatal("private publication inherited station sharing")
	}
	pub.WithdrawnAt = now
	if domain.PublicationEligible(channel, pub, now) || domain.CanReadPublication(channel, pub, "bob", false) || !domain.CanReadPublication(channel, pub, "alice", false) {
		t.Fatal("withdrawal did not revoke listener access and preserve owner history")
	}
	pub.WithdrawnAt = time.Time{}
	pub.Origin = domain.OriginReported
	if domain.PublicationEligible(channel, pub, now) {
		t.Fatal("original-only admitted reported material")
	}
}
