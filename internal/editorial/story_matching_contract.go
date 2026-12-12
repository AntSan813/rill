package editorial

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

const StoryMatchingPromptVersion = "story-matching-v2"

const StoryMatchingInstructions = `Relations between the new item and an earlier item:
- same_event: both report the same real-world happening: the same actor doing the same thing on the same occasion. Other outlets' reports, rewrites, explainers, fact-checks, round-ups of reactions, and analysis, opinion or podcast pieces about that happening all count. New facts about the same happening (a revised toll, more detail, an official confirmation) are still the same event.
- same_storyline: a different happening in the same continuing saga: a new action, statement, ruling, vote, filing, arrest, appeal, resignation, response by a named party, poll, or a later stage (the next debate, the next day's strikes). For example, an incident, then an arrest, then an appeal are three happenings in one storyline.
- unrelated: anything else, including items that only share a topic, company, person, place or date.

Boundary rules:
- A company's run of launch posts is one happening per launch: posts about the same launch are the same event; a different launch by the same company is the same storyline.
- A new action is a new happening in the storyline; new facts about the same happening are the same event.
- An analysis or podcast piece about a happening is coverage of that happening, so it is the same event.

Return, for each earlier item (keyed by its id):
- relation: same_event, same_storyline or unrelated.
- p_same_event: your calibrated probability (0 to 1) that the new item reports the same event as that earlier item. Use the full range; 0.5 means a genuine coin flip.
Also return:
- new_facts: true only if the new item adds a material new fact to the happening it shares with an earlier item (new numbers, outcomes, official confirmation or denial, newly named parties); false for restatements, other outlets' rewrites, analysis or wording changes, and false when no earlier item reports the same event.
- reason: one short sentence.`

const matchingTimeLayout = "2006-01-02T15:04Z"

type matchingItem struct {
	ID          string `json:"id,omitempty"`
	Publisher   string `json:"publisher"`
	PublishedAt string `json:"published_at"`
	Title       string `json:"title"`
	Excerpt     string `json:"excerpt"`
}

type matchingState struct {
	NewItem      matchingItem   `json:"new_item"`
	EarlierItems []matchingItem `json:"earlier_items"`
}

type matchingAnswer struct {
	Candidates []domain.StoryMatchCandidate
	NewFacts   bool
	Reason     string
}

func matchingText(text string, limit int) string {
	runes := []rune(text)
	return string(runes[:min(len(runes), limit)])
}

func matchingArticle(article domain.Article) matchingItem {
	return matchingItem{Publisher: article.Publisher, PublishedAt: article.PublishedAt.UTC().Format(matchingTimeLayout), Title: article.Title, Excerpt: matchingText(article.Excerpt, domain.StoryMatchExcerptLimit)}
}

// The caller supplies the shortlist order so candidate aliases remain stable.
func buildMatchingState(article domain.Article, stories []domain.Story) (matchingState, []domain.StoryMatchCandidate) {
	state := matchingState{NewItem: matchingArticle(article), EarlierItems: make([]matchingItem, 0, len(stories))}
	candidates := make([]domain.StoryMatchCandidate, 0, len(stories))
	for i, story := range stories {
		var representative *domain.Article
		bestSimilarity := -1.0
		for j := range story.Sources {
			report := &story.Sources[j]
			if report.AcquisitionScope != article.AcquisitionScope {
				continue
			}
			similarity := curation.Similarity(article.Title, report.Title)
			if representative == nil || similarity > bestSimilarity || similarity == bestSimilarity && (report.PublishedAt.After(representative.PublishedAt) || report.PublishedAt.Equal(representative.PublishedAt) && report.ID < representative.ID) {
				representative, bestSimilarity = report, similarity
			}
		}
		candidate := domain.StoryMatchCandidate{StoryID: story.ID}
		item := matchingItem{Title: story.Title, Excerpt: matchingText(story.Summary, domain.StoryMatchExcerptLimit), PublishedAt: story.LatestPublishedAt.UTC().Format(matchingTimeLayout)}
		if representative != nil {
			item = matchingArticle(*representative)
			candidate.ReportID = representative.ID
		}
		item.ID = fmt.Sprintf("C%d", i+1)
		state.EarlierItems = append(state.EarlierItems, item)
		candidates = append(candidates, candidate)
	}
	return state, candidates
}

func matchingSchema(n int) json.RawMessage {
	keys := make([]string, 0, n)
	candidates := make(map[string]any, n)
	for i := range n {
		key := fmt.Sprintf("C%d", i+1)
		keys = append(keys, key)
		candidates[key] = map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"relation", "p_same_event"},
			"properties": map[string]any{
				"relation":     map[string]any{"type": "string", "enum": []string{domain.RelationSameEvent, domain.RelationSameStoryline, domain.RelationUnrelated}},
				"p_same_event": map[string]any{"type": "number"},
			},
		}
	}
	schema, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"candidates", "new_facts", "reason"},
		"properties": map[string]any{
			"candidates": map[string]any{"type": "object", "additionalProperties": false, "required": keys, "properties": candidates},
			"new_facts":  map[string]any{"type": "boolean"},
			"reason":     map[string]any{"type": "string"},
		},
	})
	return schema
}

func parseHaikuMatch(raw json.RawMessage, n int) (matchingAnswer, error) {
	var response struct {
		Candidates map[string]struct {
			Relation   string   `json:"relation"`
			PSameEvent *float64 `json:"p_same_event"`
		} `json:"candidates"`
		NewFacts *bool   `json:"new_facts"`
		Reason   *string `json:"reason"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if n < 1 || decoder.Decode(&response) != nil || decoder.Decode(new(any)) != io.EOF || len(response.Candidates) != n || response.NewFacts == nil || response.Reason == nil {
		return matchingAnswer{}, providers.ErrMalformed
	}
	answer := matchingAnswer{Candidates: make([]domain.StoryMatchCandidate, 0, n), NewFacts: *response.NewFacts, Reason: matchingText(*response.Reason, domain.StoryMatchReasonLimit)}
	for i := range n {
		candidate, ok := response.Candidates[fmt.Sprintf("C%d", i+1)]
		if !ok || !matchingRelation(candidate.Relation) || candidate.PSameEvent == nil || math.IsNaN(*candidate.PSameEvent) || *candidate.PSameEvent < 0 || *candidate.PSameEvent > 1 {
			return matchingAnswer{}, providers.ErrMalformed
		}
		answer.Candidates = append(answer.Candidates, domain.StoryMatchCandidate{Relation: candidate.Relation, PSameEvent: candidate.PSameEvent})
	}
	return answer, nil
}

func matchingRelation(relation string) bool {
	return relation == domain.RelationSameEvent || relation == domain.RelationSameStoryline || relation == domain.RelationUnrelated
}
