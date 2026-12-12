# Same-event matching

A story groups reports of one real-world happening: the same actor doing the same thing on the same occasion. A different action in a continuing saga is a different event in the same storyline. Matching records storyline relations without building storylines. Development, freshness, listening coverage and narrative grouping retain their existing rules.

## Decision contract and shadow

The deterministic headline rule remains unchanged (Jaccard similarity at least 0.78). Otherwise [the lexical shortlist](../../internal/curation/matching.go) selects at most eight eligible stories in the report's acquisition scope and seven-day window. Creator stories, merged identities and narrative frames are excluded.

[The v2 contract](../../internal/editorial/story_matching_contract.go), `story-matching-v2`, represents each shortlisted story by its same-scope report with the highest title similarity to the incoming report. Ties use the latest publication time, then report ID. Without a qualifying report, the story's title, summary and latest publication time are used with an empty publisher. The model sees publisher, title, the first 400 excerpt runes and a UTC minute timestamp. Earlier items have request-local aliases `C1` through `Cn`; internal report/story IDs and the new report's URL are not model inputs.

The Story matching role prepends its locked core and appends any administrator additions. With no additions, its system prompt equals the measured replay prompt byte for byte. Prompt text and the excerpt limit each have one implementation source. Provider configuration determines the model; the selected rollout model is Haiku 5.5 with the saved matcher Thinking setting **none**, rather than a hard-coded effort override. The visible JSON output allocation is 512 tokens.

Every candidate receives `relation` (`same_event`, `same_storyline` or `unrelated`) and `p_same_event` in [0, 1]. The answer also includes `new_facts` and one short reason. `new_facts` is recorded only and does not change `curation.Development`. Unknown fields, incorrect candidate keys, invalid probabilities, missing/non-boolean flags and missing/non-string reasons are malformed. Reason text is display metadata and never determines classification or failure handling; it is cut to 360 runes. The probability is a model estimate, not established calibration.

The first maximum probability in shortlist order determines the proposed story, regardless of the relation label. `StoryMatchAttachThreshold` is **0.85** during the shadow week. At or above it, the receipt is `matched`; probabilities from **0.5** inclusive up to the live threshold are `low_confidence`; lower values are `none`. Every valid answer retains its proposed story and best probability; only `matched` sets the accepted `story_id`. Each row saves the threshold actually used. Legacy rows without one use 0.85; thresholds below 0.5 cannot authorize attachment.

The shadow set is `status = 'low_confidence'` and `prompt_version = 'story-matching-v2'`. Moving the named live threshold to 0.7 after review is a separate change. Existing `none` and `low_confidence` answers remain final and are never reattached merely because the threshold or settings changed.

## Receipts, deadlines and retries

Before dispatch, `story_match_decisions` retains one claim per report. All additions use the existing JSON data: candidate story/report IDs, relations/probabilities, `new_facts`, attachment threshold, failure code, evidence-change count and malformed-answer count. Existing candidate/proposed/accepted ID and confidence fields retain their meaning. No schema change is needed. Old binaries ignore additive fields and retain their 0.85 attachment rule. Authorized lineage and report-details reads return the complete receipt without making provider calls.

All numeric matching limits are grouped with rationale in [story_matching_limits.go](../../internal/domain/story_matching_limits.go). Each import refresh shares an eight-second active **start budget**. A call can start only with at least three seconds remaining both in that budget and before the parent deadline's four-second settlement margin. Once started, it gets up to eight seconds, still bounded by the parent deadline minus four seconds. Actual elapsed time is charged afterwards, so a final call may overshoot the start budget without being canceled by it. Idle acquisition and quota waiting do not consume active time. The existing fair quota turn may wait up to five seconds outside active time. A refused start or quota/admission gate writes `deferred` with `failure: pacing`, a 30-second retry delay and no classification attempt or usage reservation.

At the replay median of 1.5 seconds per answer, the retry start gate admits seven requests per pass; at the 2.3-second p95 it admits four. A twenty-report feed burst therefore drains in three to five refreshes even if preflight is exhausted. Oldest-due ordering advances deferred work ahead of later receipts. These bounds assume an available provider and sufficient parent time; outages and admission limits continue to defer work.

After imports release serialization, the refresh runs one retry pass with a **fresh twelve-second active start budget** and a seventeen-second wall deadline. An oldest-due page covers at most 64 receipts and 32 attempted requests. Retries cannot hold source acquisition's import lock. Missing reports, exhausted evidence-change bounds and stories with saved work receive terminal `retained` outcomes. Temporarily unavailable stations move to a later due time so subsequent pages can progress. Interrupted pending claims recover after ten minutes. Legacy failed rows require evidence of a transient usage outcome before recovery.

Failures are recorded as `transient` (429, server, network or timeout), `pacing`, `malformed`, `refusal`, `output_limit`, `rejected` (other permanent request errors), or `unavailable`. Missing/preview primary providers and canceled-before-claim work leave retryable receipts with zero attempts; no receipt is created without candidates or without an eligible matching station. If a retry has no remaining candidates, its existing receipt becomes terminal `none` with `no_candidates`, without a provider call. Transient failures retain cumulative attempts and a 30-second exponential cooldown capped at thirty minutes, honoring longer retry advice. Continued outages never make a receipt final.

Story matching uses only the role-selected text model through the v2 contract. A malformed answer receives exactly one format retry, tracked separately from transient attempts and preserved across pacing deferrals. An output-limit stop (`max_tokens` in Anthropic) is never parsed, even when the text is valid JSON, and consumes the same format retry while retaining `failure: output_limit` for diagnosis. Other permanent failures are final with their failure code. There is one model dispatch per attempt.

An unanswered receipt can refresh its evidence fingerprint at most three times: `pending`, `deferred`, `failed` with transient/pacing failure, or `matched` whose answer has not attached. The atomic claim preserves cumulative attempts and first-attempt time, increments `evidence_changes`, and rejects stale claims/results. Scope changes cannot refresh a receipt. Answered `none`/`low_confidence` rows remain final. A matched answer cannot attach against edited evidence; an eligible unattached answer waits to be decided against current text. A fourth evidence change retains the separate story.

Every matching transport attempt uses stage `story_matching` and the existing usage ledger. Weekly policy charges the existing **Shared** allowance (`shared_microusd`), excluding station limits. Station identity remains in the receipt and ledger for audit and current ownership/plan checks; the ledger retains the persisted payer. Stop, pricing, concurrency, reservations and retry accounting still apply. No allowance or effort setting changes automatically.

## Attachment and history

Accepted answers use the same transactional attachment/development logic as headline matches. The transaction rechecks source configuration, current evidence and target eligibility. Matching does not require a newly matched topic; an unmatched report still requires classification before creating a story. Imported wording edits, corroboration and meaningful-development counters keep their existing rules. Matching cannot reset age, breaking status or heard coverage, and published transcripts, casts, audio and evidence stay immutable.

A later accepted answer may move only an unpublished singleton with its original report-derived story ID and no editorial override, writing-start record, written/reviewed conversation or saved storyline membership. Its old identity is marked joined and excluded from selection; current sources/date are cleared while historical versions remain intact. Source-less selection and the seven-day window also protect the rollback artifact. Late script caching/publication against that identity is refused. A story with saved work remains separate with an explicit reason. Successful answers survive import rollback and can apply without another model call.

Attachment notes read **“Matched by AI: same event as …”**, followed by the recorded reason. Waiting receipts appear in pipeline/report inspection. Reading these screens and saving settings remain provider-free.

## Operator review

Run either checked-in file through `scripts/rill-operator sql < file`; each contains one read-only SELECT. Edit its date literal for the review window:

- [story-match-review.sql](../../scripts/queries/story-match-review.sql) returns v2 rows with best p at least 0.5, including status, provider, probability, saved threshold/relation, `new_facts`, both report titles/publishers, reason and IDs.
- [story-match-health.sql](../../scripts/queries/story-match-health.sql) groups daily counts by prompt/provider/status/failure and counts p at least 0.5, p at least 0.7 and true `new_facts`.

During the seven-day shadow period, daily labels and operator confirmations belong in a local review log. Review every p at least 0.5 row and sample twenty lower-probability event/storyline rows per week. The proposed 0.7 rollout requires at least 75% same-event and no more than 5% unrelated labels among p at least 0.7 rows. Orchestration owns this review and the later threshold change.

## Verification limits

The checked-in replay fixtures contain 31 real Haiku answers. Tests verify exact prompt/state/schema conformance, parsing and identical best-candidate choices/probabilities, plus local scripted transport/admission/retry behavior, output-limit rejection and finite burst progress. They do not establish real-provider latency, calibrated probabilities or semantic quality. The lexical shortlist and representative-report selection differ from the replay's hybrid shortlist and require the live shadow review. The Python labelled replay remains a separate regression gate. Rollout Thinking setting verification remains an operator task.
