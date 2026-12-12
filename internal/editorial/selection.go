package editorial

import (
	"math"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
)

// Changing the rundown policy refreshes editions without invalidating the
// independent dialogue/recording cache for an unchanged story and cast.
const selectionPolicyVersion = "balanced-sources-v2"

func labelRelevance(labels, wanted []string) float64 {
	preferences := normalizedValues(wanted)
	matched := 0.0
	for label := range normalizedValues(labels) {
		if !preferences[label] {
			continue
		}
		weight := 1.0
		if label == "technology" {
			weight = 0.25
		}
		matched += weight
	}
	return math.Min(matched, 3)
}

func normalizedValues(values []string) map[string]bool {
	result := map[string]bool{}
	for _, value := range values {
		if value = strings.ToLower(strings.TrimSpace(value)); value != "" {
			result[value] = true
		}
	}
	return result
}

func storyTopics(story domain.Story) map[string]bool {
	topics := normalizedValues(story.Labels)
	// These are the station's broad umbrella, not distinct program topics.
	delete(topics, "ai")
	delete(topics, "technology")
	return topics
}

func storyPublishers(story domain.Story) map[string]bool {
	values := make([]string, 0, len(story.Sources))
	for _, source := range story.Sources {
		values = append(values, source.Publisher)
	}
	return normalizedValues(values)
}

func coveragePriority(choice selected) int {
	if choice.breaking {
		return 2
	}
	if choice.mode != "recap" {
		return 1
	}
	return 0
}

func repetitionPenalty(story domain.Story, topics, publishers map[string]int) float64 {
	penalty := 0.0
	storyLabels := storyTopics(story)
	if len(storyLabels) > 0 {
		repeated := 0
		for label := range storyLabels {
			repeated += min(topics[label], 2)
		}
		penalty += 0.7 * float64(repeated) / float64(len(storyLabels))
	}
	// A report with a publisher not yet heard should not be penalized just
	// because another contributing source also covered an earlier story.
	sources := storyPublishers(story)
	if len(sources) > 0 {
		repeated := 2
		for source := range sources {
			repeated = min(repeated, publishers[source])
		}
		penalty += 0.35 * float64(repeated)
	}
	return penalty
}

func selectRundown(candidates []selected, count int, balanced bool) []selected {
	remaining := append([]selected{}, candidates...)
	rundown := make([]selected, 0, min(count, len(remaining)))
	topics, publishers := map[string]int{}, map[string]int{}
	for len(remaining) > 0 && len(rundown) < count {
		penalty := func(story domain.Story) float64 {
			if !balanced {
				return 0
			}
			return repetitionPenalty(story, topics, publishers)
		}
		best := 0
		bestScore := remaining[0].score - penalty(remaining[0].story)
		for i := 1; i < len(remaining); i++ {
			choice := remaining[i]
			score := choice.score - penalty(choice.story)
			priority, bestPriority := coveragePriority(choice), coveragePriority(remaining[best])
			if priority > bestPriority || priority == bestPriority && (score > bestScore || score == bestScore && choice.story.ID < remaining[best].story.ID) {
				best, bestScore = i, score
			}
		}
		choice := remaining[best]
		choice.selection.Score.DiversityPenalty = penalty(choice.story)
		choice.selection.Score.Total = bestScore
		if choice.selection.Score.DiversityPenalty > 0 {
			choice.selection.Reasons = append(choice.selection.Reasons, "Balanced against topics and publishers already in this lineup")
		}
		rundown = append(rundown, choice)
		for label := range storyTopics(choice.story) {
			topics[label]++
		}
		for source := range storyPublishers(choice.story) {
			publishers[source]++
		}
		remaining = append(remaining[:best], remaining[best+1:]...)
	}
	return rundown
}
