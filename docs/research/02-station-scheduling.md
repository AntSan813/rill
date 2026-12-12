---
implementation_checkpoint: 5bc6ec59f2e3f738bd72ab065ff07e1bdf33ef8b
tags:
- finalfm
- rill
- research
- private
paper: WP02
version: 0.1.7
status: Baseline preparation
baseline: d84281b
type: whitepaper
confidentiality: Private
evidence: Design hypothesis
implementation: Finite listening and exact completion delivered
validation: Engineering diagnostics; representative quality study pending
---

# WP02 — Listener-aware station scheduling

## Abstract

The station's objective is useful understanding with little unwanted repetition. Maximizing play time conflicts with a satisfying caught-up state. We propose a scheduler that enforces editorial eligibility, privacy, listener coverage and boundary rules before applying an optional relevance/coverage ranking. Its first implementation should be deterministic. More complex ranking must beat newest-unheard ordering and preserve the same user-visible guarantees.

## 1. Problem, definitions and current baseline

| Concept | Operational meaning |
| --- | --- |
| Eligible pool | Coverage candidates allowed by station/source/access and backlog policy; a candidate may still need its first script and immutable publication. Published candidates additionally retain exact publication and withdrawal state. |
| Delivered coverage | Exact publication completion by a listener in a station. Repeat suppression persists across sessions within that station; another station’s explanation remains eligible. A start, skip or partial play is not heard. |
| Freshness | A versioned policy distinguishing development time, first station eligibility and arrivals since a listener’s queue checkpoint. Fetches and reconfiguration cannot renew event age. |
| Active session | The current authority to continue playback. A pause, stop or replacement revokes that authority. |
| Caught up | No eligible unheard material remains under the stated policy. This is distinct from production delay and source failure. |

Inputs are the owner-approved station pool, immutable story/development/segment revisions, listener completions, current session token, arrival times and production states. Outputs are the next segment or a truthful preparing, caught-up, unavailable or stopped state, plus an inspectable selection reason.

At baseline commit `d84281b`, the producer and `internal/editorial/selection.go` apply deterministic coverage/freshness/relevance and topic/publisher diversity rules. That historical runtime rotated complete conversations after other eligible stories were visited. It recorded listening and completion but did not yet implement persistent listener-aware exhaustion. The reference implementation for the new target should be eligible newest-unheard ordering with explicit hard priorities, not the old replay policy.

Owner choices determine content eligibility and framing. Listener history and preferences may reorder within that pool. They must not import unwanted sources, bypass publication or silently turn a focused station into a generic recommendation feed.

### 1.1 Implementation alignment

Finite station listening implements per-station durable completion, immutable active playback, bounded preparation targets and Pause/Stop authority. The October 16 repository implementation selects ready eligible unheard recordings while higher-ranked pending stories prepare separately. Arrivals, fresh breaking, fresh and older unheard priorities apply within the ready pool and independently within the production pool. Hosted activation and representative quality measurements remain separate checks. Manual creator order applies within the existing priority classes. Story reference documents never expand heard coverage.

The runtime uses fixed relevance/diversity and stable story identity for final ties. The publication-ID tie-break described below is a proposed refinement, not the current comparator. Requested guests, key-point gain ranking and learned preference policies remain unimplemented experiments. Executed lifecycle checks establish the inspected engineering behavior, not the usefulness of the ranking or listener understanding.

### 1.2 Current preparation and admission contract

The server returns the saved `preparation_depth` (zero to two; default two), separate playback candidates and bounded `production_targets`. While an exact story is active, `ahead:true` admits a current production target, or a provider-free read of a cached candidate. Ordinary boundary preparation admits the selected playback candidate. The occurrence retains requested missing-work positions across readiness changes, errors, polls and pause/resume; ordinary completion of preparation cannot refill them and sweep the pending queue. Arrivals and fresh breaking coverage can replace targets under the existing replacement rule without interrupting the active immutable publication.

Ready playback and pending production can refer to different stories. A failed story remains unheard and visible with its saved safe status; it does not consume every later occurrence's production target. Pending arrivals remain counted when a ready fallback is adopted or preparation fails. Byte buffering remains bounded to the one immediate successor. Devices retain independent playback and shared completion history; there is no server occurrence/device preparation-slot ledger.

When enabled, self-hosted Temporal owns durable scheduling. Private SQLite receipts retain exact inputs, draft/review/correction results, original deadlines and provider-attempt caps. Repeated Play/status requests join the same operation. Review permits one corrective branch; unresolved dispatched calls remain uncertain and are not automatically repurchased. These are engineering contracts, not evidence that model review establishes truth or that listeners understand the story.

Production admission separately checks the overall administrator budget, assigned payer allowance, optional owner restriction and optional station restriction in one shared UTC window. These are estimated-dollar limits, not listener-selection slots or a provider-invoice ceiling. The [production admission contract](production-engine-contracts.md) defines reservations, settlement and retained charges. This alignment describes source behavior; release verification and live observations remain separate evidence.

## 2. Related work and research hypothesis

Lin and Bilmes model summary selection with coverage and diversity objectives exhibiting diminishing returns. This is a useful reference for marginal information value. It is not a ready-made solution to online station scheduling, and its optimization guarantees do not automatically transfer to changing arrivals, hard priorities, latency or this proposed score. [Lin and Bilmes (2011)](https://aclanthology.org/P11-1052/).

Hypothesis: within the hard priority classes, ranking by previously delivered coverage improves the useful points heard in a bounded listening prefix compared with newest-unheard ordering. For a fixed set of fully heard scripts, reordering alone cannot reduce their total repeated points; suppressing a publication or changing its script is a separate consequential intervention. Fresh-arrival delay can still depend on order even when all items are completed. Whether preference learning adds further value is a separate question. A focused recommendation/bandit literature review and exposure logging are required before any learned policy.

## 3. Scheduling contract

At a story boundary:

1. Verify active session identity, access, station publication/configuration and withdrawal state. A replaced callback cannot restart audio.
2. **Planned guest extension:** if an authorized requested guest is ready, select it first for its requester. Pending guests do not block ordinary listening. Multiple ready requests use a deterministic ready-time order, subject to later UX review.
3. Otherwise select the highest-ranked fully recorded eligible unheard story. New arrivals, fresh breaking coverage, fresh coverage and older unheard backlog retain their priority among ready candidates. Separately prepare the bounded highest-ranked pending targets. A corroboration, style edit or connector reconfiguration cannot reset event freshness.
4. If no eligible recording is ready, show Preparing or the saved production block/failure. Pending or failed unheard material is not caught up. A failed preparation cannot start a recursive series of new missing-work requests.
5. If nothing remains eligible and unheard, show We'll be back. Continue only the still-active session when new eligible media is ready. Stop/pause removes that authority; browser-blocked playback offers Resume.

Freeze the active story. Reconsider the successor when eligible arrivals change, and commit the next playback only at a boundary, with current-plus-two preparation targets. Pin its exact publication and media identity independently of the latest candidate pool: a newer development replacing a candidate does not create a playback boundary. An unscripted first item also needs an explicit authorized session-start path; the current analytics heartbeat requiring a segment cannot bootstrap it by itself. Replaced shared jobs may finish within already accepted limits but cannot autoplay via stale responses. No read-only inspection or waiting status generates filler speech. Source outages must remain distinguishable from true exhaustion.

The repository policy is `station-unheard-v2-ready-arrivals-24h`: readiness separates playback from pending production, and arrivals since the active run’s baseline lead, followed by fresh breaking coverage, coverage within 24 hours, then older unheard coverage inside the configured backlog horizon. These are explicit working defaults, not empirically optimized thresholds. Existing relevance/diversity rules and manual order apply within their priority class. Continuous new arrivals can starve old backlog within the ready pool: measure that trade-off rather than secretly overriding it with an age boost. A later explicit backlog action can address it.

**Implemented unit and arrival semantics.** Playback pins an immutable publication. Heard suppression uses `(station, story, development, treatment epoch, correction epoch)` with exact publication/segment evidence retained separately. Automatic coverage has a station-local development lineage. Style-only revisions preserve coverage; distinct authored treatments can advance their treatment epoch. Declared corrections remain pending and cannot advance coverage without a reviewed correction mechanism. Legacy segment-only history remains unknown rather than acquiring a guessed station mapping. Reference documents do not add heard coverage, and shared titles or claims cannot establish cross-station equivalence.

Keep underlying development time, first publication eligibility and listener queue checkpoints distinct. “New since this listener's last boundary” is a different fact from “recent news.” Within an active run, display polls, failed preparation and temporary ineligibility retain the known-coverage baseline. Starting a new station run establishes a new baseline with no incoming count for existing backlog. Source reselection, duplicate fetches and style edits cannot reset reporting age. Policy changes require an explicit version and comparison against the retained baseline.

**Waiting production authority.** The pure next-item decision returns selection/state/reason without provider side effects. An active listening session authorizes one exact selected story at a boundary and up to two successor preparation targets while that story plays. When waiting, a newly eligible selected item may trigger that work; a status GET cannot. Validate session, access, settings revision and allowance before admission and again before playback. Already accepted shared jobs retain bounded lifetimes; Stop/pause prevents further automatic preparation and stale autoplay. Devices retain independent playback with shared account completion history; there is no server device-authority or preparation-slot ledger.

**Confirmed readiness policy.** Ready unheard playback was adopted as the production policy. D29's earlier single-ready-item exception and strict blocking target are historical alternatives, superseded by continuous eligible ready playback with independently bounded pending production. Compare quality, urgent-arrival delay, fallback playback, preparation failures and spend under the adopted policy before making an empirical improvement claim.

![WP02 Listener scheduling.png](figures/previews/WP02%20Listener%20scheduling.svg)

**Figure 1. Historical strict-priority proposal, superseded by the October 16 readiness policy.** At an authorized playback boundary, the scheduler chooses within the permitted station pool, then reports readiness honestly. An unready selected story produces Preparing; an exhausted pool produces We’ll be back. Only an active session can continue automatically. Ready media still needs a successful playback start; browser-blocked audio offers Resume. Pending work, outages and passed unheard items are distinct from true exhaustion.

[Vector figure](figures/previews/WP02%20Listener%20scheduling.svg).

### 3.1 Pure decision core and proof scope

Let `P` be eligible coverage candidates, including automatic developments whose first script/publication is pending. Each candidate has an explicit coverage key; publication and exact media identity are optional until produced. Let `H(u,σ)` be accepted completed coverage keys, `U(u,σ)` the coverage keys of locally completed occurrences awaiting their exact server receipt, `S(run)` run-local passed coverage keys, and `A(run)` the singleton active coverage key or the empty set. Then `E = {p in P : coverage(p) not in H ∪ U ∪ S ∪ A}` is the next-item pool. Legacy unknown mappings do not enter `H`. A skip enters `S` without becoming heard; durable dismissal is separate future work. An unscripted eligible candidate remains in `E` and can produce Preparing.

For a frozen boundary snapshot, the runtime orders arrivals, fresh breaking coverage, other fresh coverage and older unheard coverage using the implemented 24-hour policy and retained known-coverage baseline. Existing relevance/diversity and manual order apply within each class, with stable story identity for final ties. Requested-guest priority and a publication-ID tie break are future extensions; a pending candidate has no publication ID to sort. Recency alone cannot replace arrival priority.

```text
decide(snapshot):
  if session is stopped/paused: return Stopped
  eligible = eligible_unheard(snapshot)
  ordered = ready_then_usable_pending_then_saved_failures(eligible, declared_policy)
  if current audio is playing: return Playing(current), proposed_successor=first_or_none(ordered)
  if ordered is empty:
    if reporting health is insufficient: return Unavailable
    if production is blocked: return Blocked
    if permitted unheard coverage remains only in passed items: return PassedForNow
    return CaughtUp
  selected = ordered[0]
  if exact_media_ready(selected): return Ready(selected)
  return Blocked if preparation is unavailable, otherwise Preparing(selected)
```

With those inputs and definitions, selection is deterministic; a covered key is excluded; an unready high-priority item is not mistaken for exhaustion; and Station A's history cannot suppress Station B because `H` is station-scoped. These are conditional logical properties. They do not prove that development labels are correct or that a listener understood the story. Source trouble can be displayed while existing eligible media remains playable.

### 3.2 Identity and production constraints

Heard coverage and media readiness have different identities. A wording edit can preserve coverage while changing spoken text. Ready audio must match the immutable publication/script/cast/provider identity; a coverage-key cache cannot establish that match. Current recording keys include `segment.ID`, so automatic reuse across a newly published context-only revision requires an explicit design, not an assumption.

**Historical one-successor contract.** The following paragraph records the prior preparation policy. Its occurrence-wide allowance and deferred-arrival descriptions are superseded by the current target-depth contract in §1.2; the original reasoning is retained as historical context.

The current-plus-one bound applies across requests. Repeated polling and concurrent boundary calls must reuse admitted work, not each start two more jobs. The effect boundary owns budget/reservation and outstanding-work state; it coalesces a replacement successor and validates session/configuration/access before admission. Pure decisions and GETs never start work. If A was already admitted as successor and B/C arrive during the same current story, their higher selection priority cannot authorize repeated speculative A/B/C recordings. The browser now retains one successor allowance for the active occurrence across pause/resume and arrival churn. A higher-priority late arrival waits for the next boundary when that allowance is already used. Provider-attempt admission remains a separate server control; this browser guarantee is not a global cross-device limit. An account cap alone cannot prove that playback bound. Already accepted shared jobs may finish within their existing bounds without acquiring playback authority.

Correction resurfacing remains a future reviewed operation: a creator declaration alone stays pending. Existing publication planning preserves correction lineage through style edits. Atomic publication supersedes its predecessor and records the replacement in one transaction; a failed transaction retains the prior state. The historical proposal counterchecks explain the constraints but do not validate an unimplemented correction-review workflow.

Completion must remain separate from audible wall-time analytics. Full playback of a three-minute segment at 2× lasts 90 wall seconds; an 80%-of-duration wall-time test would reject it. No such threshold is adopted. Implemented completion reports the exact finished occurrence independently of measured audible time. A durable per-account browser outbox retains its stable ID until the server acknowledges that exact receipt; retries cannot add a second completion. One active device, a 60-minute waiting cap and dropping existing diversity/priority rules are not implied by this paper.

## 4. Candidate ranking and preference signals

**Baseline first.** Begin with fixed station relevance and deterministic tie breaks. The following is an offline candidate, not a runtime requirement. For a finite, human-labeled key-point universe `C`, let `a(s,c)` be 1 when publication `s` explains point `c`, otherwise 0. Let `w(c) ≥ 0` be a declared fixed usefulness weight; begin with all weights 1 rather than fitting an unvalidated score. Let `D(u,σ)` contain the exact publications completed by listener `u` in station `σ`, and `covered(u,σ,c) = max_{p in D(u,σ)} a(p,c)`, with the empty maximum 0. Then:

`gain(s,u,σ) = Σ_{c in C} w(c)·a(s,c)·(1 − covered(u,σ,c))`

For a frozen set of publications, `f(S) = Σ_c w(c)·max_{s in S} a(s,c)` is monotone and submodular: adding a publication can only cover more points; if `A ⊆ B`, fewer uncovered points remain in `B`, so its marginal gain cannot be larger. This finite-set property does not establish an approximation bound for an online station with priorities, durations, arrivals and uncertain labels. Exact publication completion remains the production baseline; cross-publication point identity and usefulness require human labels before this experiment.

**What order can change.** Let `K(s) = {c : a(s,c)=1}` and hold the completed publication set `S`, each script and its duration fixed. Total repeated point occurrences are `R(S) = Σ_{s in S}|K(s)| − |∪_{s in S}K(s)|`. Both this quantity and the sum of story durations are invariant to permutation. This excludes transitions, preparation delays, withdrawals and other changes to what is actually played. For `s1={c1,c2}`, `s2={c2,c3}`, `s3={c3,c4}`, playing all three gives two repeats in any order. After `s1`, a listener stopping after one more story hears four distinct points through `s3`, versus three through `s2`. That prefix benefit is testable. Removing stories to reduce total repetition needs a separately reviewed suppression policy.

Compare raw gain and duration-normalized gain only within the selected priority class. Short scripts must not win through omitted context. Readiness and cost cannot override privacy or exact heard/publication eligibility. Arrival priority applies within the ready pool and separately within pending production; delivery is not proof of comprehension.

Completion records exact delivered coverage within the station. Skips and partial plays do not mark a story heard; absence of listening is not dislike. The candidate gain formula must use that same station scope. Cross-station semantic suppression is deferred: Station B may offer its explanation after Station A has been heard. Creator originals remain explicit eligible content, with no special breaking status for new wording.

Preference inputs begin with bounded explicit choices and optional reasons. A delivery complaint changes format evaluation, a factual complaint enters triage, and an unqualified thumbs down is a weak relevance signal. Do not train a truth classifier from popularity.

## 5. Evaluation protocol

Use deterministic traces containing quiet periods, arrivals during backlog, corrections, duplicates across stations, ready/pending guests, source failure, production latency, pause/stop, cancellation and changed access. Invariant traces require the specified outcome; an average utility score cannot excuse a private-data leak or stale restart.

Compare newest-unheard baseline, station relevance/diversity, coverage gain and bounded preference variants. Hold arrival traces and availability conditions constant for offline comparisons. Simulated preferences test mechanics only; actual relevance requires blind judgments or observed user feedback.

Measure redundant listening, supported useful developments covered per minute, urgent-arrival delay, topic breadth, backlog starvation, preparation interruptions, guest wait, cache reuse, complete cost and time to caught up. Track whether listeners report understanding and return voluntarily. Zero-duration sessions and uncaught-up sessions need separate denominators; short sessions are not automatically success.

Ablate coverage, diversity and preference terms independently. Use listener/event-level uncertainty and the shared protocol. The first invited cohort supplies qualitative failures, not causal proof that ranking improved retention. Freeze success and non-regression bounds before holdout comparison.

## 6. Implementation implications

Finite selection, immutable active playback, shared recordings, boundary transitions and exact completion delivery are implemented. The player exposes Preparing, We’ll be back, unavailable/blocked conditions and stopped state without replaying exhausted coverage. Historical shows and recordings remain readable. Legacy completions with unknown station mappings do not suppress inferred coverage.

Read-only selection and explicit preparation share eligibility and scoring rules. Admitted work may finish into the shared cache after a browser stops waiting, while Pause, Stop, account changes and replaced runs prevent stale automatic playback. The browser retains up to the configured number of pending production targets per occurrence, independently of ready playback and monetary admission. Readiness and errors cannot refill an occurrence's consumed positions; permitted arrival replacements do not erase previously admitted shared work.

Requested private guests, empirical key-point ranking and learned preferences are separate additions. None requires replacing immutable publication or recording storage. A candidate should first consume frozen arrival/availability traces and report decisions alongside the current deterministic policy.

## 7. Status, limitations and next step

**Historical lifecycle evidence.** The following results include the earlier one-successor fixture policy. They are not verification of the revised two-successor policy.

**Results: engineering lifecycle checks executed; no scheduler quality comparison.** Local fixtures cover arrivals, waiting/resume, current-plus-one preparation, exact retries, legacy mapping and playback cancellation. They do not establish real-device behavior, optimal ranking or listener comprehension. Next: compare policies on fixed traces and independently labeled useful points while retaining hard access, freshness and playback invariants. Coverage labels can be wrong, and continuous arrivals can starve backlog. Keep the simpler policy unless an alternative improves the measured listening experience.

## Road-trip design requirements

The October 11 field report motivates consumption-sensitive selection: an unheard listener receives the current complete explanation, while a listener with exact completed coverage can receive a meaningful continuation. The confirmed scope is each listener's exact station history; one person's completion cannot switch the whole station to follow-ups. Preserve the pinned active publication, shared immutable recordings and retained production charges; an unconsumed selection may be superseded, never rewritten in place. Any proposed scheduler must retain exact completions, the confirmed ready-unheard policy with arrival priority among ready candidates, bounded preparation and Stop/account cancellation. Local connection recovery does not establish background-device reliability. See the field findings.

## References

1. Lin, H., and Bilmes, J. (2011). [A Class of Submodular Functions for Document Summarization](https://aclanthology.org/P11-1052/). *ACL-HLT*, 510–520.

The references establish starting baselines and evaluation methods; they do not establish novelty or performance for this proposal. See the shared research protocol for reproducibility and release gates.


## Related documents

