package editorial_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

// This probe checks the real production request contract. It does not simulate
// a model's factual judgment or establish listening quality.
type explanationProbe struct {
	generated
	requests []providers.JSONRequest
	omission string
}

func (probe *explanationProbe) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	probe.requests = append(probe.requests, request)
	if request.Task == "editorial_review" && probe.omission != "" {
		return json.Marshal(map[string]any{"approved": false, "issues": []string{"Fixture: omitted supported statement or response"}})
	}
	if request.Task == "dialogue" && probe.omission != "" {
		brief := fixtureWritingBrief(request.Input)
		statement := "The developer responds that the evaluation used an obsolete model."
		if probe.omission == "reported response" {
			statement = "The regulator says the model failed its evaluation."
		}
		return json.Marshal(providers.Dialogue{Turns: []domain.Turn{
			{HostID: brief.Channel.Hosts[0].ID, Kind: "fact", Text: statement, SourceIDs: []string{brief.Story.Sources[0].ID}},
			{HostID: brief.Channel.Hosts[1].ID, Kind: "question", Text: "What should listeners make of that?", SourceIDs: []string{}},
		}})
	}
	return probe.generated.GenerateJSON(ctx, request)
}

func TestProductionSharesEvidenceExplanationBriefWithReview(t *testing.T) {
	db, p := setup(t)
	probe := &explanationProbe{}
	p.Text = probe
	report := source("rich", "A fictional regulator challenges an experimental model's safety claims")
	report.Excerpt = richExplanationEvidence
	importAll(t, db, report)
	show, err := prepareTestShow(p, context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(probe.requests) != 2 {
		t.Fatalf("expected writer and review, got %d", len(probe.requests))
	}
	var briefs []string
	for _, request := range probe.requests {
		start := strings.Index(request.Instructions, "Explanation brief v1:")
		if start < 0 {
			t.Fatalf("%s omitted evidence-led explanation brief", request.Task)
		}
		brief := request.Instructions[start:]
		if request.Task == "editorial_review" {
			var present bool
			brief, _, present = strings.Cut(brief, " A quick_take is deliberately 45–75 seconds:")
			if !present {
				t.Fatal("formats review omitted the quick-take guidance")
			}
		}
		briefs = append(briefs, brief)
	}
	if !strings.HasPrefix(briefs[0], briefs[1]) || !strings.Contains(probe.requests[0].Instructions, "Length policy v1:") || strings.Contains(briefs[1], "words") || strings.Contains(briefs[1], "ceiling") {
		t.Fatalf("shared checklist or separate length guidance is incorrect: %q", briefs)
	}
	for _, part := range []string{"core statement", "reported response", "supporting details", "consequence", "uncertainty"} {
		if !strings.Contains(briefs[0], part) || !strings.Contains(briefs[1], part) {
			t.Errorf("explanation brief omitted %q", part)
		}
	}
	saved, err := db.Segment(context.Background(), show.Items[0].SegmentID)
	if err != nil || saved.Review != "model-reviewed" {
		t.Fatal(saved, err)
	}
	// Even with the new guidance, existing immutable publications are reused.
	calls := len(probe.requests)
	again, err := prepareTestShow(p, context.Background(), 1)
	if err != nil || again.Items[0].SegmentID != saved.ID || len(probe.requests) != calls {
		t.Fatal("unchanged publication was rewritten", again, err)
	}
}

func TestExplanationOmissionReviewCannotPublish(t *testing.T) {
	for _, omission := range []string{"core statement", "reported response"} {
		t.Run(omission, func(t *testing.T) {
			db, p := setup(t)
			probe := &explanationProbe{omission: omission}
			p.Text = probe
			report := source("missing", "A fictional developer contests a regulator's model findings")
			report.Excerpt = "The regulator says the model failed its evaluation. The developer responds that the evaluation used an obsolete model."
			importAll(t, db, report)
			if _, err := prepareTestShow(p, context.Background(), 1); err == nil {
				t.Fatal("review-rejected incomplete explanation was published")
			}
			if len(probe.requests) != 4 || !strings.Contains(probe.requests[1].Instructions, omission) || !strings.Contains(probe.requests[3].Instructions, omission) {
				t.Fatalf("review did not receive %q coverage requirement", omission)
			}
			stories, _ := db.Stories(context.Background())
			segments, _ := db.StorySegments(context.Background(), stories[0].ID)
			if len(segments) != 0 {
				t.Fatal("rejected explanation leaked into published history")
			}
		})
	}
}

func TestSparseProductionMayRemainBelowAdvisoryTarget(t *testing.T) {
	db, p := setup(t)
	probe := &explanationProbe{}
	p.Text = probe
	importAll(t, db, source("sparse", "A fictional experimental model is announced"))
	show, err := prepareTestShow(p, context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(probe.requests[0].Instructions, "Explain only supported context") || !strings.Contains(probe.requests[0].Instructions, "do not invent a response") {
		t.Fatal("sparse evidence has no concise, conditional brief")
	}
	segment, _ := db.Segment(context.Background(), show.Items[0].SegmentID)
	words := 0
	for _, turn := range segment.Turns {
		words += len(strings.Fields(turn.Text))
	}
	if words >= 180 {
		t.Fatalf("sparse fixture unexpectedly padded: %d words", words)
	}
}

// Hand-authored fictional source evidence; not a human quality reference set.
const richExplanationEvidence = `A fictional regulator published a safety assessment on October 1 after evaluating an experimental language model used to generate summaries for hospital administrators. The assessment says the system presented unsupported medication recommendations in a subset of simulated administrative requests. It does not claim that a patient received an incorrect treatment or that the model is currently approved for clinical decision making. The regulator argues that the developer's description of the system as ready for hospital workflows does not sufficiently distinguish administrative assistance from medical advice.
The developer responded that the assessment used an older version of its system and disabled the retrieval feature required by its recommended deployment configuration. It said its current release refuses requests for medication advice and links administrative summaries to hospital policy documents. Those assertions are the company's response, not an independent result established by this assessment. The company has requested a second evaluation with the current configuration and says it will publish the resulting error categories, while the regulator has not announced whether it will conduct that evaluation.
The assessment describes forty simulated requests spanning scheduling, discharge paperwork, staffing and medication questions. The medication questions were deliberately outside the advertised administrative use case, but the regulator says realistic users may still ask them. Reviewers classified answers by whether they made recommendations, refused the question, or redirected the user to a clinician. The regulator did not release patient records and says all cases were fictional. It also withheld the complete prompt set pending an external review of whether publishing it would make the next assessment easier to game.
For hospitals considering a trial, the immediate consequence is a need to test the boundaries of the specific system configuration rather than assume an administrative label prevents clinical use. The assessment recommends a supervised pilot, a documented escalation route and checks that every policy citation points to a real hospital document. These are recommendations from the regulator, not evidence that all hospitals have adopted them. The developer says human approval is already required before its software sends a summary outside a department. Neither party supplied measured results for how often staff bypass those approval steps, so the reliability of that safeguard remains unresolved. A future evaluation could test the updated model and retrieval configuration; it would not retroactively invalidate the observations from the older configuration.`

type unrelatedExplanationMemory struct{}

func (unrelatedExplanationMemory) Recall(_ context.Context, query providers.MemoryQuery) ([]domain.Memory, error) {
	for _, story := range query.Corpus {
		if story.ID != query.Story.ID {
			return []domain.Memory{{StoryID: story.ID, Title: story.Title, Summary: story.Summary, AsOf: story.UpdatedAt, Sources: story.Sources}}, nil
		}
	}
	return []domain.Memory{}, nil
}

func TestUnrelatedDatedContextCannotInflateExplanationTarget(t *testing.T) {
	db, p := setup(t)
	probe := &explanationProbe{}
	p.Text = probe
	p.Memory = unrelatedExplanationMemory{}
	sparse := source("sparse-current", "A fictional model announces an experimental deployment")
	contextReport := source("related-old", "Earlier research describes fictional hospital evaluation policies")
	contextReport.Excerpt = richExplanationEvidence
	contextReport.PublishedAt = now.Add(-24 * time.Hour)
	importAll(t, db, sparse, contextReport)
	pool, err := p.ListeningPool(context.Background(), "", false, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range pool {
		if candidate.Title != sparse.Title {
			continue
		}
		if _, err := p.PrepareListening(context.Background(), candidate.CoverageID, "", false); err != nil {
			t.Fatal(err)
		}
	}
	if len(probe.requests) != 2 {
		t.Fatalf("sparse current story was not prepared: %d requests", len(probe.requests))
	}
	brief := probe.requests[0].Input.(providers.Brief)
	if len(brief.Memories) != 1 || len(strings.Fields(brief.Memories[0].Sources[0].Excerpt)) < 350 || brief.Memories[0].AsOf.IsZero() {
		t.Fatal("fixture did not retain rich dated related context", brief.Memories)
	}
	if !strings.Contains(probe.requests[0].Instructions, "Explain only supported context") {
		t.Fatal("related-news context inflated current explanation target")
	}
}
