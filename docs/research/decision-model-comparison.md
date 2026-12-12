# Decision model comparison method

This comparison measures bounded editorial judgments from Jev 1.13, GPT-5.6 Luna and Claude Haiku 4.5 against the same frozen stories, headline pairs and human checkbox labels. It does not activate a model in acquisition, matching, development detection or ranking. Model selection follows review of measured results; no winner is inferred from fixture tests.

## Inputs and execution

The [command](../../cmd/decision-eval/main.go) accepts `-dataset`, `-labels` and `-out`; no private input path is hard-coded. The dataset is JSON with `source`, `stories` and `pairs`. Stories use stable keys such as `S01`, with `title`, `publisher`, `excerpt`, `url` and optional RFC3339 `published_at`. Pairs use keys such as `P01`, with story objects `a` and `b`. Additional export metadata is ignored. Models receive the excerpt shown to the reviewer, never the longer optional exported summary. Links remain evidence identifiers and are not fetched.

Story checkboxes are `Worth a segment`, `Skip it` and optional `Breaking (play next)`. Pair checkboxes are `Same event` and `Different`. IDs may occur in the checkbox or its heading; uppercase ticks, indentation, common bold formatting, CRLF and a UTF-8 BOM are supported. Untouched items remain unlabelled. Once Worth or Skip is selected, an unchecked Breaking box means no. A lone Breaking tick labels only Breaking. Conflicting, duplicate, malformed or mismatched labels stop execution before a provider request. This is a single-reviewer convenience comparison, not independently adjudicated gold.

Run the included synthetic fixture without credentials or network:

```sh
scripts/go.sh run ./cmd/decision-eval \
  -dataset internal/research/decisioneval/testdata/dataset.json \
  -labels internal/research/decisioneval/testdata/labels.md \
  -out /path/to/new/fixture-results \
  -as-of 2026-10-08T12:00:00Z -dry-run
```

Dry run sends every task through the real adapter and accounting path with [recorded synthetic response envelopes](../../internal/research/decisioneval/testdata/answers.json). A closed fixture transport returns them locally and cannot reach a provider. It reuses each task envelope across items. Its answers, times and simulated costs test plumbing only. `-fixtures file.json` supplies another recorded set keyed by full model ID and activity name.

A live operator comparison requires `FINALFM_PROVIDER_KEY_OPENROUTER` and an explicit dollar allowance. `OPENROUTER_API_KEY` remains a deprecated fallback when the canonical variable is absent:

```sh
scripts/go.sh run ./cmd/decision-eval \
  -dataset /path/to/dataset.json -labels '/path/to/Decision model labels.md' \
  -out /path/to/new/comparison-results \
  -as-of 2026-10-08T12:00:00Z -budget-usd 1
```

`-models jev,luna,haiku` is the default. `-models selected` uses `DECISION_MODEL`; full model IDs also work. `-pricing saved-costs.json` reads either versioned `PricingSettings` or the protected Costs API's `{ "settings": ... }` response. `-confidence` defaults to 0.8. `-timeout` defaults to 60 seconds per call, including bounded retries. Process variables are read directly; the command does not load `.env`.

Every output directory must be new for these artifacts. The command creates `report.md`, `answers.json` and a private `usage.sqlite` using the existing SQLite ledger and production gate. Its explicit allowance belongs solely to this isolated operator comparison, with a platform payer and one concurrent job/attempt; it does not open application data, change deployed policy or refill deployed allowances. Retries reserve separately, settle known usage and retain unknown charges. Failed decisions remain in the report and cause a nonzero exit after artifacts are written. Ctrl-C preserves obtained answers and ledger evidence. A provider-reported cost is retained separately from the ledger estimate. No request body or credential is stored in the ledger.

## Tasks, baseline and metrics

[Shared instructions](../../internal/research/decisioneval/requests.go) restrict every model to the same frozen evidence. Each story receives four calls: worth a segment, a 1–5 newsworthiness score, breaking as “play next” at the declared assessment time, and membership in each of The AI Signal's eight topics. Multiple topics can apply. Every pair receives one same-event call. A 40-story/20-pair run therefore has 180 calls per model before retries, 540 across all three. Human labels never enter model prompts.

The rules baseline imports actual curation functions. It uses seeded station keywords and `MatchesTopic`, accepts stories matching any selected topic, keeps constant importance 0.5 (mapped to 3 on the 1–5 scale), and predicts no automatic breaking flag. The headline baseline uses `Similarity ≥ 0.78`. A second diagnostic row uses the full `Match` function, including its four-token minimum and seven-day publication window. These distinctions explain why a high headline overlap alone need not merge a live story. Published date changes, new evidence and meaningful-update decisions are outside this experiment.

Accuracy is `(TP + TN) / labelled items`; failed or missing answers count as incorrect. Precision is `TP / (TP + FP)`. Recall is `TP / (TP + FN + missing positive answers)`. Undefined denominators remain unavailable. Raw JSON retains confusion counts and unlabelled items. The labels note supplies no numeric-score or topic labels, so those tasks report scores or membership answers without an accuracy claim.

A confident answer has selected-answer probability at least the declared threshold, or vendor confidence at least that threshold when a selected-answer probability is unavailable. Jev Nouls become yes at probability ≥ 0.5, with the full yes/no distribution retained. Jev choices retain their distributions; scores retain fractional weighted positions and vendor confidence. Vendor confidence and answer probability are distinct. Luna and Haiku currently expose neither through the selected structured API; their fields remain null. Self-reported model certainty and JSON sequence likelihood are not substituted.

Latency covers a complete call, including retries, errors and local parsing. Median is the midpoint of the two central values for even samples; p95 uses nearest rank. Each task reports ledger attempts, known cost subtotal, unknown costs and retained allowance charges; model totals sum tasks without double-counting. Rate snapshots, raw answers, shared question definitions and dataset/label/question/fixture SHA-256 digests support review. All source evidence and result artifacts should retain the input audience when copied to the vault.

The supplied sample has 40 stories from ten publishers and 20 pairs chosen for wording overlap. A small, overlap-biased set cannot establish cross-publisher recall, semantic update quality, calibrated confidence or representative listening quality. Missing labels remain visible. Review false positives and negatives, cost uncertainty and provider failures before choosing a starting model; further representative human labels are needed before activating semantic decisions in production.
