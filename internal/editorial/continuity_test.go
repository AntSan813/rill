package editorial_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestContinuousQueueVisitsEligibleStoriesThenReusesRecordings(t *testing.T) {
	db, p := setup(t)
	ctx := context.Background()
	writer := &generated{}
	p.Text = writer
	importAll(t, db, source("a", "A university robot maps a laboratory"), source("b", "Another compiler measures processor energy"), source("c", "Protein folding research publishes observations"))
	first, err := prepareTestShow(p, ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	excluded := []string{first.Items[0].StoryID, first.Items[1].StoryID}
	next, err := prepareTestShow(p, ctx, 2, excluded)
	if err != nil || len(next.Items) != 1 {
		t.Fatalf("expected remaining story: %+v %v", next, err)
	}
	for _, id := range excluded {
		if next.Items[0].StoryID == id {
			t.Fatal("queue repeated a story before completing the pool")
		}
	}
	excluded = append(excluded, next.Items[0].StoryID)
	calls := writer.calls
	loop, err := prepareTestShow(p, ctx, 2, excluded)
	if err != nil || len(loop.Items) != 2 {
		t.Fatal("exhausted pool did not cycle", err)
	}
	if writer.calls != calls {
		t.Fatal("cycling unchanged stories wrote new recap conversations")
	}
	for _, item := range loop.Items {
		if item.Mode != "recap" || item.Breaking || len(item.BridgeAfter) > 0 {
			t.Fatal("repeat became fresh news or a separate announcement")
		}
	}
}

func spokenWords(turns []domain.Turn) int {
	words := 0
	for _, turn := range turns {
		words += len(strings.Fields(turn.Text))
	}
	return words
}

// overBudgetWriter drafts one word over the ceiling. Asked for a cut, it
// returns the draft unchanged unless shortens is set.
type overBudgetWriter struct {
	calls, reviewedWords int
	shortens             bool
	tasks                []string
}

func (w *overBudgetWriter) Info() providers.Info {
	return providers.Info{Name: "budget-fixture", Mode: "generated"}
}
func (w *overBudgetWriter) GenerateJSON(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	w.calls++
	w.tasks = append(w.tasks, request.Task)
	if request.Task == "editorial_review" {
		w.reviewedWords = spokenWords(request.Input.(map[string]any)["dialogue"].(providers.Dialogue).Turns)
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	if _, drafting := request.Input.(providers.Brief); !drafting {
		var revision struct {
			MaxWords int                `json:"max_words"`
			Draft    providers.Dialogue `json:"draft"`
		}
		raw, _ := json.Marshal(request.Input)
		if json.Unmarshal(raw, &revision) != nil || revision.MaxWords == 0 || len(revision.Draft.Turns) == 0 {
			return nil, fmt.Errorf("cut request lacks the draft or its ceiling")
		}
		cut := revision.Draft
		if w.shortens {
			cut.Turns = append([]domain.Turn(nil), cut.Turns...)
			cut.Turns[1].Text = "A shorter reaction."
		}
		return json.Marshal(cut)
	}
	brief := request.Input.(providers.Brief)
	words := brief.MaxWords
	return json.Marshal(providers.Dialogue{Turns: []domain.Turn{
		{HostID: brief.Channel.Hosts[0].ID, Kind: "fact", Text: strings.Repeat("detail ", words/2), SourceIDs: []string{brief.Story.Sources[0].ID}},
		{HostID: brief.Channel.Hosts[1].ID, Kind: "commentary", Text: strings.Repeat("detail ", words-words/2+1)},
	}})
}
func TestSegmentWordCapRejectsBeforeReviewOrPublication(t *testing.T) {
	db, p := setup(t)
	ctx := context.Background()
	writer := &overBudgetWriter{}
	p.Text = writer
	importAll(t, db, source("a", "A fictional research result"))
	channel := p.SnapshotChannel()
	policy := channel.CurationSettings()
	policy.MaxSegmentSeconds = 60
	channel.Curation = &policy
	p.SetChannel(channel)
	if _, err := prepareTestShow(p, ctx, 1); err == nil || !strings.Contains(err.Error(), "word budget") {
		t.Fatalf("oversized dialogue accepted: %v", err)
	}
	if !reflect.DeepEqual(writer.tasks, []string{"dialogue", "dialogue"}) {
		t.Fatal("an uncut draft needs exactly one cut and no review", writer.tasks)
	}
	if _, err := db.LatestShow(ctx, channel.ID); err == nil {
		t.Fatal("rejected draft was published")
	}
}

func TestOverlongDraftIsCutOnceThenReviewed(t *testing.T) {
	db, p := setup(t)
	ctx := context.Background()
	writer := &overBudgetWriter{shortens: true}
	p.Text = writer
	importAll(t, db, source("a", "A fictional research result"))
	channel := p.SnapshotChannel()
	policy := channel.CurationSettings()
	policy.MaxSegmentSeconds = 60
	channel.Curation = &policy
	p.SetChannel(channel)
	show, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(writer.tasks, []string{"dialogue", "dialogue", "editorial_review"}) {
		t.Fatal("overlong draft was not cut once before review", writer.tasks)
	}
	segment, err := db.Segment(ctx, show.Items[0].SegmentID)
	if err != nil || writer.reviewedWords == 0 || writer.reviewedWords > 150 || spokenWords(segment.Turns) != writer.reviewedWords {
		t.Fatal("the reviewed and published script is not the cut within 150 words", err, writer.reviewedWords)
	}
}

type castSchemaWriter struct {
	generated
	allowed []string
}

func (w *castSchemaWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	if request.Task == "dialogue" {
		var schema struct {
			Properties struct {
				Turns struct {
					Items struct {
						Properties struct {
							HostID struct {
								Enum []string `json:"enum"`
							} `json:"host_id"`
						} `json:"properties"`
					} `json:"items"`
				} `json:"turns"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(request.Schema, &schema); err != nil {
			return nil, err
		}
		w.allowed = schema.Properties.Turns.Items.Properties.HostID.Enum
	}
	return w.generated.GenerateJSON(ctx, request)
}

func TestDialogueConstrainsProviderToSavedCastIDs(t *testing.T) {
	db, p := setup(t)
	writer := &castSchemaWriter{}
	p.Text = writer
	channel := p.SnapshotChannel()
	channel.Hosts[0].ID = "custom-anchor"
	channel.Hosts[1].ID = "custom-cohost"
	p.SetChannel(channel)
	importAll(t, db, source("a", "A fictional research result"))
	if _, err := prepareTestShow(p, context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(writer.allowed, []string{"custom-anchor", "custom-cohost"}) {
		t.Fatalf("provider can choose display names or an obsolete cast: %v", writer.allowed)
	}
}

func TestOneMinuteCapCanPublishAFullFeedExcerptPreview(t *testing.T) {
	db, p := setup(t)
	p.Text = providers.Preview{}
	channel := p.SnapshotChannel()
	policy := channel.CurationSettings()
	policy.MaxSegmentSeconds = 60
	channel.Curation = &policy
	p.SetChannel(channel)
	report := source("a", "A research team measures the tradeoffs of a new experimental model")
	report.Excerpt = strings.Repeat("Measured results with limitations. ", 100)
	importAll(t, db, report)
	show, err := prepareTestShow(p, context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	segment, err := db.Segment(context.Background(), show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	words := 0
	for _, turn := range segment.Turns {
		words += len(strings.Fields(turn.Text))
	}
	if words > 150 || segment.Review != "source-excerpt-preview" || !strings.Contains(segment.Turns[2].Text, "Measured results") {
		t.Fatalf("preview lost disclosure, evidence or cap: %+v", segment)
	}
}
