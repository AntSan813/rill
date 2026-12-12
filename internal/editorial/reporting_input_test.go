package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func oversizedReporting(prefix string, count int) []domain.Article {
	var reports []domain.Article
	for i := range count {
		reports = append(reports, domain.Article{ID: fmt.Sprintf("%s-%02d", prefix, i), Publisher: "Fictional outlet", Title: fmt.Sprintf("%s report %02d", prefix, i), Excerpt: strings.Repeat("摘", 1000), PublishedAt: time.Unix(int64(i), 0), FullerEvidence: &domain.FullerEvidence{Status: "acquired", SourceID: "fictional-connector", PolicySHA256: domain.SHA256Bytes([]byte("fixture-policy")), Text: strings.Repeat("詳", 12000), TextSHA256: domain.SHA256Bytes([]byte(strings.Repeat("詳", 12000)))}})
	}
	return reports
}

type reportingInputProbe struct {
	requests []providers.JSONRequest
	cite     string
}

func (probe *reportingInputProbe) Info() providers.Info {
	return providers.Info{Name: "fixture", Mode: "generated"}
}

func (probe *reportingInputProbe) GenerateJSON(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	probe.requests = append(probe.requests, request)
	if request.Task == "editorial_review" {
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	brief := request.Input.(providers.Brief)
	id := probe.cite
	if id == "" {
		id = brief.Story.Sources[0].ID
	}
	return json.Marshal(providers.Dialogue{Turns: []domain.Turn{{HostID: brief.Channel.Hosts[0].ID, Kind: "fact", Text: "The fictional report supplies attributed results.", SourceIDs: []string{id}}, {HostID: brief.Channel.Hosts[1].ID, Kind: "question", Text: "What limits do those results establish?"}}})
}

func oversizedWritingBrief() providers.Brief {
	prior := &domain.Segment{Sources: oversizedReporting("previous", 20), Memories: []domain.Memory{{Sources: oversizedReporting("previous-memory", 20)}}}
	prior.ReportingSources = &prior.Sources
	return providers.Brief{Channel: domain.DefaultChannel(), Story: domain.Story{ID: "current", Sources: oversizedReporting("current", 20)}, Previous: prior, Memories: []domain.Memory{{StoryID: "context-1", Sources: oversizedReporting("context-1", 20)}, {StoryID: "context-2", Sources: oversizedReporting("context-2", 20)}}, MaxWords: 450}
}

func writingInputCharacters(brief providers.Brief) int {
	chars := 0
	add := func(reports []domain.Article) {
		for _, report := range reports {
			chars += reportingCharacters(report)
		}
	}
	add(brief.Story.Sources)
	if brief.Previous != nil {
		add(brief.Previous.Sources)
		if brief.Previous.ReportingSources != nil {
			add(*brief.Previous.ReportingSources)
		}
		for _, memory := range brief.Previous.Memories {
			add(memory.Sources)
		}
	}
	for _, memory := range brief.Memories {
		add(memory.Sources)
	}
	return chars
}

func TestWritingEvidenceBudgetReachesWriterAndReviewerWithoutChangingSnapshots(t *testing.T) {
	brief := oversizedWritingBrief()
	before := domain.JSONHash(brief)
	probe := &reportingInputProbe{}
	p := &Producer{Text: probe}
	segment, err := p.write(context.Background(), brief, "bounded-writing", time.Now())
	if err != nil || len(probe.requests) != 2 {
		t.Fatal("bounded writing/review did not complete", err, len(probe.requests))
	}
	submitted := probe.requests[0].Input.(providers.Brief)
	if len(submitted.Story.Sources) != 8 || len(submitted.Previous.Sources) != 2 || len(submitted.Memories[0].Sources) != 1 || len(submitted.Memories[1].Sources) != 1 {
		t.Fatal("writer received unlimited report lists")
	}
	if chars := writingInputCharacters(submitted); chars != WritingEvidenceCharacters {
		t.Fatalf("writer evidence escaped the aggregate budget: %d", chars)
	}
	citable := []string{}
	for _, report := range submitted.Story.Sources {
		citable = append(citable, report.ID)
	}
	for _, memory := range submitted.Memories {
		citable = append(citable, memory.Sources[0].ID)
	}
	var schema struct {
		Properties struct {
			Turns struct {
				Items struct {
					Properties struct {
						SourceIDs struct {
							Items struct {
								Enum []string `json:"enum"`
							} `json:"items"`
						} `json:"source_ids"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"turns"`
		} `json:"properties"`
	}
	if json.Unmarshal(probe.requests[0].Schema, &schema) != nil || !reflect.DeepEqual(schema.Properties.Turns.Items.Properties.SourceIDs.Items.Enum, citable) {
		t.Fatal("writer schema does not limit citations to the submitted reports", schema.Properties.Turns.Items.Properties.SourceIDs.Items.Enum)
	}
	var expected any
	_ = json.Unmarshal(dialogueJSON(t, submitted), &expected)
	if !reflect.DeepEqual(probe.requests[1].Input.(map[string]any)["brief"], reviewEvidence(expected)) {
		t.Fatal("reviewer received different or unbounded evidence")
	}
	for _, report := range submitted.Story.Sources {
		if report.Excerpt != strings.Repeat("摘", 1000) || utf8.RuneCountInString(report.FullerEvidence.Text) != 3000 || !report.FullerEvidence.Truncated {
			t.Fatal("writer lost excerpt or projected body", report.ID)
		}
		if capture := report.FullerEvidence; capture.SourceID != "" || capture.PolicySHA256 != "" || capture.TextSHA256 != "" {
			t.Fatal("writer received capture provenance that looks citable", report.ID)
		}
	}
	if domain.JSONHash(brief) != before || len(segment.Sources) != 60 || utf8.RuneCountInString(segment.Sources[0].FullerEvidence.Text) != 12000 || segment.Sources[0].FullerEvidence.SourceID != "fictional-connector" {
		t.Fatal("prompt projection modified the complete publication evidence")
	}
	t.Logf("article text: original %d characters, writer/reviewer %d each", writingInputCharacters(brief), writingInputCharacters(submitted))
}

func TestWritingRejectsCitationsToEvidenceOutsideSubmittedBudget(t *testing.T) {
	for _, scenario := range []struct{ cite, cause string }{
		{"current-00", "dialogue cites an unknown source (it appears nowhere in the input)"},
		{"fictional-connector", "dialogue cites an unknown source (it appears nowhere in the input)"},
		{"current", "dialogue cites an unknown source (it matches input field story.id)"},
		{"previous-19", "dialogue cites an unknown source (it matches input field previous_coverage.sources.id)"},
	} {
		probe := &reportingInputProbe{cite: scenario.cite}
		p := &Producer{Text: probe}
		_, err := p.write(context.Background(), oversizedWritingBrief(), "bounded-citations", time.Now())
		var rejection providers.Rejection
		if !errors.As(err, &rejection) || string(rejection) != scenario.cause {
			t.Fatalf("citing %s: got %v, want cause %q", scenario.cite, err, scenario.cause)
		}
		if len(probe.requests) != 1 {
			t.Fatal("unsupported citation reached paid review")
		}
	}
}

func TestEvidenceBodyBudgetRedistributesUnusedShortShare(t *testing.T) {
	reports := oversizedReporting("fair", 3)
	reports[0].FullerEvidence.Text = "Short detail"
	bounded := boundedEvidenceReports(reports, 4, StoryJudgeEvidenceCharacters)
	if len(bounded) != 3 || bounded[2].FullerEvidence.Text != "Short detail" {
		t.Fatal("short evidence was needlessly clipped")
	}
	total, bodies := 0, []int{}
	for _, report := range bounded {
		total += reportingCharacters(report)
		if report.ID != "fair-00" {
			bodies = append(bodies, utf8.RuneCountInString(report.FullerEvidence.Text))
		}
	}
	if total != StoryJudgeEvidenceCharacters || bodies[0] != 6494 || bodies[1] != 6494 {
		t.Fatal("short body stranded text budget instead of sharing it", total, bodies)
	}
}

func TestEvidenceReportsPreferInformativeAtSamePublicationTime(t *testing.T) {
	reports := oversizedReporting("informative", 5)
	for i := range reports {
		reports[i].PublishedAt = time.Unix(0, 0)
		reports[i].FullerEvidence.Text = strings.Repeat("detail ", (i+1)*100)
	}
	bounded := boundedEvidenceReports(reports, StoryJudgeReportLimit, StoryJudgeEvidenceCharacters)
	if len(bounded) != 4 || bounded[0].ID != "informative-04" || bounded[3].ID != "informative-01" {
		t.Fatal("equal-time reporting did not prioritize useful available text")
	}
}

func TestEvidenceBudgetRetainsFullerTextForMaxLengthExcerpts(t *testing.T) {
	reports := oversizedReporting("long-feed", 10)
	for i := range reports {
		reports[i].Excerpt = strings.Repeat("摘", 4000)
	}
	for _, scenario := range []struct {
		name                string
		reports, characters int
	}{
		{"judge", StoryJudgeReportLimit, StoryJudgeEvidenceCharacters},
		{"writer current", 8, writingCurrentCharacters},
		{"writer previous", 2, writingPriorCharacters},
		{"writer memory", 1, writingMemoryCharacters},
		{"grouped history", 1, (WritingEvidenceCharacters - writingCurrentCharacters) / 6},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			bounded := boundedEvidenceReports(reports, scenario.reports, scenario.characters)
			if len(bounded) == 0 {
				t.Fatal("input budget removed all reporting")
			}
			total := 0
			for _, report := range bounded {
				if report.Excerpt != strings.Repeat("摘", 4000) || utf8.RuneCountInString(report.FullerEvidence.Text) < minimumBodyCharacters {
					t.Fatal("long feed excerpt displaced acquired article detail", report.ID, utf8.RuneCountInString(report.FullerEvidence.Text))
				}
				total += reportingCharacters(report)
			}
			if total > scenario.characters {
				t.Fatal("body reservation escaped input budget", total)
			}
		})
	}
}
