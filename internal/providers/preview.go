package providers

import (
	"context"
	"encoding/json"
	"github.com/AntSan813/rill/internal/domain"
	"fmt"
	"strings"
)

type Brief struct {
	RecentFormats []string              `json:"recent_formats,omitempty"`
	Judgment      *domain.StoryJudgment `json:"judgment,omitempty"`
	Channel       domain.Channel        `json:"channel"`
	Story         domain.Story          `json:"story"`
	Mode          string                `json:"coverage_mode"`
	Previous      *domain.Segment       `json:"previous_coverage,omitempty"`
	Memories      []domain.Memory       `json:"related_news"`
	MaxWords      int                   `json:"max_words"`
}
type Dialogue struct {
	FormatReason string        `json:"format_reason,omitempty"`
	Format       string        `json:"format,omitempty"`
	Turns        []domain.Turn `json:"turns"`
}

// Preview is deliberately a source-excerpt script, not an AI dialogue simulation.
type Preview struct{}

func (Preview) Info() Info {
	return Info{Name: "preview", Model: "source-excerpts-v1", Mode: "preview"}
}
func (Preview) GenerateJSON(ctx context.Context, request JSONRequest) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	brief, ok := request.Input.(Brief)
	if request.Task != "dialogue" || !ok || len(brief.Channel.Hosts) < 2 || len(brief.Story.Sources) == 0 {
		return nil, fmt.Errorf("preview supports story dialogue requests only")
	}
	a, b := brief.Channel.Hosts[0].ID, brief.Channel.Hosts[1].ID
	format := brief.Channel.CurationSettings().AllowedFormats[0]
	source := brief.Story.Sources[len(brief.Story.Sources)-1]
	opener := "Here's a story to follow: " + brief.Story.Title
	if brief.Mode == "recap" {
		opener = "A recap of this story: " + brief.Story.Title
	}
	if brief.Mode == "update" {
		opener = "There is additional or revised reporting on this story: " + brief.Story.Title
	}
	excerpt := source.Excerpt
	if excerpt == "" {
		excerpt = source.Title
	}
	tokens := strings.Fields(excerpt)
	if len(tokens) > 90 {
		tokens = tokens[:90]
		excerpt = strings.Join(tokens, " ") + "..."
	}
	turns := []domain.Turn{
		{HostID: a, Kind: "fact", Text: opener, SourceIDs: []string{source.ID}},
		{HostID: b, Kind: "question", Text: "What does the report say?", SourceIDs: []string{}},
		{HostID: a, Kind: "fact", Text: source.Publisher + ", published on " + source.PublishedAt.Format("January 2, 2006") + ", reports: " + excerpt, SourceIDs: []string{source.ID}},
	}
	if len(brief.Memories) > 0 && len(brief.Memories[0].Sources) > 0 {
		memory := brief.Memories[0]
		related := memory.Sources[0]
		turns = append(turns, domain.Turn{HostID: b, Kind: "fact", Text: "For related reading, " + related.Publisher + " reported: " + related.Title, SourceIDs: []string{related.ID}})
	}
	turns = append(turns, domain.Turn{HostID: b, Kind: "question", Text: "What should we look for next?", SourceIDs: []string{}}, domain.Turn{HostID: a, Kind: "commentary", Text: "Further reporting may add context or change the picture. The source links are available alongside this segment.", SourceIDs: []string{}})
	if brief.MaxWords > 0 {
		prefix := source.Publisher + ", published on " + source.PublishedAt.Format("January 2, 2006") + ", reports: "
		fixed := len(strings.Fields(prefix))
		for i, turn := range turns {
			if i != 2 {
				fixed += len(strings.Fields(turn.Text))
			}
		}
		available := brief.MaxWords - fixed
		if available < 1 {
			return nil, fmt.Errorf("preview metadata cannot fit the segment word budget")
		}
		if len(tokens) > available {
			turns[2].Text = prefix + strings.Join(tokens[:available], " ") + "..."
		}
	}
	if format == domain.FormatExplainer || format == domain.FormatQuickTake {
		solo := []domain.Turn{}
		for _, turn := range turns {
			if turn.HostID == a {
				turn.HostID = brief.Channel.Narrator().ID
				solo = append(solo, turn)
			}
		}
		turns = solo
	}
	return json.Marshal(Dialogue{Format: format, Turns: turns})
}
