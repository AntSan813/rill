package editorial

import (
	"context"
	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"sort"
	"strings"
	"time"
)

type StoryReader interface {
	Stories(context.Context) ([]domain.Story, error)
}
type LocalMemory struct{ Reader StoryReader }

func (m LocalMemory) Recall(ctx context.Context, query providers.MemoryQuery) ([]domain.Memory, error) {
	all := query.Corpus
	if all == nil {
		var err error
		all, err = m.Reader.Stories(ctx)
		if err != nil {
			return nil, err
		}
		// An unscoped legacy query can only recall shared catalog evidence.
		catalog := []domain.Story{}
		for _, story := range all {
			if domain.ReportingUsable(story, "") {
				catalog = append(catalog, story)
			}
		}
		all = catalog
	}
	type scored struct {
		memory domain.Memory
		score  float64
	}
	candidates := []scored{}
	for _, story := range all {
		if !domain.SharedReporting(story) {
			continue
		}
		if story.ID == query.Story.ID || story.UpdatedAt.After(query.At) || story.LatestPublishedAt.After(query.At) || query.At.Sub(story.LatestPublishedAt) > 14*24*time.Hour {
			continue
		}
		shared := []string{}
		for _, label := range story.Labels {
			if label == "AI" || label == "Technology" {
				continue
			}
			for _, wanted := range query.Story.Labels {
				if label == wanted {
					shared = append(shared, label)
					break
				}
			}
		}
		score := curation.Similarity(story.Title, query.Story.Title)*8 + float64(len(shared))*0.6
		if score < 0.6 {
			continue
		}
		candidates = append(candidates, scored{score: score, memory: domain.Memory{StoryID: story.ID, AcquisitionScope: story.AcquisitionScope, Title: story.Title, Summary: story.Summary, AsOf: story.UpdatedAt, Sources: story.Sources, Reason: "Related topic or named entities: " + strings.Join(shared, ", ")}})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score == candidates[j].score {
			return candidates[i].memory.StoryID < candidates[j].memory.StoryID
		}
		return candidates[i].score > candidates[j].score
	})
	limit := query.Limit
	if limit < 0 {
		limit = 0
	}
	if limit > 3 {
		limit = 3
	}
	result := []domain.Memory{}
	for i := 0; i < len(candidates) && i < limit; i++ {
		result = append(result, candidates[i].memory)
	}
	return result, nil
}
