---
implementation_checkpoint: 5bc6ec59f2e3f738bd72ab065ff07e1bdf33ef8b
tags:
- finalfm
- rill
- research
- private
paper: WP01
version: 0.1.5
status: Baseline preparation
baseline: d84281b
type: whitepaper
confidentiality: Private
evidence: Design hypothesis
implementation: Scoped evidence history; lexical decision baseline
validation: Engineering diagnostics; representative quality study pending
---

# WP01 — Story identity and meaningful developments

## Abstract

A station should explain a new development once, while remaining able to cover corrections and genuinely changed circumstances. Headline similarity alone cannot distinguish the same topic, the same event and the same information. We propose separating event identity, evidence revision and material development, with attributable claims and conservative uncertainty handling. The research question is whether this reduces false updates and duplication without hiding important developments at an acceptable processing cost.

## 1. Problem, definitions and current baseline

| Concept | Operational meaning |
| --- | --- |
| Report revision | A frozen observation of source content at a known acquisition time; it can contain several assertions or events. |
| Story / event identity | The reporting thread to which a report is associated. A topic or shared company alone is not an event identity. |
| Evidence revision | The version of the attributable material available to the story, including corroboration and corrections. |
| Development version | The accepted change in what merits explaining to a listener. Increased evidence alone is insufficient. |
| Claim | An attributed assertion with a supporting passage and time context; attribution does not establish external truth. |

An incoming report has source identity, publication/acquisition times, text, revision and access scope. It may describe a new event, add evidence to an existing event, change an important claim, or merely paraphrase existing reporting. The desired output is a stable story association, evidence revision, development decision and inspectable reason. Publication history must remain immutable when a classification is later corrected.

At baseline commit `d84281b`, `internal/curation/curation.go` matches known report IDs directly; otherwise it compares title-token Jaccard similarity within seven days, requiring at least four incoming title tokens and similarity of at least 0.78. `developments.go` treats changed text in an existing report as a development, rejects identical corroboration, and accepts new-source text with at least three novel tokens comprising at least one fifth of its tokens. These are inspectable heuristics, not semantic verification. Evidence and development versions already exist in the domain.

Failure hypotheses include paraphrases split into separate stories, recurring same-entity events wrongly merged, harmless copy edits presented as developments, and a crucial changed number missed inside mostly repeated text. These need labeled measurement; they are not measured failure rates.

### 1.1 Exact baseline logic and its limits

Let `A` and `B` be the distinct title-token sets produced by the current `Tokens` function. The current matcher uses `J = |A ∩ B| / |A ∪ B|`, with an empty union returning zero, a seven-day publication-time distance and at least four incoming tokens. The threshold `J ≥ 0.78` is equivalent to `|A △ B| ≤ (0.22 / 1.78) × (|A| + |B|)`. For equally sized eight-token titles, replacing one token gives `7/9 ≈ 0.778`, which fails. At nine tokens it gives `8/10 = 0.8`, which passes. This proves a property of lexical overlap, not event identity.

The tokenizer discards one-character tokens, including single digits. Thus `GPT-5` and `GPT-6` have identical token sets under this rule. The development decision has a different same-report path: changed title/excerpt text after case/whitespace normalization returns true. Punctuation alone can therefore create a development. For a new report, novel-token count `v` must satisfy `v ≥ 3` and `5v ≥ n`, where `n` is its distinct token count. A one-number correction can fail this rule.

The baseline evaluation executed eight synthetic diagnostics against those functions. They demonstrate specific behaviors; they do not estimate their frequency or show a candidate's quality. Association and development must be evaluated together: a split can create duplicate “new” stories, while merging more reports exposes the development rule to more paraphrases. Full-store counterchecks also confirm that known report IDs retain their story through headline rewrites and delayed re-fetches; a later review incorrectly inferred this path was missing.

### 1.2 Implementation alignment

The deployed implementation preserves report identity, separates evidence and development revisions, restricts association to the acquisition scope and retains immutable publications. Association and materiality still use the lexical rules specified above. The creator document API and agent-session declarations do not supply a validated semantic detector.

Fuller evidence and explicit drafting are implemented as new product inputs to evaluation. Article enrichment can advance an evidence revision but leaves development, reporting age and heard coverage unchanged; the materiality rule still uses feed title/excerpt text. Page-only changes behind an unchanged feed are outside this acquisition slice. Candidate association and change rules require chronological comparison, with uncertain cases and human disagreement retained; no candidate gain or novelty is established.

## 2. Related work and research hypothesis

Miranda et al. study online clustering of incoming multilingual news into story clusters. Saravanakumar et al. combine sparse/dense representations and entity-aware contextual embeddings for online news clustering. These establish relevant clustering baselines; semantic or entity-aware clustering alone would not be a novel contribution. [Miranda et al. (2018)](https://aclanthology.org/D18-1483/), [Saravanakumar et al. (2021)](https://aclanthology.org/2021.eacl-main.198/).

Our candidate contribution is a tested connection between event identity, attributable changes and listener coverage. Its novelty remains unestablished; a focused review of event evolution, update summarization and claim tracking is still required. The product may benefit even if the best solution combines established methods.

## 3. Bounded candidate design

Keep the current matcher and development rule as frozen reference functions. Research decisions take an exact incoming report revision, the prior evidence available at its acquisition time, a clock and an explicit policy version. They return association, change category, materiality decision or uncertainty, and reasons. The persistence boundary appends evidence/development versions; it does not rewrite published segments.

**Label taxonomy.** Distinguish unchanged meaning, wording, corroboration, added detail, a new event fact, changed state/outcome, correction/retraction, conflicting evidence, resolution of uncertainty and insufficient evidence. Label event association and materiality separately. Station relevance is a separate editorial judgment. A materiality label must identify the earlier belief, the proposed change and supporting passages for the stated audience. Credible conflicting evidence can materially change confidence; it is not automatically harmless corroboration.

**Small comparator.** Measure a narrowly specified text-normalization fix and the effect of comparing against observed member titles, one intervention at a time. Preserve numbers, identifiers and negation. A punctuation-insensitive rule cannot claim that every punctuation change is semantically irrelevant. The comparator's purpose is to establish whether a small correction explains the observed failures before adding a larger extractor.

**Typed-anchor experiment.** Opus proposed `anchor-v1`: extract numbers/dates and a small title-status lexicon, compare prior/current values, and emit explicit change reasons. Its full pseudocode and examples are in the algorithm review. This is an unvalidated candidate, not a selected replacement. Before an executable version: fully specify the lexicon/parser, anchor alignment, missing fields, conflict handling and deterministic comparisons. Do not hide entity or claim extraction behind an undefined helper.

The proposed ten-percent numeric tolerance is not identity: 100 can match 109 and 109 match 118 while 100 does not match 118. Partially specified dates can have the same problem. Nor does preserving an unordered set of values preserve their roles: “2 products in 50 countries” and “50 products in 2 countries” differ materially. A replacement guarantee must name exactly which comparisons it covers; it cannot promise all meaningful changes. The checked numeric reference illustrates this limit with exact rational/template comparison and preserved version/date counterexamples. It is an isolated diagnostic, not a promoted update rule. The executed checks establish specific arithmetic/SQL facts, not semantic performance.

**Conservative promotion.** Exact duplicate evidence must not renew freshness. Beyond explicitly proven cases, error remains possible and must be measured. Candidate decisions stay in shadow mode until the frozen comparison supports activation. Do not require anchor-gate promotion before testing association improvements: measure the coupling and compare the smallest interventions independently. A claim model is a later option only if simpler approaches leave consequential errors.

The earlier weighted materiality sketch is removed from the proposed implementation: it had no specified predictor, calibrated probabilities or justified weights. Removing it does not remove the materiality problem; it makes the unresolved work explicit. Creator originals retain declared authorship and their own treatment identity; script rewording cannot alter reporting history.

![WP01 Evidence and development.png](figures/previews/WP01%20Evidence%20and%20development.svg)

**Figure 1. Evidence revision and meaningful development are separate decisions.** The proposed event/claim analysis preserves the existing two-version contract. Added corroboration can advance evidence without renewing freshness. Uncertain associations remain inspectable; neither branch rewrites an earlier published segment.

[Vector figure](figures/previews/WP01%20Evidence%20and%20development.svg).

## 4. Worked cases and failure handling

| Hypothetical input | Required interpretation |
| --- | --- |
| Five sites reproduce one launch announcement. | Potentially one event/development with shared provenance, not five independent confirmations. |
| The launch date changes from November 1 to November 15. | Candidate meaningful correction despite high textual overlap. |
| A title changes punctuation and an adjective. | Evidence/editorial revision; no automatic new development. |
| The same company announces a different product next day. | Separate event unless evidence establishes otherwise. |
| A creator adds a personal explanation. | Authored context; do not manufacture sourced facts or breaking status. |

Record uncertain cases and adjudications. Count abstention and its human cost; a method that avoids all errors by refusing all decisions is unusable. Do not grant a story fresh airtime merely because classification was reconsidered.

## 5. Evaluation protocol

Use the shared chronological/event-isolated protocol. Compare: current rules; lexical/entity/time baseline; semantic clustering alone; clustering plus attributable changes. Ablate source-family information, claim comparison and abstention independently. Include deliberate corrections, syndication, sparse excerpts and recurring events.

Report candidate-retrieval recall, pairwise cluster precision/recall, event-level false merges/splits, material-change precision/recall, false-update rate, correction detection delay, abstention coverage, human effort and full cost/latency per processed report and accepted development. Evaluate change detection both with gold event associations and predicted ones so upstream errors remain visible. Set thresholds after baseline characterization and before holdout candidate runs.

Report-weighted averages can obscure a small fragment of an otherwise well-grouped event. As a diagnostic, over fully assigned single-event reports, let `c(e)` count predicted stories containing gold event `e` and `g(s)` count gold events in predicted story `s`. Report extra event fragments `Σ_e(c(e)−1)` alongside merged-event excess `Σ_s(g(s)−1)`. With ten ten-report events and one split 9/1, report-weighted B-cubed recall is 0.982 while one of ten events is fragmented. Merging everything can drive the fragment count to zero while the merge measure worsens. These are structural diagnostics, not counts of actual duplicate airings: a fragment may never be published or played. Track unassigned and multi-event reports separately; do not silently drop those cases from overall coverage or claim multi-event support.

Promotion requires fewer redundant/false developments without an unacceptable rise in missed consequential changes. Exact budgets and error limits are not chosen yet. Replay decisions in shadow mode and inspect disagreements before rollout. Labeling all disagreements on fixed comparable predictions can recover their paired loss difference, but not absolute accuracy or failures both systems share. Stateful comparisons must replay both chronological trajectories. Reuse existing report/fetch history for the frozen timeline rather than creating a second capture subsystem. [WP02](02-station-scheduling.md) evaluates whether better identity actually improves listening.

### 5.1 A consistent decision objective

For labeled noninitial observations, let `FP` count nonmaterial observations incorrectly called developments, `FN` count missed material observations, `N0` the nonmaterial count and `N1` the material count. Report `FPR = FP/N0` and `FNR = FN/N1` separately; a zero denominator is unknown/not applicable, not zero error. Also report ambiguous labels and event-level failures.

If a product trade-off is needed, define `L = FP + k × FN`, in false-update equivalents, where `k > 0` is declared before candidate holdout scoring. Count loss is not interchangeable with `FPR + k × FNR`. When `N0 > 0`, the count-equivalent normalized form is `L/N0 = FPR + k × (N1/N0) × FNR`.

For example, with `N0=90`, `N1=10`, `k=5`, a baseline with `FP=9,FN=1` has loss 14; a candidate with `FP=0,FN=2` has loss 10. Using the unadjusted rate formula would instead yield 0.6 and 1.0, reversing the choice. Keep the units and evaluation population fixed. A scalar gain cannot excuse an unacceptable missed correction or access/history violation. Neither `k` nor numerical promotion limits are selected here; D15/D17 own those evidence-based choices.

Under independent Bernoulli event trials, zero failures in six events has a one-sided 95% upper failure bound `1 − 0.05^(1/6) ≈ 39.3%`. That arithmetic demonstrates why a tiny fixture set cannot certify recall. Real event dependence and sample selection further limit the inference. Use a small pilot diagnostically; freeze the main comparison before examining candidate results.

## 6. Implementation implications

Retain the existing report/story history, evidence/development counters and immutable segment snapshots. Extend the current domain with attributable passages, source-family provenance, decision versions and merge/split lineage only as the chosen experiment requires. A claim index can begin in the existing service and database; this paper does not establish a need for a graph database or a separate model service.

The principal replacement is the **decision logic** that associates reports and declares material developments. New metadata also crosses ingestion, production and listener coverage, so this is more than a prompt change. Preserve the old rules as a measurable baseline and run the candidate in shadow mode before allowing it to change publication.

The current `story_reports.report_id` primary key permits one story association per report. A report covering several events therefore needs an explicit bounded association/claim representation before a candidate can claim to handle that case. Preserve the source report rather than duplicating it as fabricated evidence. Merge/split corrections must append lineage and retain earlier publication/coverage mappings; they must not automatically mark unseen facts heard or resurface unchanged facts. The schema and reconciliation procedure need a concrete design before rollout.

**First bounded delivery:** label a frozen chronological sample and publish a baseline error report. Neither semantic clustering nor a full claim model gates the first invited beta.

## 7. Status, limitations and next step

**Results: no candidate performance study.** The linked synthetic baseline diagnostics and proposal arithmetic checks were executed; no representative benchmark corpus or validated improvement has been established. Next: freeze a small label guide and chronological sample, run the current rules, and inspect disagreement cases before building the semantic candidate. Label ambiguity, imperfect extraction, source dependence and multi-event reports may dominate model choice. If richer evidence plus simple rules resolves the main failures, prefer that smaller solution.

## Road-trip design requirements

The October 11 road-trip report motivates an explicit editorial story frame containing identifiable developments. Reports about different organizations can support one useful comparison without describing the same event. Candidate evaluation must distinguish corroboration, a meaningful development within a coherent narrative, and unrelated topic matches; topic-only transitive merging remains a counterexample. Specify stable narrative/development identities and the exact coverage migration before changing listener suppression. These are design requirements and candidate human-reviewed cases, not measured improvements. See the field findings.

## References

1. Miranda, S., Znotiņš, A., Cohen, S. B., and Barzdins, G. (2018). [Multilingual Clustering of Streaming News](https://aclanthology.org/D18-1483/). *EMNLP*, 4535–4544. doi:10.18653/v1/D18-1483.
2. Saravanakumar, K. K., et al. (2021). [Event-Driven News Stream Clustering using Entity-Aware Contextual Embeddings](https://aclanthology.org/2021.eacl-main.198/). *EACL*. doi:10.18653/v1/2021.eacl-main.198.

The references establish starting baselines and evaluation methods; they do not establish novelty or performance for this proposal. See the shared research protocol for reproducibility and release gates.


## Related documents

