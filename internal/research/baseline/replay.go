package baseline

import (
	"encoding/json"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
)

type Comparison struct {
	StoryID                 string   `json:"story_id"`
	PriorObservationIDs     []string `json:"prior_observation_ids"`
	TitleSimilarity         float64  `json:"title_similarity"`
	DevelopmentIfAssociated bool     `json:"development_if_associated"`
	Reason                  string   `json:"current_function_reason"`
}

type Decision struct {
	ObservationID       string       `json:"observation_id"`
	Stream              string       `json:"stream"`
	AvailableAt         time.Time    `json:"available_at"`
	RetainedRetrievedAt time.Time    `json:"retained_retrieved_at"`
	ReportID            string       `json:"report_id"`
	ReportVersion       int          `json:"report_version"`
	FetchID             int64        `json:"fetch_id,omitempty"`
	InputTransform      string       `json:"input_transform"`
	MatchedStoryIndex   int          `json:"matched_story_index"`
	StoryID             string       `json:"research_story_id"`
	Decision            string       `json:"decision"`
	FunctionReason      string       `json:"current_function_reason,omitempty"`
	WrapperReason       string       `json:"research_wrapper_reason,omitempty"`
	SyntheticIntent     string       `json:"synthetic_intent,omitempty"`
	TopicMatches        []string     `json:"topic_matches"`
	Comparisons         []Comparison `json:"conditional_comparisons"`
}

type Run struct {
	SchemaVersion     string     `json:"schema_version"`
	FixtureID         string     `json:"fixture_id"`
	Kind              string     `json:"kind"`
	FrozenAt          time.Time  `json:"fixture_frozen_at"`
	DatasetSHA256     string     `json:"dataset_sha256"`
	PolicySHA256      string     `json:"policy_sha256"`
	Policy            Policy     `json:"policy"`
	Protocol          string     `json:"protocol"`
	AnnotationStatus  string     `json:"annotation_status"`
	AnnotationEntries int        `json:"annotation_entries"`
	Limit             string     `json:"interpretation_limit"`
	Code              Provenance `json:"code"`
	Decisions         []Decision `json:"decisions"`
}

// Replay invokes the existing domain functions in explicit file order. The
// small state wrapper replaces a member report, and changes the representative
// title/time only when Development accepts it. It is not store ingestion:
// normalization, report equality, routing and persisted counters are not replayed.
func Replay(fixture Fixture, datasetSHA256 string, code Provenance) (Run, error) {
	if err := fixture.Validate(); err != nil {
		return Run{}, err
	}
	policy, _ := json.Marshal(fixture.Policy)
	result := Run{
		SchemaVersion: SchemaVersion, FixtureID: fixture.ID, Kind: fixture.Kind,
		FrozenAt: fixture.FrozenAt, DatasetSHA256: datasetSHA256,
		PolicySHA256: SHA256(policy), Policy: fixture.Policy, Protocol: fixture.Protocol,
		AnnotationStatus: fixture.AnnotationStatus, AnnotationEntries: len(fixture.Annotations),
		Limit: "Direct current-curation diagnostic with research prior-state wrapper; not exact store/production replay, a quality score, human gold, or representative benchmark.",
		Code:  code, Decisions: []Decision{},
	}
	states := map[string][]domain.Story{}
	// Each story's member order matches Sources, making its prior inputs auditable.
	memberObservations := map[string][]string{}
	for _, observation := range fixture.Observations {
		prior := states[observation.Stream]
		incoming := observation.Report
		index := curation.Match(incoming, prior)
		row := Decision{
			ObservationID: observation.ID, Stream: observation.Stream,
			AvailableAt: observation.AvailableAt, RetainedRetrievedAt: incoming.RetrievedAt,
			ReportID: incoming.ID, ReportVersion: observation.ReportVersion,
			InputTransform: "synthetic-authored-input", MatchedStoryIndex: index,
			SyntheticIntent: observation.SyntheticIntent,
			TopicMatches:    []string{}, Comparisons: []Comparison{},
		}
		if observation.Capture != nil {
			row.FetchID = observation.Capture.FetchID
			row.InputTransform = observation.Capture.Transform
		}
		for _, story := range prior {
			development, reason := curation.Development(incoming, story)
			row.Comparisons = append(row.Comparisons, Comparison{
				StoryID: story.ID, PriorObservationIDs: append([]string{}, memberObservations[story.ID]...),
				TitleSimilarity:         curation.Similarity(incoming.Title, story.Title),
				DevelopmentIfAssociated: development, Reason: reason,
			})
		}
		for _, topic := range fixture.Policy.Topics {
			if curation.MatchesTopic(incoming, topic) {
				row.TopicMatches = append(row.TopicMatches, topic.ID)
			}
		}
		story := domain.Story{ID: "research:" + observation.ID, Sources: []domain.Article{}}
		development := true
		row.Decision, row.WrapperReason = "new_story", "No prior story matched"
		if index >= 0 {
			story = prior[index]
			// Copy before replacement so the caller's frozen evidence remains intact.
			story.Sources = append([]domain.Article{}, story.Sources...)
			development = row.Comparisons[index].DevelopmentIfAssociated
			row.FunctionReason = row.Comparisons[index].Reason
			row.WrapperReason = ""
			row.Decision = "no_development"
			if development {
				row.Decision = "development"
			}
		}
		found := false
		for i, report := range story.Sources {
			if report.ID == incoming.ID {
				story.Sources[i] = incoming
				memberObservations[story.ID][i] = observation.ID
				found = true
				break
			}
		}
		if !found {
			story.Sources = append(story.Sources, incoming)
			memberObservations[story.ID] = append(memberObservations[story.ID], observation.ID)
		}
		if development {
			story.Title = incoming.Title
			if incoming.PublishedAt.After(story.LatestPublishedAt) {
				story.LatestPublishedAt = incoming.PublishedAt
			}
		}
		row.StoryID = story.ID
		if index < 0 {
			prior = append(prior, story)
		} else {
			prior[index] = story
		}
		states[observation.Stream] = prior
		result.Decisions = append(result.Decisions, row)
	}
	return result, nil
}
