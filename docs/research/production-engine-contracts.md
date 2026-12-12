---
type: research-note
status: Design
version: 0.1
confidentiality: Private
evidence: Code inspection and illustrative cases; no new empirical results
scope: Engine contracts and creator integration
implementation: Creator API and owner controls verified; producer and writer extensions proposed
aliases:
- Producer algorithm
- Writer algorithm
- Transcriber engine
tags:
- finalfm
- rill
- research
---

# Production engine contracts

The factory has two editorial responsibilities: **the producer chooses useful coverage; the writer composes supported dialogue**. Acquisition supplies evidence. Publication freezes the result. Voice rendering and playout deliver it. These responsibilities are logical boundaries inside the current service, not a proposal for separate services or autonomous agents.

This design companion maps the current creator reference/API foundation and proposed producer/writer interfaces to code. It supplements the four whitepapers without claiming a fifth algorithmic pillar, new benchmark results or a novel method.

## Content and completion contract

A Story is an evolving reference document. A Segment is an authored conversation; a Publication freezes a playable version. A station queue entry selects a publication, while an exact completion records the segment that finished for that listener and station.

Let $R(p)$ be the story references attached to publication $p$, and $C(u,s)$ the completion facts for user $u$ at station $s$. Completing an exact playback occurrence $o$ records:

$$C'(u,s) = C(u,s) \cup \{(o,p,\operatorname{segment}(p))\}.$$

The set operation illustrates an idempotent fact, not a database schema. The server must validate the exact occurrence and receipt. Repeating the same occurrence adds no second completion; a deliberate replay can have a new occurrence. There is no fan-out from this operation into $R(p)$.

Reference overlap alone never proves equivalent listening:

$$R(p_1) \cap R(p_2) \ne \varnothing \;\not\Rightarrow\; \operatorname{completed}(u,s,p_2).$$

The current automatic path identifies equivalent coverage with a station/story/development/treatment/correction key. The implemented reference extension preserves that behavior and immutable history. A maintainer's additional references do not enter that key, suppress standalone treatments, or advance a story's reporting development. Account-owned documents have immutable revisions; publication pins authorized selected/copied reading snapshots while retaining the existing primary story/context identity. Copied evidence preserves its audience without mutable-library access. No set of covered stories, transcript semantic overlap detector or generalized coverage migration is introduced.

Style revisions retain the existing equivalent-publication suppression behavior. Segment completion and equivalence between revised versions of the same segment are separate from the stories linked as reading material.

## Producer engine



### Boundary

| Input | Purpose |
| --- | --- |
| One story revision and exact supporting evidence | Primary reporting assignment for the automatic path. |
| Station snapshot | Permitted sources/categories, hosts, curation settings and settings version. |
| Prior station publication | What this station last explained and the evidence supporting it. |
| Policy, clock and production eligibility | Explicit deterministic decisions, versioning and operational limits. |

| Outcome | Meaning |
| --- | --- |
| Excluded / blocked | Not authorized, not subscribed or production unavailable; retain an inspectable reason. |
| Defer | Evidence or materiality is unresolved; do not create filler. This semantic abstention is a proposed capability. |
| Reuse | An eligible immutable conversation already serves this coverage. No writer call is needed. |
| Produce | Create a one-story writing brief with supported talking points, angle, urgency and length constraints. |

For proposed explicit source/category rules $Q_s$ of station $s$:

$$\operatorname{routes}(x,s) = \operatorname{authorized}(x,s) \land \bigvee_{q\in Q_s} \left[\operatorname{sourceMatch}(x,q) \land \operatorname{categoryMatch}(x,q)\right].$$

The conjunction belongs inside each rule. Two independent lists must not silently create an unintended cross-product. The exact rule editor, wildcard behavior and migration from current topics/source selection remain D39 decisions. Routing is not a materiality score, and a reference link is not a source subscription.

### Decision procedure

```text
plan(story_revision, station_snapshot, prior_publication, policy, now):
    if not authorized_and_routed(story_revision, station_snapshot):
        return Excluded(reason)
    if publication_mode_requires_owner_authorship(station_snapshot):
        return Excluded("automatic production not enabled")

    baseline = prior_publication.reporting_snapshot if present
    change = assess_change(baseline, story_revision, policy)
    reusable = compatible_published_conversation(story_revision, station_snapshot)

    if change is unchanged and reusable exists:
        return Reuse(reusable)
    if change is unresolved:
        return Defer(reason)
    if baseline exists and change is unchanged:
        return Defer("no new reporting; no compatible reuse")
    if not production_eligible(station_snapshot):
        return Blocked(reason)

    return Produce(brief_for_one_story(
        pinned_evidence, supported_talking_points, resolved_cast,
        station_settings_version, angle, urgency_reason, word_ceiling))
```

This is a proposed editorial decision table, not a replacement for the current generation/cache compatibility logic. Explicitly commissioned changes of format or cast may need a fresh rendition of unchanged reporting; they must retain editorial age and equivalent-coverage identity. Cached authorized audio remains readable when new production is blocked. Provider admission, retries and accounting are enforced again at dispatch, not inferred from a prior planning result.

Story classification and routing can normally be reused, but category changes, source changes and revised subscriptions require reevaluation. A story edit is an input event; it never broadcasts a rewrite command to every maintainer segment that references it.

### Current baseline and research boundary

Current acquisition materiality lives in `internal/curation/developments.go`, before the producer prepares a script. An unchanged normalized title/excerpt is not a development. A changed existing report qualifies conservatively. An additional report with the same normalized excerpt is corroboration. Otherwise, for the current report's distinct token set $T$ and known evidence tokens $K$:

$$n = |T \setminus K|,\qquad \operatorname{qualifies} = (n \ge 3) \land (5n \ge |T|).$$

These are counts of tokens, not a probability or factual-confidence estimate. The integer comparison avoids division for an empty set. It can overvalue paraphrases and miss a one-word reversal. The agent-session pilot instead consumes explicit reviewed work-item/development labels; it is not evidence of an automatic semantic detector.

The target producer should assess meaning against the station's last explained state: new facts, changed outcomes, corrections, contradictions and resolved uncertainty. That improvement belongs to WP01 evaluation. Moving the function into a Producer interface does not establish its accuracy. The simplest comparator remains the existing heuristic plus reviewed examples.

## Writer engine



### Boundary and procedure

A writing brief includes one lead story on the automatic path, immutable permitted evidence, useful talking points, prior station coverage for an update, resolved hosts, a writing profile and length constraints. Related context may support the explanation without creating additional listening units.

```text
write(brief, writer_profile, provider):
    pin evidence, cast, settings and provider identity
    enforce production admission for each generated transport attempt
    draft = generate_structured_host_turns(brief, writer_profile)
    if invalid_hosts_or_turns_or_references(draft): return Failed(reason)
    if word_count(draft) > brief.word_ceiling: return Failed("length")
    review = assess_claim_support(draft, brief.evidence)
    if review fails or is unavailable: return Failed(reason)
    return ReviewedDraft(draft, exact_inputs, actual_review_provenance)

publish(reviewed_or_creator_draft, expected_revisions):
    check ownership, evidence audience and current settings/version
    atomically freeze script, cast, references and actual review status
    return exact_publication
```

Drafting and review are separate requests. The current implementation uses `TextProvider.GenerateJSON` for both; it does not establish an independent second-model fact check. Model approval cannot prove truth or natural pacing. Deterministic citation checks establish valid references, not that a reference logically supports a claim. Human review and representative examples remain necessary.

The current writer validates 2–24 speaker turns, checks the configured cast and cited source IDs, enforces the word ceiling and rejects a failed editorial review. It has transport retries, not a general autonomous rewrite loop. Automatic repair is not part of this proposed first slice.

At the current nominal speech rate $r=150$ words/minute:

$$W_{max}=\left\lfloor D_{max}r/60\right\rfloor,\qquad \widehat{D}=\left\lceil 60W/r\right\rceil.$$

$D_{max}$ and $\widehat{D}$ are seconds; $W$ is script words. The estimate is not an audio-duration guarantee. A 180-second ceiling gives 450 words. The proposed extremes would give 37 words at 15 seconds and 3,000 words at 20 minutes; the current ceiling setting supports 60–600 seconds, and these extreme formats are not implemented. The upper extreme also needs review of turn limits, pacing, provider limits and speculative voice cost. A target length never justifies padding sparse evidence.

A maintainer may submit a finished script with multiple story references. It bypasses automatic selection and generation, preserves authored wording and retains its actual review status. It does not acquire a model-reviewed label merely by passing structural validation. Single-story requested drafting is deployed as an explicit creator API operation. Standalone requested review remains future work. A future generated multi-story assignment, if offered, must be an explicit maintainer action; automatic aggregation remains out of scope.

## Publication, voices and station playout

Publishing a script does not call speech providers. Active listening requests an exact authorized recording. Recordings are shared by the existing immutable script/cast/provider identity. During active playback the browser targets the next two server-selected stories for writing, review and speech. Arrivals can replace those targets while earlier shared work retains its bounded lifetime; this does not establish a lifetime two-recording bound across arrival churn or devices. A creator queue API must join this path instead of eagerly voicing the entire queue.

Breaking arrivals take the next segment boundary and never interrupt current speech. Recheck the next selection at the boundary; preserve Pause/Stop fences. Current selection classes are arrivals, fresh breaking, fresh and older unheard. Competing breaking arrivals, private guests and owner pins require explicit arbitration before broader queue controls ship. This design does not claim the existing ranking already implements every future conflict rule.

Manual station programming is implemented as exact-publication membership and order within those existing listening classes. It adds no breaking flag, changes no coverage/age, preserves active playback and exact completions, and makes no provider request. Scoped machine access remains restricted to its origin-station documents, including copied evidence and operation receipts.

Shared production answers “what can this station publish?” Listener selection answers “what should this account hear next?” Completing a segment changes listener history, not the station's story reference documents or another listener's queue.

## Worked checks

| Input / event | Required result |
| --- | --- |
| Automatic story receives a duplicate report | Retain evidence; reuse eligible publication without fresh coverage or filler. |
| A test result changes from passed to failed | Candidate material change despite little added text; baseline failure must be measured. |
| Several small edits accumulate since the last segment | Compare with the last published reporting snapshot, not just the preceding edit. |
| Maintainer segment M links stories A, B and C | Completing M records M; standalone segments about A, B and C remain independently eligible unless already completed for another reason. |
| A and B overlap in the reference lists of two distinct segments | No completion or equivalence follows from that overlap. |
| A linked story changes after M is published | M stays immutable; latest authorized reference remains discoverable; no automatic rewrite of M. |
| Only the phrasing or cast of equivalent coverage changes | Preserve editorial freshness and the existing repeat-suppression contract. |
| A creator submits a finished script | Validate and preserve it; do not silently invoke the writer. |
| Breaking segment becomes eligible during a 20-minute segment | Finish active audio, then select breaking next under the accepted priority policy. No mid-segment interruption. |
| Stop occurs during a provider request | A late response cannot restart playback; existing server-job/caching limits still apply. |

These are specification examples, not executed tests or proof of semantic quality.

## Implementation boundary

The numbered delivery checkpoints retain the deployment observations from their original releases. Current runtime verification is recorded in Verification.

1. The current foundation reuses ownership, creator drafts, immutable publication, provider adapters, voice jobs and exact completion receipts.
2. Revisioned story-document access, exact selected/copied references, scoped provider-free creator APIs and bounded manual programming are implemented with owner controls and frozen reference readers. Complete hosted verification and production deployment have passed.
3. Reference expansion is absent from heard-state updates. Primary story identity, equivalent style suppression and existing automatic production remain unchanged.
4. Explicit requested drafting is deployed as `5bc6ec59` following complete hosted engineering verification and provider-free current-data migration. Production remains stopped, and no live requested draft/model call is verified. Separate producer/writer profiles remain future work, justified by a concrete second implementation. Keep pure decisions separate from I/O; avoid a plugin runtime or workflow framework.
5. Semantic materiality changes still require WP01 evaluation. The foundation establishes storage/access contracts, not empirical algorithm quality or a replacement baseline.

### Current estimated-dollar production admission

With production controls enabled, each generated transport attempt reserves estimated cost in the existing usage ledger before dispatch. Invited mode enables these controls. One immediate SQLite transaction derives the persisted station payer, snapshots configured rates and checks four applicable scopes: the overall administrator budget, assigned payer allowance, optional owner restriction and optional station restriction. Every scope must fit its existing charges plus the new reservation. Preliminary job admission does not replace fresh checks at each actual attempt and retry; writing, review, speech, host segues and auditions use the same gate.

All restrictions share the administrator's start-inclusive, end-exclusive UTC window. Owner use follows immutable reservation payer identity; station use includes every charge pinned to that station within the window, including earlier payers after ownership changes. Raising, lowering or clearing a restriction never erases consumed, reserved or unknown charges or changes the window. An absent restriction inherits its parent; zero stops new production in that scope. Listening to another owner's station continues to charge that station's persisted payer. Budget reads and saves remain provider-free and preserve authorized cached playback.

Estimates depend on configured rates and request bounds. Uncertain outcomes retain reservations. Settlement records reported cost even when it exceeds the admitted estimate and places the window over budget; subsequent admission blocks. These controls do not certify provider invoices, a hard realized-spend ceiling or non-increasing settlement. Exhausted owner and station restrictions require explicit recovery. There is no automatic refill. The [Production controls](../production-controls.md) contract defines reservation assumptions and settlement; this implementation alignment establishes no new empirical result or release verification.

## Public and private boundary

| Publishable contract | Private implementation |
| --- | --- |
| Story/segment schemas, revision rules and authorization | Matching features, development heuristics and weights |
| Explicit production, publication and queue operations | System prompts, brief construction and ranking policies |
| Coarse outcomes and actionable failure reasons | Tuning traces, evaluation corpora and research comparisons |
| Supported station/profile settings and playback guarantees | Model-specific optimizations and experimental candidates |

Creators should be able to replace their own upstream workflow without receiving internal algorithms. The quality advantage still requires measured usefulness and creator adoption; secrecy alone is not evidence of defensibility.

## Research alignment

- WP01 owns evidence changes and meaningful reporting developments.
- WP02 owns listener selection and equivalence of published treatments. The maintainer reference-only extension does not introduce multi-story completion.
- WP03 owns grounded briefs, scripts and immutable publication.
- WP04 owns acquisition and permitted source scope; category/source route design stays explicit.

Current runtime manuscripts and figures remain descriptions of their stated baseline. Their coverage terminology must not be interpreted as a new reference-expansion rule. Revisions needed for a shipped creator API follow its selected contract and measured evidence.

## References

- [Current creator API contract](../creator-api.md)
- [Production admission and limits](../production-controls.md)
- [WP01](01-story-developments.md)
- [WP02](02-station-scheduling.md)
- [WP03](03-grounded-dialogue.md)
- [WP04](04-source-curation.md)
