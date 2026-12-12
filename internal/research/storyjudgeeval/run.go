package storyjudgeeval

import (
	"context"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

type Observation struct {
	ID        string                `json:"id"`
	Model     string                `json:"model"`
	Judgment  *domain.StoryJudgment `json:"judgment,omitempty"`
	Error     string                `json:"error,omitempty"`
	LatencyMS float64               `json:"latency_ms"`
}

func Requests(channel domain.Channel, stories []Story) []providers.JSONRequest {
	requests := make([]providers.JSONRequest, 0, len(stories))
	for _, story := range stories {
		requests = append(requests, editorial.StoryJudgeRequest(channel, story.Domain()))
	}
	return requests
}

func Run(ctx context.Context, provider providers.TextProvider, channel domain.Channel, stories []Story, timeout time.Duration) []Observation {
	observations := make([]Observation, 0, len(stories))
	invalid := channel.ProducerBriefStatus().Invalid
	for _, story := range stories {
		observation := Observation{ID: story.ID, Model: provider.Info().Model}
		if len(invalid) > 0 {
			observation.Error = "Producer brief incomplete: " + invalid[0].Error()
			observations = append(observations, observation)
			continue
		}
		started := time.Now()
		call, cancel := context.WithTimeout(usage.WithScope(ctx, channel.ID, story.ID, "story_judge"), timeout)
		raw, err := provider.GenerateJSON(call, editorial.StoryJudgeRequest(channel, story.Domain()))
		cancel()
		if err == nil {
			judgment, parseErr := editorial.ParseStoryJudgment(raw)
			err = parseErr
			if err == nil {
				judgment.Model, judgment.Provider = provider.Info().Model, provider.Info().Name
				observation.Judgment = &judgment
			}
		}
		observation.LatencyMS = float64(time.Since(started).Microseconds()) / 1000
		if err != nil {
			observation.Error = err.Error()
		}
		observations = append(observations, observation)
	}
	return observations
}
