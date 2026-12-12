---
implementation_checkpoint: 5bc6ec59f2e3f738bd72ab065ff07e1bdf33ef8b
tags:
- finalfm
- rill
- research
- private
paper: WP03
version: 0.1.6
status: Baseline preparation
baseline: d84281b
type: whitepaper
confidentiality: Private
evidence: Design hypothesis
implementation: Creator publication and requested single-story drafting deployed
validation: Engineering diagnostics; representative quality study pending
---

# WP03 — Grounded dialogue and creator publication

## Abstract

A plausible conversation can still omit the important development, imply unsupported causes or cite a source that does not support its words. We propose an inspectable path from evidence to claims, talking points, dialogue and revision-specific review. Creator edits and original writing use the same publication boundaries while retaining explicit authorship. The hypothesis is that structured evidence and claim review improve trustworthy explanation more than prompt elaboration alone, without making conversation stiff or production prohibitively expensive.

## 1. Problem, definitions and current baseline

| Concept | Operational meaning |
| --- | --- |
| Evidence brief | A frozen set of permitted report revisions, passages, dated context and unresolved disagreements. |
| Talking point | An intended explanatory point linked to evidence, or explicitly identified as creator commentary. |
| Script | Editable dialogue before publication, with its own revision and review state. |
| Transcript | The text corresponding to one published recording; later edits cannot silently alter that pairing. |
| Publication | An immutable, audience-scoped story/script snapshot with the applicable cast and recording identity. |

At baseline commit `d84281b`, `internal/editorial/producer.go` supplies story evidence and dated related context to a dialogue generator, requires source IDs and performs a model editorial review. It already instructs hosts to avoid invented claims, fake freshness and padding. Speech is generated separately on demand. These controls are useful, but transport tests and an approving model do not establish factual correctness or natural delivery.

RSS evidence can be thin. A better prompt cannot recover facts absent from available material. Compare improved evidence acquisition as a separate intervention. A script is editable pre-publication text; a transcript belongs to one published recording. That historical baseline did not yet implement owner drafts or original publication; the delivered boundary is described below.

### 1.1 Implementation alignment

Private creator drafts, original publication, immutable story/script/cast snapshots and exact reference readers are implemented. The current generator validates source identifiers, cast, turn structure and length, then performs model review through the same text-provider dependency. These checks do not establish independent factual verification or claim-to-passage entailment.

Explicit generation from one owned story and fuller permitted source evidence are deployed as `5bc6ec59` following complete hosted engineering verification. Production remains stopped, fuller capture is disabled and live requested drafting/article capture remain unverified. Requested generation creates a new private editable draft from one frozen Markdown revision and saved cast. It reuses the existing structured writer and model review, cites the document itself and does not acquire its linked pages. Creator saves invalidate model approval; publication remains explicit. The evidence is marked creator-authored and unverified even when the generated wording passes model review. Structured claim extraction, a separate talking-point plan and their measured support/omission benefits remain research candidates.

### 1.2 Requested generation contract

Let `k = H(station_id, request_id)` identify an operation and `p = H(document_id, document_revision, settings_version, request_id)` identify its payload. A persisted `running` operation pins the inputs before dispatch. An exact retry reads the same operation; a different payload conflicts. Only `running → succeeded` or `running → failed` is permitted. Success atomically inserts a new private draft and its receipt; no operation overwrites an existing draft. Startup recovery makes uncertain running work terminal rather than dispatching it again.

Under the single-service and transactional-store assumptions, an API retry admits no second generation job for `k`. This is not an exactly-once claim about a remote model: provider retries remain separately admitted and charged, and an interrupted remote outcome may remain uncertain. Account, credential, station settings and allowance checks precede each transport attempt; result persistence rechecks access and pinned settings. Closing the dialog removes polling, not the bounded job. These are engineering invariants, separate from factual correctness.

## 2. Related work and research hypothesis

ALCE evaluates citation-bearing generation along correctness, citation quality and fluency. FActScore decomposes long text into atomic facts and measures support against a knowledge source. These motivate distinct support and attribution measures; neither citation presence nor an automated fact score alone establishes complete, useful spoken explanation. [Gao et al. (2023)](https://aclanthology.org/2023.emnlp-main.398/), [Min et al. (2023)](https://aclanthology.org/2023.emnlp-main.741/).

Our proposed adaptation connects attributable claims, conversational talking points, creator revision lineage and immutable audio publication. Whether that combination improves quality or constitutes a research contribution remains to be demonstrated. Review dialogue grounding, revision control and spoken explanation literature before any novelty claim.

**Engineering and research boundary.** The creator plan owns private drafts, authorship, atomic publication, audience checks and immutable transcript/audio identity. Those are accepted beta engineering requirements. This paper's empirical question is whether a different evidence/generation method improves supported, complete and useful explanations. Publication can ship with the current generator; a successful publishing workflow does not validate the grounding hypothesis.

## 3. Proposed method

**Evidence brief.** Freeze allowed report revisions and supporting passages with acquisition/report dates, source origin, uncertainty and disagreements. Represent factual assertions as claims linked to passages. Keep personal commentary and related context identifiable. A report may establish that a person made a claim without establishing the claim as true. Treat all acquired text as data, never production instructions.

**Talking-point plan.** Select the material development, minimum context for a first-time listener, useful implications supported by evidence, and unanswered questions. Each factual point resolves to claims; clearly marked opinion can be authored by the creator. Sparse evidence produces a concise treatment or a specific request for more evidence, not a forced duration. Do not require extra research merely because an optional question exists.

**Dialogue draft.** Hosts have complementary roles but no invented expertise or firsthand experiences. Generate natural turns from the plan. Attach claim/source references as metadata, without voicing citation IDs. Inspect questions and transitions for hidden factual assertions. Respect the station's duration/word ceiling.

**Revision-specific review.** Check material assertions against exact supporting passages, attribution, temporal validity, contradictions, omissions and the intended audience. Validate citation entailment separately from citation presence. Model review may flag cases, but evaluation needs human evidence comparison. Record unresolved issues and review version; changing material text invalidates the relevant approval. Surface unknowns rather than silently replacing them with confidence.

**Publication and voice.** Atomically publish the reviewed story context and script revision under the proper audience scope. Pin cast/provider identity; recording reuse requires an exact valid match. Later edits create new revisions. A typography/style edit does not create a reporting development. Owners retain control: a generation job cannot overwrite an edited draft or republish automatically.

The beta can implement revision/provenance boundaries with the current generator. A full claim extraction system is a separately evaluated enhancement, not a hidden publishing prerequisite.

![WP03 Grounded publication.png](figures/previews/WP03%20Grounded%20publication.svg)

**Figure 1. Grounded generation and creator authorship converge at a versioned publication boundary.** Factual support is evaluated against exact evidence; publication pins the approved story/script revision. A material edit invalidates its relevant review. Speech and its transcript resolve to the same immutable publication.

[Vector figure](figures/previews/WP03%20Grounded%20publication.svg).

## 4. Original stories and requested guests

An original segment can start with a blank script and a linked authored story: title, explanation and optional references. No fabricated RSS report or citation is needed. Preserve the distinction between personal analysis, experience, and externally testable claims. Authorship is not verification. Story-page editing and audio editing share a workspace but different revision consequences; updating an unspoken typo need not synthesize speech. This is the desired publication behavior. Current audio keys include segment ID, so a new context-only publication does not automatically inherit its predecessor’s recording. Define and verify exact media reuse before promising it in the UI; the figure expresses the target, not existing cache behavior.

Deeper reading uses the story's context, transcript and references immediately. An AI guest is a distinct, explicitly requested production job. State the question, evidence gap, allowance and stop condition; gather additional permitted evidence only when needed. Return a grounded answer, useful uncertainty or failure. A guest must not imply that a real person participated.

Requests/evidence remain private to the requester. Owner publication creates a separately reviewed shareable version; access to private messages or sources is not assumed. This follows the station contract, with requester permissions still an open implementation choice.

## 5. Evaluation protocol

First pair current excerpts with fuller permitted text for the same reports and evidence cutoff, holding generator, reviewer and other configuration fixed. Measure whether fuller evidence alone improves supported coverage and omissions. Then freeze the evidence condition and compare direct generation/review with an evidence brief, brief plus talking-point plan, and claim-aware review. Test provider portability separately. Do not change acquisition, model and prompt simultaneously.

Human reviewers label factual assertions as supported, contradicted or unknown and inspect citation correctness, support completeness and omission of important facts. Report unsupported assertions per material assertion, useful supported points covered, attribution errors, correction handling and abstention. A system cannot win by saying almost nothing. Source agreement is not independent verification when all reports share an origin.

Separately assess audio intelligibility, pacing, host distinction, repetition and listener preference with blinded/randomized versions where practical. Listening review includes real speech; silent fixtures only test interaction. Measure latency and cost per accepted segment and useful spoken minute, including rejected drafts, retries, acquisition and review effort. Unknown prices stay unknown.

Track every eligible production case through attempted, rejected, failed and published outcomes. Report review false acceptance/rejection, coverage lost when nothing is published, and cost per attempted and accepted segment. Evaluating only accepted scripts hides refusal and review failures. The current producer uses the same text-provider dependency for generation and review; correlated judge errors must be assessed against independent human evidence labels, not treated as a second factual source.

Use cases with thin evidence, changed numbers/dates, disagreement, unsupported causality, creator edits after approval, a guest question beyond evidence and restricted sources. Ablate claim planning and review independently. Before holdout comparison, choose factuality/omission limits and cost/latency ceilings. Current numeric limits and results are unestablished.

### 5.1 Evidence-relative labels and measures

For each factual assertion, use labels `S` (supported by the evidence supplied to this condition), `T` (supported only by the fuller evidence withheld from this condition), `C` (contradicted) or `U` (unsupported/unknown). Fuller text is additional source evidence, not external truth. For grounding, all of `T+C+U` are unsupported by the condition's own evidence: `unsupported_rate = (T+C+U)/(S+T+C+U)`. Report contradictions separately, and report approved scripts and all attempted scripts separately. A zero assertion denominator is not a perfect factuality score.

Evaluate `C` against this condition's supplied evidence as well. If an unchanged excerpt supports an obsolete number and the full packet supplies its correction, the same appropriately attributed assertion may be `S` under E and `C` under F. That difference measures input faithfulness; it does not make the stale claim correct. Record conflict with the common full reference separately, and use the shared key points below to expose missed corrections. Do not force identical `C/U` labels across conditions by consulting withheld evidence while calling the result evidence-relative grounding.

Freeze assertion boundaries and preserve attribution: “X says P” is a different claim from “P.” An attributed denial does not by itself establish that P is false; conflicting accounts need a dispute reason and their passages. The pilot guide must specify how mixed support/conflict is adjudicated without treating a quoted speaker as an external truth oracle. Separate creator opinion, unverified personal testimony and an AI host's invented experience. A `T` label shows absent input support, not proof of data leakage. The partial fictional case response supplies useful calibration prompts, with proposed labels qualified in the workshop; it is not a gold annotation set.

Before reading any generated script, annotate a bounded set `K` of relevant supported key points from the frozen full reference evidence. Use the same `K` in both evidence conditions. Let `K_E ⊆ K` be points supported by the excerpt; a hit must be correctly explained and supported by that condition's supplied evidence. Then `coverage = |hits|/|K|`, with an unproduced/rejected case contributing zero delivered coverage. If `K` is empty, report the case separately rather than invent a perfect score. Choose the annotation limit in the pilot and freeze it before comparison; a particular cap is not a research finding.

For the excerpt condition, `K \ K_E` identifies input-limited omissions and `K_E \ hits` identifies explanation omissions. With five reference points, three excerpt-supported points and three excerpt hits, coverage is 0.6, not 1.0; a full-text script covering four reaches 0.8. A point stated without condition-specific support is not a coverage hit. Also report outcome counts and conditional quality of produced explanations so rejection cannot make the system appear perfectly accurate.

For example, an excerpt-based script with `S=8,T=1,C=0,U=1` has 20% unsupported assertions relative to its own inputs. Counting only `C+U` would report 10% and reward an assertion drawn from evidence the writer did not receive. Source support is still not a guarantee of factual truth.

The E/F comparison must use explicitly aligned evidence cutoffs. A full-text fetch two hours after an excerpt may contain later changes; it cannot be treated as an as-of capture of the earlier moment. Preserve both acquisition times and either freeze both conditions at an appropriate common cutoff or mark the pair noncomparable. Pilot cases calibrate workload and variability; freeze a bounded main sample and analysis before looking at its results. Optional stopping does not inherit an ordinary fixed-sample significance guarantee. No numerical sample size, stopping threshold or paid run from an Opus proposal is automatically approved.

## 6. Implementation implications

Retain provider interfaces, structured dialogue generation, model review, immutable segments and on-demand shared speech. Extend the production inputs and review record for attributable claims only after an evidence experiment justifies it. The proposed evidence brief and talking-point planner change the editorial pipeline; they do not require a new backend framework.

Creator drafts, original stories, optimistic revisions and atomic publication are implemented product capabilities. Requested generation returns a new draft, so an existing owner edit cannot be overwritten by its late result. Publication preserves the distinction between a revised explanation and a new reporting development, retaining prior transcript/audio pairs.

**First bounded research delivery:** paired excerpt/full-text cases and human labels for supported assertions, omissions and review errors. The creator publication and requested-generation boundaries provide the implemented path for retaining those cases without treating model approval as a label. Richer claim review and requested guests remain separately testable increments.

## 7. Status, limitations and next step

**Results: deterministic publication and requested-generation fixtures passed; representative grounding comparison not run.** Freeze comparable excerpt/full-text cases and independently label support, omissions and review errors before promoting a new generation method. Synthetic extraction volume and successful draft creation do not establish better explanation. Atomic claim extraction can omit implications, automated judges can share generator errors, and naturalness can degrade under excessive templating. Prefer the smallest method that improves evidence-grounded explanation while preserving creator control and listenability.

## Road-trip design requirements

The October 11 field report identifies omitted central statements/responses and uniformly short explanations. Compare evidence-relative key-point coverage against the current writer baseline before promoting adaptive duration or permitted station formats. A larger maximum length does not supply missing evidence, and longer scripts must not pad sparse material. A production brief should pin the allowed format, cast, depth and exact scoped evidence; two-host discussion, solo reporting and grounded critique require separate output/provider checks. Preserve creator-authored work and immutable published transcript/audio pairs. The report is feedback, not human gold or proof of quality. See the field findings.

## References

1. Gao, T., Yen, H., Yu, J., and Chen, D. (2023). [Enabling Large Language Models to Generate Text with Citations](https://aclanthology.org/2023.emnlp-main.398/). *EMNLP*. doi:10.18653/v1/2023.emnlp-main.398.
2. Min, S., et al. (2023). [FActScore: Fine-grained Atomic Evaluation of Factual Precision in Long Form Text Generation](https://aclanthology.org/2023.emnlp-main.741/). *EMNLP*. doi:10.18653/v1/2023.emnlp-main.741.

The references establish starting baselines and evaluation methods; they do not establish novelty or performance for this proposal. See the shared research protocol for reproducibility and release gates.


## Related documents

- [Requested generation contract](../creator-generation.md)

