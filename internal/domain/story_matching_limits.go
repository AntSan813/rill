package domain

import "time"

// Keep matching policy together so timing, spend and contract bounds can be tuned together.
const (
	// Legacy receipts must retain their original attachment bar after future rollout changes.
	StoryMatchLegacyAttachThreshold = 0.85
	// The shadow week keeps the existing conservative attachment bar pending human review.
	StoryMatchAttachThreshold = StoryMatchLegacyAttachThreshold
	// Coin-flip candidates remain available for shadow review without authorizing attachment.
	StoryMatchShadowThreshold = 0.5
	// Eight lexical candidates preserve the existing recall shortlist while bounding model input.
	StoryMatchCandidateLimit = 8
	// The measured replay used 400 runes per report, keeping the contract and input cost stable.
	StoryMatchExcerptLimit = 400
	// Reasons are display metadata; 360 runes bound receipt size without rejecting valid decisions.
	StoryMatchReasonLimit = 360
	// Thinking-off structured answers measured about 150–260 tokens, leaving room below this cap.
	StoryMatchOutputTokens = 512
	// Receipts own retries across source checks, avoiding hidden billable transport retries.
	StoryMatchTransportAttempts = 1
	// One repair attempt tolerates a format/output-limit failure without repeatedly buying bad output.
	StoryMatchFormatRetries = 1
	// Three refreshes tolerate feed wording churn without buying unbounded decisions for one report.
	StoryMatchEvidenceRefreshLimit = 3
	// Three seconds of remaining budget and deadline permit a useful matching attempt to start.
	StoryMatchStartFloor = 3 * time.Second
	// Eight seconds accommodates replay latency outliers without occupying acquisition indefinitely.
	StoryMatchCallTimeout = 8 * time.Second
	// One call's worth of preflight time bounds import serialization while preserving admitted calls.
	StoryMatchPreflightBudget = StoryMatchCallTimeout
	// A separate 12s budget starts 7 calls at 1.5s or 4 at 2.3s, clearing 20 deferred reports in 3–5 refreshes even with preflight exhausted.
	StoryMatchRetryBudget = 12 * time.Second
	// Four seconds remain for attempt settlement and the atomic source import after a call ends.
	StoryMatchSettlementMargin = 4 * time.Second
	// The existing 17-second pass bounds optional recovery outside import serialization.
	StoryMatchRetryPassTimeout = 17 * time.Second
	// A brief fair quota turn prevents listener traffic from monopolizing the provider slot.
	StoryMatchQuotaWait = 5 * time.Second
	// One second permits a small receipt write after acquisition cancellation without a long detached job.
	StoryMatchAuditTimeout = time.Second
	// Thirty seconds avoids spinning on unavailable providers, pacing gates and initial transient failures.
	StoryMatchRetryBaseDelay = 30 * time.Second
	// Thirty minutes cap outage backoff while leaving every unanswered report retryable.
	StoryMatchRetryMaxDelay = 30 * time.Minute
	// Six doublings reach the cooldown cap while keeping exponential arithmetic bounded.
	StoryMatchRetryMaxExponent = 6
	// Sixty-four oldest-due receipts permit cleanup as well as dispatch without scanning the backlog.
	StoryMatchRetryPageLimit = 64
	// Thirty-two requests bound spend per pass even with instantaneous fixture or provider responses.
	StoryMatchRetryAttemptLimit = 32
	// Ten minutes distinguish interrupted claims from legitimately active imports before recovery.
	StoryMatchPendingTimeout = 10 * time.Minute
)
