package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type storyMatchingStore interface {
	StoryMatchDecision(context.Context, string) (domain.StoryMatchDecision, error)
	ClaimStoryMatch(context.Context, domain.StoryMatchDecision) (bool, error)
	FinishStoryMatch(context.Context, domain.StoryMatchDecision) error
}

type StoryMatcher struct {
	store     storyMatchingStore
	text      func(context.Context) providers.TextProvider
	admission *usage.Gate
}

func NewStoryMatcher(db storyMatchingStore, text func(context.Context) providers.TextProvider, admission *usage.Gate) *StoryMatcher {
	return &StoryMatcher{store: db, text: text, admission: admission}
}

// Match runs outside the import transaction: transport reserves each attempt
// before dispatch and must be able to write the same database as acquisition.
func (m *StoryMatcher) Match(ctx context.Context, article domain.Article, stories []domain.Story, station string, now time.Time) *domain.StoryMatchDecision {
	if m == nil || m.store == nil || curation.Match(article, stories) >= 0 {
		return nil
	}
	audit, stopAudit := context.WithTimeout(context.WithoutCancel(ctx), domain.StoryMatchAuditTimeout)
	saved, err := m.store.StoryMatchDecision(audit, article.ID)
	stopAudit()
	exists := err == nil
	evidenceChanged := saved.EvidenceKey != curation.MatchEvidenceKey(article)
	if exists && (saved.AcquisitionScope != article.AcquisitionScope || evidenceChanged && !saved.CanRefreshEvidence() || !evidenceChanged && !saved.Retryable(now)) {
		return &saved
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil
	}
	shortlist := curation.MatchCandidates(article, stories)
	if len(shortlist) == 0 && !exists {
		return nil
	}
	input, candidates := buildMatchingState(article, shortlist)
	var writer providers.TextProvider
	if len(shortlist) > 0 && m.text != nil {
		writer = m.text(ctx)
	}
	available := writer != nil && writer.Info().Mode == "generated"
	ctx = usage.WithScope(ctx, station, article.ID, "story_matching")
	decision := domain.StoryMatchDecision{
		ArticleID: article.ID, EvidenceKey: curation.MatchEvidenceKey(article), AcquisitionScope: article.AcquisitionScope,
		StationID: station, CandidateIDs: []string{}, Candidates: candidates, PromptVersion: StoryMatchingPromptVersion,
		At: now.UTC(), Status: "pending", Reason: "Story matching is waiting for another check",
		Attempts: saved.Attempts + 1, FirstAttemptAt: saved.FirstAttemptAt, EvidenceChanges: saved.EvidenceChanges,
		MalformedAttempts: saved.MalformedAttempts,
		AttachThreshold:   domain.StoryMatchAttachThreshold,
	}
	if exists && evidenceChanged {
		decision.EvidenceChanges++
	}
	for _, candidate := range candidates {
		decision.CandidateIDs = append(decision.CandidateIDs, candidate.StoryID)
	}
	if writer != nil {
		decision.Provider, decision.Model = writer.Info().Name, writer.Info().Model
	}
	audit, stopAudit = context.WithTimeout(context.WithoutCancel(ctx), domain.StoryMatchAuditTimeout)
	claimed, err := m.store.ClaimStoryMatch(audit, decision)
	stopAudit()
	if err != nil || !claimed {
		return nil
	}
	if len(shortlist) == 0 {
		decision.Status, decision.Failure = "none", "no_candidates"
		decision.Reason = "No eligible story candidates remain; deterministic grouping retained"
		decision.Attempts = saved.Attempts
		return m.finish(ctx, decision)
	}
	dispatched := false
	if ctx.Err() != nil {
		err = &providers.PacingDeferred{Delay: domain.StoryMatchRetryBaseDelay}
	} else if !available {
		err = providers.ErrUnavailable
	}
	if err == nil && m.admission != nil {
		var release func()
		ctx, release, err = m.admission.BeginJob(ctx)
		if err == nil {
			defer release()
		}
	}
	if err == nil {
		ctx, err = providers.PrepareMatchingRequest(ctx, writer)
	}
	var answer matchingAnswer
	if err == nil {
		work, stopMatching := store.StoryMatchingContext(ctx)
		if work.Err() != nil {
			err = &providers.PacingDeferred{Delay: domain.StoryMatchRetryBaseDelay}
		} else {
			dispatched = true
			if decision.FirstAttemptAt.IsZero() {
				decision.FirstAttemptAt = now.UTC()
			}
			var raw json.RawMessage
			raw, err = writer.GenerateJSON(work, providers.JSONRequest{Task: "story_matching", Instructions: StoryMatchingInstructions, Input: input, Schema: matchingSchema(len(candidates)), MaxOutputTokens: domain.StoryMatchOutputTokens})
			if err == nil {
				answer, err = parseHaikuMatch(raw, len(candidates))
			}
		}
		stopMatching()
	}
	decision.Status, decision.Reason = "failed", "Matching failed; deterministic grouping retained"
	if err == nil {
		for i, value := range answer.Candidates {
			decision.Candidates[i].Relation, decision.Candidates[i].PSameEvent = value.Relation, value.PSameEvent
		}
		best := decision.Candidates[curation.BestMatch(decision.Candidates)]
		decision.ProposedStoryID, decision.Confidence = best.StoryID, best.PSameEvent
		decision.NewFacts, decision.Reason = &answer.NewFacts, answer.Reason
		decision.Status = curation.MatchStatus(*best.PSameEvent, decision.AttachThreshold)
		if decision.Status == "matched" {
			decision.StoryID = best.StoryID
		}
	}
	decision.Failure = matchingFailure(err)
	formatFailure := decision.Failure == "malformed" || decision.Failure == "output_limit"
	if dispatched && formatFailure {
		decision.MalformedAttempts++
	}
	if decision.Failure == "pacing" || !dispatched {
		decision.Attempts, decision.FirstAttemptAt = saved.Attempts, saved.FirstAttemptAt
	}
	retryFormat := formatFailure && decision.MalformedAttempts <= domain.StoryMatchFormatRetries
	if decision.Failure == "transient" || decision.Failure == "pacing" || decision.Failure == "unavailable" && !dispatched || retryFormat {
		decision.Status, decision.Reason = "deferred", "Story matching is waiting; it will be tried at a later source check"
		delay := decision.RetryDelay()
		if decision.Failure == "pacing" || !dispatched {
			delay = domain.StoryMatchRetryBaseDelay
		}
		decision.RetryAt = now.UTC().Add(max(delay, providers.RetryAfter(err)))
	}
	return m.finish(ctx, decision)
}

func (m *StoryMatcher) finish(ctx context.Context, decision domain.StoryMatchDecision) *domain.StoryMatchDecision {
	// Preserve attempted work even when acquisition's deadline canceled it.
	audit, stop := context.WithTimeout(context.WithoutCancel(ctx), domain.StoryMatchAuditTimeout)
	defer stop()
	if m.store.FinishStoryMatch(audit, decision) != nil {
		return nil
	}
	return &decision
}

func matchingFailure(err error) string {
	if err == nil {
		return ""
	}
	if _, blocked := usage.Blocked(err); blocked || providers.IsPacingDeferred(err) {
		return "pacing"
	}
	switch {
	case errors.Is(err, providers.ErrMalformed):
		return "malformed"
	case errors.Is(err, providers.ErrRefusal):
		return "refusal"
	case errors.Is(err, providers.ErrUnavailable):
		return "unavailable"
	}
	var limit *providers.OutputLimitError
	if errors.As(err, &limit) {
		return "output_limit"
	}
	var network net.Error
	var request *providers.RequestError
	if providers.IsTransient(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) || errors.As(err, &request) && (request.Status == http.StatusTooManyRequests || request.Status == http.StatusRequestTimeout || request.Status >= http.StatusInternalServerError) {
		return "transient"
	}
	return "rejected"
}
