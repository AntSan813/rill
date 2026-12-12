package editorial

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
)

func (p *Producer) scopeStories(ctx context.Context, channel domain.Channel, stories []domain.Story) ([]domain.Story, error) {
	shared := []domain.Story{}
	for _, story := range stories {
		if domain.ReportingUsableForChannel(story, channel) {
			shared = append(shared, story)
		}
	}
	stories = shared
	if channel.AgentSessionStation() {
		now := time.Now().UTC()
		if p.Now != nil {
			now = p.Now().UTC()
		}
		if scoped, ok := p.Store.(interface {
			ScopeAgentStories(context.Context, domain.Channel, []domain.Story, time.Time) ([]domain.Story, error)
		}); ok {
			return scoped.ScopeAgentStories(ctx, channel, stories, now)
		}
		return nil, fmt.Errorf("the station store does not support private agent reports")
	}
	if channel.SourceMode == domain.SourcesOriginalOnly {
		return []domain.Story{}, nil
	}
	if scoped, ok := p.Store.(interface {
		ScopeStories(context.Context, domain.Channel, []domain.Story) ([]domain.Story, error)
	}); ok {
		return scoped.ScopeStories(ctx, channel, stories)
	}
	return nil, fmt.Errorf("the station store does not support source selection")
}

func (p *Producer) scopeMemories(ctx context.Context, channel domain.Channel, memories []domain.Memory) ([]domain.Memory, error) {
	if channel.AgentSessionStation() {
		return []domain.Memory{}, nil
	}
	stories := make([]domain.Story, len(memories))
	for i, memory := range memories {
		stories[i] = domain.Story{ID: memory.StoryID, AcquisitionScope: memory.AcquisitionScope, Title: memory.Title, Summary: memory.Summary, Sources: memory.Sources, LatestPublishedAt: memory.AsOf}
	}
	allowed, err := p.scopeStories(ctx, channel, stories)
	if err != nil {
		return nil, err
	}
	byID := map[string]domain.Story{}
	for _, story := range allowed {
		byID[story.ID] = story
	}
	result := []domain.Memory{}
	for _, memory := range memories {
		if story, ok := byID[memory.StoryID]; ok {
			if len(memory.Sources) != len(story.Sources) || evidenceFingerprint(memory.Sources) != evidenceFingerprint(story.Sources) {
				memory.Title, memory.Summary, memory.Sources = story.Title, story.Summary, story.Sources
				memory.AsOf = story.LatestPublishedAt
				memory.Reason = "Related reporting from this station's selected sources"
			}
			result = append(result, memory)
		}
	}
	return result, nil
}

func matchesChannelTopics(story domain.Story, channel domain.Channel) bool {
	if channel.AgentSessionStation() {
		return domain.ReportingUsableForChannel(story, channel)
	}
	if len(channel.TopicIDs) > 0 && len(story.TopicIDs) > 0 {
		for _, wanted := range channel.TopicIDs {
			for _, id := range story.TopicIDs {
				if wanted == id {
					return true
				}
			}
		}
		return false
	}
	return labelRelevance(story.Labels, channel.Labels) > 0
}

func evidenceFingerprint(sources []domain.Article) string {
	snapshot := append([]domain.Article{}, sources...)
	for i := range snapshot {
		snapshot[i] = snapshot[i].StableEvidence()
		snapshot[i].Labels = nil
	}
	sort.Slice(snapshot, func(i, j int) bool { return snapshot[i].ID < snapshot[j].ID })
	return domain.JSONHash(snapshot)
}

// A shared report URL does not authorize article text captured by a deselected
// connector. Recheck old captures through the same source/topic scoping rule;
// newer enrichment never forces a rewrite of still-authorized old evidence.
func (p *Producer) fullerSnapshotsUsable(ctx context.Context, channel domain.Channel, story domain.Story, previous domain.Segment) (bool, error) {
	ids := map[string]bool{}
	for _, source := range story.Sources {
		ids[source.ID] = true
	}
	var prior []domain.Article
	for _, source := range previous.Sources {
		if ids[source.ID] {
			prior = append(prior, source)
		}
	}
	return p.fullerSourcesUsable(ctx, channel, prior)
}

func (p *Producer) fullerSourcesUsable(ctx context.Context, channel domain.Channel, sources []domain.Article) (bool, error) {
	byScope := map[string][]domain.Article{}
	for _, source := range sources {
		if source.FullerEvidence != nil {
			byScope[source.AcquisitionScope] = append(byScope[source.AcquisitionScope], source)
		}
	}
	for scope, reports := range byScope {
		allowed, err := p.scopeStories(ctx, channel, []domain.Story{{AcquisitionScope: scope, Sources: reports}})
		if err != nil {
			return false, err
		}
		if len(allowed) != 1 || len(allowed[0].Sources) != len(reports) {
			return false, nil
		}
		for _, source := range allowed[0].Sources {
			if source.FullerEvidence == nil {
				return false, nil
			}
		}
	}
	return true, nil
}

// Corroboration remains evidence, not an update. Compare only the previous
// story reports, excluding its related-story context. Removing a cited report
// still requires a new scoped conversation even when the story did not change.
func scopedDevelopment(story domain.Story, previous domain.Segment) (bool, bool) {
	if story.Origin == domain.OriginAgentSession {
		return story.Development() > previous.Development(), true
	}
	ids := map[string]bool{}
	for _, id := range previous.ReportIDs {
		ids[id] = true
	}
	if len(ids) == 0 {
		memoryIDs := map[string]bool{}
		for _, memory := range previous.Memories {
			for _, source := range memory.Sources {
				memoryIDs[source.ID] = true
			}
		}
		for _, source := range previous.Sources {
			if !memoryIDs[source.ID] {
				ids[source.ID] = true
			}
		}
	}
	prior := domain.Story{ID: story.ID, Title: previous.Title, Sources: []domain.Article{}}
	for _, source := range previous.Sources {
		if ids[source.ID] {
			prior.Sources = append(prior.Sources, source)
		}
	}
	currentIDs := map[string]bool{}
	development := false
	for _, source := range story.Sources {
		currentIDs[source.ID] = true
		changed, _ := curation.Development(source, prior)
		development = development || changed
	}
	compatible := len(prior.Sources) > 0
	for id := range ids {
		compatible = compatible && currentIDs[id]
	}
	return development, compatible
}
