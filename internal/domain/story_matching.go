package domain

import "time"

const (
	RelationSameEvent     = "same_event"
	RelationSameStoryline = "same_storyline"
	RelationUnrelated     = "unrelated"
)

type StoryMatchCandidate struct {
	StoryID    string   `json:"story_id"`
	ReportID   string   `json:"report_id,omitempty"`
	Relation   string   `json:"relation,omitempty"`
	PSameEvent *float64 `json:"p_same_event,omitempty"`
}

// StoryMatchDecision retains final answers and bounded transient retries.
// Settings changes alone do not repurchase a completed classification.
type StoryMatchDecision struct {
	ArticleID         string                `json:"article_id"`
	EvidenceKey       string                `json:"evidence_key"`
	AcquisitionScope  string                `json:"acquisition_scope,omitempty"`
	StationID         string                `json:"station_id"`
	CandidateIDs      []string              `json:"candidate_ids"`
	ProposedStoryID   string                `json:"proposed_story_id,omitempty"`
	StoryID           string                `json:"story_id,omitempty"`
	Confidence        *float64              `json:"confidence"`
	Reason            string                `json:"reason"`
	Provider          string                `json:"provider"`
	Model             string                `json:"model"`
	PromptVersion     string                `json:"prompt_version"`
	Status            string                `json:"status"`
	At                time.Time             `json:"at"`
	FirstAttemptAt    time.Time             `json:"first_attempt_at,omitzero"`
	RetryAt           time.Time             `json:"retry_at,omitzero"`
	Attempts          int                   `json:"attempts,omitempty"`
	Failure           string                `json:"failure,omitempty"`
	EvidenceChanges   int                   `json:"evidence_changes,omitempty"`
	MalformedAttempts int                   `json:"malformed_attempts,omitempty"`
	Candidates        []StoryMatchCandidate `json:"candidates,omitempty"`
	NewFacts          *bool                 `json:"new_facts,omitempty"`
	AttachThreshold   float64               `json:"attach_threshold,omitempty"`
}

func (d StoryMatchDecision) EffectiveThreshold() float64 {
	if d.AttachThreshold != 0 {
		return d.AttachThreshold
	}
	return StoryMatchLegacyAttachThreshold
}

func (d StoryMatchDecision) CanRefreshEvidence() bool {
	return d.EvidenceChanges < StoryMatchEvidenceRefreshLimit && (d.Status == "pending" || d.Status == "deferred" || d.Status == "matched" || d.Status == "failed" && (d.Failure == "transient" || d.Failure == "pacing"))
}

func (d StoryMatchDecision) Retryable(at time.Time) bool {
	return d.Status == "deferred" && !d.RetryAt.After(at)
}

func (d StoryMatchDecision) RetryDelay() time.Duration {
	return min(StoryMatchRetryBaseDelay*time.Duration(1<<min(max(d.Attempts-1, 0), StoryMatchRetryMaxExponent)), StoryMatchRetryMaxDelay)
}
