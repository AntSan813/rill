# Writer model A/B test

The existing [story evaluation command](../../cmd/story-judge-eval/main.go) has a `-mode writer` comparison alongside its story-judge mode. Writer mode runs the shared production draft → optional measured cut → checker → at most one corrective revision and final check. It uses the production request builders, validators, adapters, retries, admission and usage ledger. It never publishes, acquires news, requests speech, opens application data or changes selected production models.

## Frozen real inputs

Use privately retained `DialogueSpec` objects from authorized stored dialogue-operation inputs (`input.spec`), obtained from an offline database copy through the existing recovery/export process. Do not connect the evaluator to a running server or production database. Keep the input audience and permissions when assembling the private comparison file:

```json
{
  "version": 1,
  "inputs": [
    {"id": "case-001", "spec": {"channel": {}, "input": {}, "citation_ids": [], "max_words": 450, "instructions": "...", "review_instructions": "...", "story_id": "...", "writing_evidence_version": "reporting-input-v2"}}
  ]
}
```

The abbreviated `spec` above is a shape reference. Use each complete frozen production object, including its original evidence, cast, instructions, length policy and related context; an incomplete object is refused. Case IDs must be opaque letters, digits, underscores or dashes. Choose a representative, fixed sample before running candidates, including thin evidence, rich evidence, updates, disputed claims and previously rejected drafts. Avoid selecting only stories where one candidate already failed.

Every writer receives the same frozen evidence revision, cast, word ceiling and checker. The command applies the current visible-output allocation once to each input: twice the spoken-word ceiling plus 1,024 tokens for JSON/citations. The adapter adds its model/effort thinking allowance independently. This tests the corrected budget rather than reproducing a historical 4,096-token starvation limit; it does not increase the spoken-word ceiling or request padding. Dataset, comparison, normalized per-case specification and synthetic fixture hashes identify the run.

## Synthetic check

Run without credentials or network:

```sh
scripts/go.sh run ./cmd/story-judge-eval -mode writer \
  -inputs cmd/story-judge-eval/testdata/writer-inputs.json \
  -out /tmp/rill-writer-fixture-results -dry-run
```

Dry run uses two synthetic writer variants (`low` and `none`) and one fixed synthetic checker through a closed HTTP transport. It validates pinned effort, task/model identity, output limits, the shared pipeline and isolated accounting. Synthetic results and simulated prices establish command plumbing only. `-fixtures file.json` can supply sequences keyed by `variant/case-id`, each containing `model`, `task`, `effort` and an `output` JSON object; this supports deliberate invalid-draft and checker-rejection controls. Dry run deliberately does not accept a live comparison file.

## Real API comparison

Create a private comparison file using the existing operation settings shape. Each writer variant has a unique ID and a `settings` object; the checker uses the same `RoleModelSettings` shape. Different variants may select the same model at different efforts. The following is an example configuration, not a recommendation to switch models:

```json
{
  "version": 1,
  "reviewer": {"model": {"provider": "openai", "model": "gpt-6.1-sol"}, "effort": "low"},
  "writers": [
    {"id": "sonnet-default", "settings": {"model": {"provider": "anthropic", "model": "claude-sonnet-5-5"}, "effort": "default"}},
    {"id": "haiku-low", "settings": {"model": {"provider": "anthropic", "model": "claude-haiku-5-5"}, "effort": "low"}},
    {"id": "router-low", "settings": {"model": {"provider": "openrouter", "model": "deepseek/deepseek-v4.1-flash"}, "effort": "low"}}
  ],
  "providers": [
    {"id": "openrouter", "name": "OpenRouter", "api_type": "openai-compatible", "base_url": "https://openrouter.ai/api/v1", "limits": {"max_attempts": 3, "max_retry_wait_seconds": 60}}
  ]
}
```

Use verified model IDs and compatible effort choices from the current provider catalog. Custom provider entries use the same definitions and deployment key names as Admin → AI; copy approved request/data-policy options with the entry. Construction validates native effort and keys locally. A live comparison with explicit compatible effort reads model metadata and applies the same capability/effort allowlist as an administrator save before opening the ledger or sending generation. Missing metadata or an unsupported effort is refused. Native keys remain `ANTHROPIC_API_KEY`, `OPENAI_API_KEY` and `GEMINI_API_KEY`; the OpenRouter entry uses `FINALFM_PROVIDER_KEY_OPENROUTER`. The evaluator reads process variables directly and does not load `.env`.

Save the confirmed Prices/Costs response to a private JSON file. `-pricing` accepts versioned `PricingSettings` or its `{ "settings": ... }` API envelope. Built-in verified rates remain available; unpriced model/endpoint combinations block dispatch. Suggested catalog rates require the same explicit confirmation as production. Allowance admission is based on estimates and is not a hard billed-dollar ceiling.

A real API run requires both `-live` and a positive isolated allowance:

```sh
scripts/go.sh run ./cmd/story-judge-eval -mode writer \
  -inputs /private/comparison-inputs.json \
  -comparison /private/writer-variants.json \
  -pricing /private/confirmed-prices.json \
  -out /private/new-writer-results \
  -live -budget-usd 2 -timeout 3m
```

The output directory must not already contain `report.json`, `report.md` or `usage.sqlite`. Artifacts use private file permissions. The isolated ledger has one concurrent job/attempt and a 24-hour allowance window; retries reserve separately and unresolved attempts retain their existing charge. No production allowance is refilled. Failed pipelines produce a nonzero exit after available results are written. Ctrl-C stops new cases and retains obtained metrics and accounting.

## Assessment

Reports show final pass rate, spoken-word length, total pipeline latency, provider attempts, computed cost subtotal and provider-reported cost subtotal. Missing usage or costs remain unknown; a missing reported cost is never zero. Subtotals include retries, cuts, revisions and checker attempts. Pass rate uses all attempted cases, so a failed call cannot improve a writer's acceptance rate. Failed-case classes remain visible in JSON. Reports contain opaque case IDs, hashes and metrics, with no copied source evidence, generated drafts, reviewer objections or additional instructions; they are unsuitable as transcripts for a quality review. The opt-in `-transcripts` flag also writes private `transcripts.jsonl` with mode 0600: one final generated dialogue per completed variant/input case, including checker-rejected revisions, with case IDs, the frozen-spec hash, pass/failure status and spoken-word count. It contains no source evidence or checker objections, is written as each case finishes and is never overwritten; an existing `transcripts.jsonl` refuses a run even without the flag. The redacted report pins the closed file with `transcripts_sha256`; without the flag, no transcript file or hash is written.

A production checker is a model, not independent factual verification. Before changing the selected writer, review the same sample blindly against its retained evidence, including passed scripts, and compare unsupported claims, omitted specifics, spoken-ID failures, date handling and naturalness. Run a separate human listening sample after text review. API acceptance, transport fixtures and agreement between model reviewers do not establish factual accuracy, voice quality or live provider reliability. No real API or listening result is claimed by the included synthetic fixtures.
