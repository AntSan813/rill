---
implementation_checkpoint: 5bc6ec59f2e3f738bd72ab065ff07e1bdf33ef8b
tags:
- finalfm
- rill
- research
- private
paper: WP04
version: 0.1.7
status: Baseline preparation
baseline: d84281b
type: whitepaper
confidentiality: Private
evidence: Design hypothesis
implementation: Scoped RSS and bounded permitted article capture deployed
validation: Engineering diagnostics; representative quality study pending
---

# WP04 — Source acquisition and catalog curation

## Abstract

A large connector list does not guarantee useful coverage. Stations need timely, attributable and sufficiently complete evidence with understandable setup and sustainable maintenance. We propose a common acquisition contract, an editorially maintained catalog and a conservative resource-allocation experiment. The research question is whether source coverage and marginal development yield improve freshness and distinct useful reporting per unit cost without neglecting rare important sources.

## 1. Problem, definitions and current baseline

| Concept | Operational meaning |
| --- | --- |
| Source | A reusable acquisition configuration; an owned connection supplies its access scope and schedule. |
| Catalog template | A discoverable description of a source, without another creator’s credentials or private configuration. |
| Report | A versioned acquired observation with publication time, acquisition time, provenance and extraction status. |
| Required check | A fetch justified by the connection’s promised schedule, subject to explicit operational failure handling. |
| Discretionary check | An additional request inside an agreed cadence/budget envelope; it cannot displace a required check. |

At baseline commit `d84281b`, RSS is the working connector behind the acquisition registry. Persisted source/topic connections have independent schedules; shared fetching serves due connections without consuming slower schedules. Version checks discard obsolete results and preserve concurrent edits. Reports retain up to 4,000 characters of available summary/embedded content. These contracts are documented in the [curation guides](../curation/README.md).

Coverage gaps can come from missing sources, inaccessible material, poor extraction, bad grouping or poor station selection. Diagnose those separately. A successful HTTP response is not a successful evidence extraction, and frequent publication is not high editorial value. Costs include transport, paid access where applicable, parsing, model work, storage and maintenance; free RSS does not imply a free pipeline.

### 1.1 Implementation alignment

Scoped RSS, independent connection schedules, shared due-source fetching, bounded acquisition and stale-configuration rejection are implemented. Fuller article evidence is deployed as `5bc6ec59` following hosted fixture verification: explicit permitted-host configuration, bounded deterministic extraction, preserved feed excerpts and a truthful fallback. Existing published coverage remains stable when additional text arrives. All ten configured sources currently have fuller capture disabled. Live capture and representative extraction/quality observations remain unverified.

The new extraction limits are engineering bounds, not an optimized acquisition policy or evidence of quality gains. The initial ten-source catalog has passed one hosted feed import with fixed 30–60-minute schedules configured; automatic operation remains disabled. Conditional HTTP fetching, further catalog expansion and additional adapters remain separate work. Adaptive allocation is still optional and requires measured benefit over fixed scheduling.

### 1.2 Implemented capture and reuse rule

An opted-in source admits at most two article GETs per source check and eight across a refresh, counting redirects. Each chain has a five-second deadline; response bodies are bounded to 1 MiB and extracted text to 12,000 Unicode characters. The first 20 feed reports are candidates for enrichment; remaining reports retain their feed evidence. Exact allowed hosts and the existing public-network transport apply before each request. These are conservative engineering limits, not learned optimal values.

The `html-main-v1` extractor selects an explicit `article` container, falling back to `main`, and excludes navigation, scripts and explicit hidden content. It requires at least 160 characters and more text than the feed excerpt. Failure retains RSS with an explicit extraction outcome. More characters do not imply more supported or useful facts.

A successful capture is reusable when acquisition scope, source identity, normalized feed content and permission-policy hash match. Reuse retains the original capture time and text. Observation clocks cannot create evidence revisions; richer text cannot independently advance development or freshness. Feed changes may trigger another bounded capture. Page-only edits behind an unchanged feed are not polled in this slice. Source/topic eligibility applies to both current captures and previous-conversation context; a shared URL cannot reintroduce a deselected connector’s text.

## 2. Related work and research hypothesis

Cho and Garcia-Molina analyze page-refresh policies under limited polling resources and model freshness of local copies. This supplies an established acquisition baseline. Their web-page change model does not automatically describe bursty news, independent editorial value or private station scopes. [Effective page refresh policies for Web crawlers (2003)](https://doi.org/10.1145/958942.958945).

The proposed adaptation targets marginal supported developments, station coverage and operational constraints rather than raw page-change rate alone. This is a hypothesis, not an assertion that adaptive polling or connector registries are novel. Broader work on feed monitoring, incremental crawling, provenance and source selection must be compared before contribution claims.

## 3. Connector and catalog contract

Each adapter declares discovery/fetch/extraction capabilities, pagination and cursor behavior, conditional requests, permitted retention/access scope, rate/cost limits, credential needs and failure classes. Sources are reusable configurations; reports are versioned observations. Normalize identifiers, canonical URL, publisher/source family, original publication time, acquired time, extracted text, content hash, revision lineage and extraction status. Missing fields remain unknown.

Catalog templates describe what a source covers, language, expected cadence, provenance, last successful check and known limits. A creator can search useful starter sets, inspect a sample, then create an owned connection. Credentials and private source settings never become catalog defaults. A configuration test is a bounded acquisition action, distinct from ordinary browsing/saving and from speech generation.

RSS/full article acquisition is the initial scope. Each later government/API/permitted web/Reddit/X/private adapter must demonstrate a real coverage need and access/cost feasibility. Do not promise universal scraping or silently fall back to restricted access methods. Custom RSS is already arbitrary-URL acquisition: owned scope, internal-network and redirect controls, response/time limits and bounded parsing belong before external tester setup, not only before a later scraper adapter.

## 4. Proposed acquisition policy

Start with diagnosable extraction/source health, fixed schedules and conditional requests where supported. Record actual acquisition, extraction, downstream production and maintenance costs. Adaptive polling is a contingent research candidate only if this baseline exposes a material freshness/resource problem; do not assume acquisition dominates speech or that fewer requests improve total economics.

Preserve user-visible independent schedules as hard constraints. Initially adapt only discretionary checks inside an explicitly supported cadence/budget range. The system must not silently slow a creator's promised schedule because a source recently appeared unproductive. Reuse fetches only across compatible credentials, scope and request identity.

Use fixed due-time scheduling and conditional requests as the reference policy. A concrete discretionary policy is not yet justified. The earlier additive utility sketch is removed from the implementation proposal because expected developments, coverage benefit and overdue time had no established common unit or weights.

For a fixed observation window, report `usable_extraction_rate = usable report revisions / attempted report extractions`, `distinct_yield = independently labeled distinct useful developments / fetch attempts`, and `acquisition_cost_per_usable_revision = total known acquisition/extraction cost / usable revisions`. Define “usable” in the label guide, include failures/retries in the appropriate denominators, and show unknown prices separately. Zero usable results make cost per usable result undefined, not free. Whole-pipeline cost still includes later text/speech, storage and support.

For example, 100 fetch attempts yielding 20 usable revisions and 5 distinct labeled developments give 0.05 developments per fetch. If known acquisition/extraction cost is $2, cost per usable revision is $0.10. These hypothetical arithmetic inputs are not measured prices or results. Distinct counts cannot be blindly added across sources that repeat the same event. Attribution, freshness and extraction quality remain separate measures. A useful additional diagnostic is the number of labeled developments for which a source is the sole observed contributor within the stated source set and time window. “Sole observed” is not global uniqueness. First-acquired counts additionally depend on polling cadence and tie rules. Neither low sole-source yield nor later acquisition is a removal rule: an authoritative primary source or independent corroboration can be valuable despite complete event overlap. Source retention remains an editorial choice, with coverage, quality and operational evidence visible.

Only compare an adaptive candidate after these observations expose a material cost/freshness problem. Hold request/cost budgets equal, preserve promised schedules, and protect rare important sources. A low-volume government source may matter despite a low average yield; a single scalar must not silently remove its coverage.

Useful yield is measured after extraction and story/development adjudication, with source-family overlap accounted for. Track primary evidence, original reporting and reprints distinctly. Avoid circular evaluation where WP01's mistakes become unquestioned labels for WP04; use human-labeled developments in the initial benchmark.

Failure backoff, credential expiry and an empty successful feed are separate states. Retain last known usable evidence with its true age. A source outage cannot become a false caught-up message. Preserve exact report versions and discard fetch results from superseded configuration. Retries are bounded and accounted for.

**Identity failure and engineering boundary.** The baseline’s URL-global report identity allowed one feed to replace the body and publisher observed through another feed’s selection. The retained countercheck documents that failure. The scoped RSS implementation separates catalog and owner report identities, restricts story/development matching to the same scope and ranks related context only after station eligibility is applied. Existing catalog IDs and immutable publications remain intact. Private connector configuration and an explicitly published story’s audience are separate permissions. These are access/history invariants, not measured gains in useful yield. Catalog and owned evidence about the same event may still form separate stories; cross-scope merging requires its own coverage design and evaluation.

A configured polling interval is also not a hard request budget: source/connection edits reset due state, and independent topic connections may be staggered. Any promised acquisition cap must bound actual admissions, including edits/retries, while preserving each connection's schedule semantics. No new numeric source quota or interval is selected by this paper.

![WP04 Acquisition policy.png](figures/previews/WP04%20Acquisition%20policy.svg)

**Figure 1. Promised schedules remain independent of experimental allocation.** Required checks and optional budgeted checks meet at a scope-aware acquisition gate. Reports retain exact versions and extraction outcomes. The feedback path estimates useful evidence; it cannot override access, cadence or rate constraints.

[Vector figure](figures/previews/WP04%20Acquisition%20policy.svg).

## 5. Evaluation protocol

Compare fixed schedules with conditional-fetch efficiency, simple bounded change-rate adaptation and development/coverage-aware discretionary allocation. First use recorded permitted snapshots and synthetic outages; live studies require an explicit collection budget and access plan. Hold total request/cost budgets equal when comparing policies.

Observed change time is often interval-censored between polls. Do not pretend a fetch timestamp is the exact source-change time. A high-frequency reference sample can improve estimates within its own budget, but report unseen-change uncertainty. Record extraction failures and stories missed entirely, not only successful detections.

Measure freshness/detection delay, important-development recall, distinct verified developments per request and per total cost, extraction completeness, duplicate acquisition, independent source breadth, uptime, stale credentials and operator maintenance. Evaluate creator setup separately: time/help required, successful connection and understanding of scope. Raw catalog size is not a success metric.

Ablate overlap correction, coverage floors and exploration. Test bursts, low-frequency sources, syndication, private/public scopes and configuration changes during fetches. Use source/time holdouts and predeclared miss-rate/cost limits. No candidate may trade access isolation or promised cadence for an average yield improvement.

## 6. Implementation implications

Retain the connector registry, persisted schedules, atomic imports, configuration version checks and fetch/report history. Extend the adapter contract to express capability, extraction outcome, access scope and request identity. Owned anonymous RSS now establishes the initial configuration and evidence boundary. Credential storage and grant-specific acquisition require a separate design before authenticated connectors are introduced.

Bounded fuller article acquisition and an initial ten-source starter catalog are implemented. Catalog maintenance and representative source-yield measurement remain ongoing work. Government feeds, platform APIs and other adapters can then be introduced individually. The adaptive allocation policy is an optional scheduler extension; fixed schedules remain the baseline and can remain the production solution.

**First bounded delivery:** scoped RSS setup, diagnosable source health and a small high-quality catalog, followed by fuller evidence where it measurably improves explanations. “Anywhere” is an extensibility goal, not a promise of access to every source.

## 7. Status, limitations and next step

**Results: bounded extraction and preservation fixtures passed; no representative yield or adaptive-policy comparison.** One synthetic case expands a four-word/25-character excerpt to a 50-word/320-character capture. It verifies extraction and evidence delivery, not factual support or better listening. Next, retain permitted real captures and aligned cutoffs, label their useful evidence and compare explanation outcomes before investing in adaptive scheduling. Source availability, incomplete extraction and maintenance may dominate optimization. Keep fixed polling if adaptation adds uncertainty without a material gain.

## References

1. Cho, J., and Garcia-Molina, H. (2003). [Effective page refresh policies for Web crawlers](https://doi.org/10.1145/958942.958945). *ACM Transactions on Database Systems*. doi:10.1145/958942.958945. [Author-hosted manuscript](https://oak.cs.ucla.edu/~cho/papers/cho-tods03.pdf).

The references establish starting baselines and evaluation methods; they do not establish novelty or performance for this proposal. See the shared research protocol for reproducibility and release gates.


## Related documents

- [Article capture contract](../fuller-evidence.md)

