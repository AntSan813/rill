# Frozen current-curation diagnostics

This private research kit executes the existing `Match`, `Similarity`, `Development` and optional `MatchesTopic` functions against one frozen chronological format. It contains **seven synthetic scenarios** and **one public-report/two-fetch provenance smoke**. Both fixtures are unlabeled. There is no representative benchmark, human gold, factuality score, candidate algorithm, generated dialogue or provider call.

Run from the repository root:

```sh
scripts/go.sh run ./cmd/baseline -fixture testdata/research/synthetic.json > /tmp/finalfm-synthetic.run.json
scripts/go.sh test -race ./cmd/baseline ./internal/research/baseline
scripts/go.sh vet ./cmd/baseline ./internal/research/baseline
scripts/go.sh build -o /tmp/finalfm-research-baseline ./cmd/baseline
```

The CLI only reads the supplied JSON and source files, then runs `git rev-parse HEAD` for provenance. It does not open application data, load `.env`, start a worker or contact a provider. [The runner](../../cmd/baseline/main.go) emits JSON to stdout; [the implementation](../../internal/research/baseline/replay.go) imports the actual current curation package.

## Executed artifacts and limits

| Input | Executed output | Purpose |
| --- | --- | --- |
| [Synthetic timeline](../../testdata/research/synthetic.json) | [Synthetic run](../../testdata/research/results/synthetic.run.json) | Fourteen fictional observations across seven independent scenarios. Diagnostic witnesses, not sampled news or human judgments. |

The outputs record the exact fixture-byte SHA-256, canonical policy SHA-256, checkout HEAD, Go/platform version and individual source-file hashes. The aggregate source hash is SHA-256 of sorted `path + NUL + file_sha256 + newline` entries. HEAD alone does not identify uncommitted work; the hashes identify the actual rules and runner used. Code or checkout changes can legitimately change run provenance. The output contains no run-time clock, random draw or empirical cost/latency measurement.

The research wrapper starts each stream empty, keeps story candidates in first-observed order, replaces a member report with its next observation, and changes the representative title/publication time only when `Development` accepts it. File order must be nondecreasing by `available_at`; equal times preserve the supplied order. An observation can see only earlier observations in its stream. The tests check prefix isolation, deterministic ties and preservation of frozen input.

This is **direct domain-function replay with a research state wrapper**, not exact store/production replay. It does not reconstruct prior database stories, article normalization/equality, topic routing, import batches, evidence/development counters, publication, selection or listening. Production's story query has no declared order, while this wrapper declares one. `no_development` means the function returned false; it does not assert a persisted evidence revision or a successful store import. `current_function_reason` preserves the function's exact explanation, including its generic “Source metadata changed” reason when the supplied words are identical. `research_wrapper_reason` explains unmatched creation separately. Conditional comparisons remain conditional even when `Match` rejects association.

| Synthetic incoming observation | Match index | Wrapper decision | Development if associated with its prior story |
| --- | ---: | --- | --- |
| `retrieval-only/incoming` | 0 | `no_development` | false |
| `punctuation-only/incoming` | 0 | `development` | true |
| `exact-corroboration/incoming` | 0 | `no_development` | false |
| `number-correction-same-report/incoming` | 0 | `development` | true |
| `number-correction-new-report/incoming` | 0 | `no_development` | false |
| `paraphrased-title/incoming` | -1 | `new_story` | false |
| `single-digit-version/incoming` | 0 | `no_development` | false |

The number correction diagnoses different report-identity paths. The punctuation, paraphrase and single-digit examples expose specific lexical behaviors. Authored interpretations are saved as `synthetic_intent`, never as human labels. These cases do not estimate error frequency or justify activating a replacement.

## Public capture provenance

The sample references [OpenAI's Academy report](https://openai.com/index/two-years-of-openai-academy), retained through `https://openai.com/news/rss.xml`. It contains the complete stored title/excerpt, **19 whitespace-delimited words combined**, plus the retained `Article` fields. Both observations were checked read-only against `report_versions` joined through `fetch_reports` to `fetch_runs`: exact retained fields/raw digest, report version, public source ID/version/feed URL, successful status and recorded start/finish times match. No live publisher request or historical-content verification was made.

| Observation | Report version | Retained `retrieved_at` | `available_at` from fetch completion |
| --- | ---: | --- | --- |
| `openai-academy/fetch-3` | 2 | `2026-10-02T03:39:48.712333425Z` | `2026-10-02T03:39:49.057867770Z` |
| `openai-academy/fetch-5` | 2 | `2026-10-02T03:39:48.712333425Z` | `2026-10-02T03:41:48.921474998Z` |

`retrieved_at` belongs to the retained report version; an unchanged later fetch still references that original timestamp. `available_at` is this recorded fetch's completion, a declared observation cutoff rather than the exact source-change, extraction or transaction-commit time. The publisher's stored publication time is `2026-09-23T16:00:00Z`; it is neither rewritten nor asserted to be independently verified. No earlier as-of evidence or within-fetch report order is invented. Starting at version 2 means the first research observation becomes a research story; it does not mean the production story began there.

The first smoke observation creates a research story, and the second matches it with `no_development`. Both refer to the same retained body digest. Public access is not a redistribution license: keep the short attributed snapshot private and review rights before broader use. No full article, private drafts, accounts, credentials, station settings or connector configuration entered the fixture. The source URL is public provenance, not a copied private connection. No source text is treated as instructions.

## Fixture contract and manual worksheet

[The schema](../../internal/research/baseline/fixture.go) is `finalfm.research.timeline/v1`. Each observation has an immutable ID, stream, availability time, report ID/version, exact retained publication/retrieval fields, input-text digest and provenance. The text digest is SHA-256 of UTF-8 `title + NUL + excerpt`. A capture's `retained_report_sha256` is the digest of the original raw `report_versions.data` bytes; JSON reformatting need not reproduce that raw digest. The complete fixture-byte digest freezes the exported fields. `transform` distinguishes `exact-retained-report` from `passage-projection`; shortened inputs can change curation behavior and cannot be presented as exact retained inputs.

`full_text` is an optional independently captured snapshot with text, acquisition time, digest and rights note. **Neither delivered fixture contains it.** There is no invented excerpt/full pair, historical full text, script or support judgment. Future station arrival/playback traces can reference these observation IDs and cutoffs instead of creating another evidence corpus; this kit implements no trace language or scheduler.

To begin a human pilot, copy a fixture, give it a new ID/frozen time, set `annotation_status` to `human-pilot`, and add actual manual entries to `annotations`. Do not put placeholders or model-authored suggestions into that array. The following is an **unfilled worksheet**, not executable fixture data or a label:

```json
{
  "task": "same_event",
  "observation_ids": ["number-correction-new-report/before", "number-correction-new-report/incoming"],
  "origin": "human",
  "reviewer_id": "<actual reviewer>",
  "guide_version": "<frozen pilot guide>",
  "reviewed_at": "<actual UTC review time>",
  "label": "<same / different / uncertain / multi-event>",
  "passages": [
    {"observation_id": "<one referenced observation>", "field": "excerpt", "quote": "<exact supporting passage>"}
  ],
  "notes": "<reason, ambiguity and any independent-review disagreement>"
}
```

| Task | Manual entry and remaining decision |
| --- | --- |
| `same_event` / `event_family` | Compare report observations and assign event families independently of predicted story IDs. Keep uncertain, unassigned and multi-event cases explicit. |
| `same_development` / `material_change` | Label separately from association. Identify the earlier belief, change and passages for a stated audience; initial reports are not noninitial change trials. Preserve corrections, wording, corroboration and uncertainty as separate reasons. |
| `extraction_usable` | Decide whether retained evidence is usable, with an explicit pilot definition. The successful fetch status alone is insufficient. |
| `reference_key_point` | Before reading scripts, freeze the common full-reference key points `K`; use `case_id`, `key_point_id`, `text`, `condition: "common-full-reference"`, a common `evidence_cutoff_at`, and supporting passages. There is no `K` in the delivered fixtures. |
| `assertion_support` | Freeze assertion boundaries/attribution and retain exact assertion text. Use the same `case_id` and cutoff, `condition: "E"` or `"F"`, and `label: "S"`, `"T"`, `"C"` or `"U"`. E supplies title/excerpt for the referenced observations; F additionally supplies their lawfully captured `full_text`. Document any different supplied packet explicitly before comparing it. |
| `condition_key_point_hit` / `script_outcome` | Reference the shared key-point IDs and exact condition. Record supported hits, input-limited omissions, missed supplied points and attempted/rejected/failed/published/unproduced outcomes. These remain manual records; this runner calculates no scores. |

For support labeling, S/C must be judged against the evidence **supplied to that condition**. T means support exists only in fuller withheld evidence; U means support is absent/unknown. Witness passages for E-condition S/C must come from its supplied title/excerpt, not withheld `full_text`. An excerpt can faithfully support an obsolete number while a fuller corrected packet contradicts it; record the common-reference conflict separately. A quoted denial supports the fact of denial, not automatic truth of the denied proposition. Settle mixed support/conflict and attribution in the pilot guide before any scorer.

Use one full-reference denominator `|K|` for both conditions. A hit needs correct explanation and condition-specific support; a rejected/unproduced case has zero delivered coverage. Empty `K` and zero-assertion rates are undefined/separate cases. Fuller text captured later is not an earlier as-of snapshot: align both packets at a documented common cutoff or mark them noncomparable. Keep source support separate from external truth. [WP03](03-grounded-dialogue.md) and the qualified grounding review own those definitions.

Remaining human work is real report/event/development labeling, fuller-evidence rights/cutoff collection, assertion/key-point calibration, disagreement/adjudication and listening review. The schema checks identity/time/hash and passage-reference consistency; declared human provenance is not independent verification of who labeled it. A single-reviewer convenience pilot must remain labeled as such. Freeze the sample/splits, guide and decision criteria before candidate holdout comparison. No measured improvement or promoted algorithm follows from these smoke checks.
