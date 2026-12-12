# Weekly AI usage limits

Stations have weekly administrator limits and optional lower owner limits. Shared AI work has a separate weekly limit. Limits apply to conservative estimates from configured model rates, including retained reservations; they are not provider invoices, commercial plans or payment promises.

**Admin → Usage limits** shows Spent this week, the derived Weekly total and Resets in; station names, owners, use, effective limits and administrator edits; Shared; Pause all AI work / Resume; the default limit for new stations and timezone. **Admin → AI** shows a compact summary linking to Usage limits. **Studio → Usage limit** lets an owner lower that station's limit, with the administrator limit shown as the maximum. Account-wide production funding controls are retired. Concurrency remains configured at the backend and is not shown in these forms.

## Weekly policy

The existing `production_policy` JSON gains optional `weekly`; no table SQL changes, startup migration or startup policy rewrite occurs. A missing `weekly` retains the complete existing explicit-window policy and restrictions until an administrator explicitly saves weekly limits.

```json
{
  "version": 22,
  "weekly": {
    "timezone": "Europe/Lisbon",
    "default_station_microusd": 3000000,
    "shared_microusd": 2000000,
    "stations": [
      { "station_id": "ai-tech", "admin_microusd": 6000000 }
    ]
  }
}
```

Dollar values are nonnegative integer micro-dollars; $1.00 equals 1,000,000 units. The largest supported value is 9,007,199,254,740,991. Zero stops new work in that scope. The editor accepts up to six decimal places. `owner_microusd`, when present, is written through the authorized station route and retained across administrator saves. Owners may clear it or set it no higher than the current administrator maximum. Effective station limit is `min(admin_microusd, owner_microusd)` with an absent owner limit inheriting the administrator amount. An administrator can subsequently lower the maximum below an existing owner choice; the smaller limit still applies.

Weeks begin Monday at 00:00 in one administrator-chosen IANA timezone, default UTC. Windows are start-inclusive and end-exclusive; calendar-date arithmetic preserves midnight through daylight-saving transitions. The reset is automatic and does not update policy JSON or erase ledger rows. Reservation time determines the week even when a result settles later.

A timezone change preserves the current week and its charges. The server saves `pending_timezone` and `timezone_effective_at` in the existing weekly JSON, scheduled for the next reset under the active timezone. The form shows the selected pending zone and **Takes effect after the reset on <date>**, using the active timezone for that date. A change saved exactly at a reset waits until the following reset. Replacing or canceling a pending change preserves the current boundaries. After activation, the first new-zone window starts at that old reset and ends at the next Monday midnight in the new zone; this transition window can be shorter than seven days. A saved `period_start_floor` retains that clipped start across subsequent settings saves so prior-period charges cannot re-enter it. Admission, administrator/AI summaries, station owner views and operation spend share the same boundary function.

The displayed Weekly total is the sum of effective limits for all current stations plus Shared. There is no independent global financial cap. Deleted stations do not contribute a new allocation; their historical charges remain in total spend. New stations pin the then-current default in the existing policy transaction. Changing the default affects future stations, preserving existing limits. Station creation can therefore advance the production policy version without changing station settings or making a provider request.

## Shared and station work

The usage stage is authoritative for both current admission and historical weekly reporting:

| Scope | Stages / activity aliases |
| --- | --- |
| Shared: sort reports into stories | `story_matching`, `matcher` |
| Shared: judge stories | `story_judge`, `judge` |
| Shared: group storylines and check grouping | `story_frame`, `story_frame_review`, `grouping` |
| Station | Dialogue, factual review, creator generation, station setup suggestions, spoken storylines, segues, speech, voice auditions and all other or unknown stages |

Story matching (`story_matching`) is a Shared stage under the weekly policy and does not consume a station allowance. Matching calls use a three-second start floor, an eight-second call timeout and a four-second parent settlement margin; retries have a separate twelve-second active start budget inside their seventeen-second pass. See [matching](curation/matching.md) for the v2 receipt, retry and shadow contract.

Shared attempts retain the originating station and persisted payer in the ledger. They consume Shared rather than that station's weekly amount. Station-specific writing, review and speech consume the station's effective limit. Stage classification does not grant evidence access, widen acquisition scope or change source ownership.

Payer attribution remains platform for system stations and the active persisted owner account for owned stations. Caller input cannot select another payer. Unmapped/revoked owners and absent production capability continue to fail closed. Trusted local mode may retain its existing `local:<owner>` fallback. Payer financial allocations and account-wide owner restrictions no longer gate weekly admission. Existing process and payer concurrency values remain in force; newly encountered payers inherit process concurrency. Explicit operator/API `limits.concurrent_attempts`, `limits.concurrent_jobs` and supplied payer concurrency values can change in weekly mode, including the activation save; omitted payer settings and all retained legacy financial fields survive. These controls remain absent from the main UI. Concurrency covers one service process and restarts empty, independently of durable charges.

## Upgrade and rollback

Existing production policy v22's explicit October 9–16 window continues unchanged until the first weekly save. Merely opening the app, reading reports, restarting or previewing weekly limits makes no policy write. The page offers one **Set weekly limits** action, prefilled conservatively from the saved overall amount: divide it among current stations plus Shared, reduce each station by its saved payer/owner restrictions, preserve station restrictions as owner choices, and put the balance in Shared. A missing legacy payer gets zero station allocation. The preview total equals the existing overall amount; the proposed new-station default is the equal share. Administrators review/edit these values before saving. This is an allocation proposal, not a claim that prior explicit-window spending occurred in the displayed calendar week.

The first save enables weekly admission while preserving Stop and existing concurrency. Existing legacy financial fields remain for compatibility but are ignored by weekly admission. Ordinary later Stop, switch and administrator saves retain weekly fields and owner choices. Version conflicts return 409 and forms retain unsaved input until the user loads saved limits.

An older binary still starts: its JSON decoder ignores `weekly`, uses the retained legacy policy and may drop `weekly` on any policy save. It does not enforce weekly limits or automatic reset. A fresh weekly-only policy has concurrency but no valid legacy funding window; an older binary treats it as unconfigured. After weekly activation, recovery requires a weekly-aware artifact or forward repair; keep AI work stopped when only an older artifact is available. No backward-compatible weekly enforcement is claimed.

An older binary settling an outstanding attempt decodes and rewrites its usage JSON without the optional background marker. The ledger row and settled charge remain, but after returning to the current binary, Ahead of time weekly-share and local-day spending totals undercount those events. The current weekly admission hard cap still includes their charges; this attribution loss has no effect while Ahead of time preparation is switched off. Set preparation to **On play** (`on_play`) before rollback; see [Developer settings](developer-settings.md).

## Admission and Stop

The existing immediate SQLite transaction reads the policy, persisted payer, weekly charges and pinned model rate; computes the bounded reservation; checks Stop, scope money and concurrency; and inserts the reserved usage event before dispatch. Every retry repeats these checks at the current policy and rate. Admission requires `settled charges + retained/open reservations + new reservation <= effective limit`. A call that fits exactly may dispatch; a fully consumed or zero limit denies new admission. Job checks are preliminary and cannot bypass per-attempt checks.

An admitted historical charge with neither cost nor reservation remains unknown and blocks new work in the current week. Unknown is never zero. Timeouts, cancellation, lost responses and failed persistence retain reservations. Cached authorized scripts/audio, configuration reads and limit saves make no generated request. The existing provider transports, retry bounds and exact settlement identities remain authoritative.

Pause is the existing persisted Production Stop. It blocks the next admission, including retries and checking passes. A previously admitted request can still finish and be billed. Resume changes only Stop, retaining limits and charges. Cached playback remains available. Pending station setup suggestions pin their original weekly window and cannot purchase retries in a replacement week. Policy saves wake the existing worker without directly dispatching generation.

### Reservation and settlement rules

This is the authoritative definition of the cost estimate and charge:

1. **Input:** estimate one token per UTF-8 byte of the actual JSON request, plus 256 tokens for provider framing. This includes instructions, schemas, dialogue directions and other serialized fields. Reserve all input at the uncached rate; no cache discount is assumed.
2. **Text output:** use the maximum output tokens actually sent to the provider. Default caps remain 8,192 for Gemini and 4,096 for OpenAI/compatible text; a smaller requested cap is respected. Thinking tokens reported as output are included in settlement.
3. **Speech output:** estimate words as the larger of whitespace-delimited words and `ceil(Unicode characters / 4)` across the spoken text. Reserve `50 × estimated words + 250` output tokens. The estimate assumes 25 audio tokens/second at a slow 60 words/minute, doubled for pacing and variability, plus five seconds at the doubled token rate. These are safety assumptions, not measured guarantees. Instructions count as input but are not treated as spoken text. Speech has no provider-enforced output ceiling.
4. **Money:** sum input, cached-input and output costs using exact decimal rates, then round the combined cost upward once to the nearest micro-dollar. Budgets and charges use integer arithmetic. Admission requires `settled charges + open/retained reservations + new reservation <= budget` for the effective station limit or Shared limit. A missing/invalid rate returns `model_unpriced` and instructs the administrator to set it in **Admin → AI**. A missing/invalid request bound returns `cost_bound_unavailable`.
5. **Known usage:** settlement replaces the reservation charge with the cost of reported tokens at its immutable pre-dispatch rate. An explicit zero usage or deliberately configured free rate costs zero. A reported actual estimate above the bound remains charged in full and can put the window over budget; further admission is blocked.
6. **Unknown outcome:** timeouts, cancellation, network/read failures, lost responses, successful responses without usage and failed result persistence retain the original reservation as the charge. A recorded observation may be settled while its actual usage/cost remains unknown. Crash recovery releases only in-memory concurrency, never durable cost reservations.
7. **HTTP rejection:** a complete HTTP 4xx/5xx error response with no usage envelope (including 429/503) settles at zero because the provider rejected the request. If usage is reported, use it; an invalid/incomplete usage envelope retains the reservation. Redirect responses retain the reservation. Zero-cost rejection still appears as an attempt/error in reports.
8. **Identity:** settlement is idempotent for the exact reserved row. Payer, station, reservation time, attempt, period and rate stay fixed. Rate edits cannot reprice admitted work or historical costs. A late response never changes the reservation's window.

Browser preparation follows the saved developer preparation depth (zero to two successors). Optional **Ahead of time** preparation fills each station's readiness target through the same admission, caches and payer scope. Ahead spending is bounded by its weekly share and local-day pace before each story; atomic per-attempt weekly admission remains the hard cap. It leaves one process/payer job and attempt slot for listeners, so a single-slot policy defers optional work. Provider pacing keeps background priority; listener intent cancels optional work for a different target. See [Developer settings](developer-settings.md).

## API and operator access

| Route | Contract |
| --- | --- |
| `GET /v1/admin/production` | Administrator-only, no-store. Existing report and in-flight counters plus `report.usage_limits`: configured flag, timezone, current weekly boundaries, total/spent micro-dollars, unknown charges, new-station default, station rows and Shared. Before migration these are preview allocations; legacy admission remains active. |
| `PATCH /v1/admin/production` | `{version, weekly?, stopped?, ai_story_judge?, limits?}`. Weekly replaces administrator settings while retaining owner choices and scheduling timezone changes. Stop and switch-only saves preserve the policy. Legacy `limits` financial input remains available before migration; in weekly mode only its validated process/payer concurrency fields apply. |
| `GET /v1/channels/:id/production` | Existing listener-safe readiness; editors also receive `budget` with weekly/timezone, current boundaries, administrator maximum, owner choice, effective limit, charged/remaining and unknowns. Other accounts receive no budget details. |
| `PATCH /v1/channels/:id/production-budget` | Stable path; `{version,budget_microusd}` sets the owner's weekly limit. Null inherits the administrator maximum; zero stops station work. An owner cannot exceed the maximum. Authorized administrators editing another accessible station set its administrator limit. |
| `GET/PATCH /v1/me/production-budget` | Compatibility only for an unmigrated legacy policy. Weekly policies have no account-wide financial restriction; GET returns 410 directing the user to Studio. |

Administrator usage-limit metadata includes every station's ID, name, public owner handle and spending limits, including private stations, so each administrator limit can be overridden. This narrow budget authority does not grant station content, source, recording, Studio or ownership access. The separate detailed production activity rows retain their existing anonymous aggregation for other owners' private stations. Administrator saves preserve omitted station allocations. Authenticated local operator socket requests can read/save the same administrator policy; TCP clients cannot acquire operator authority. Machine credentials cannot edit usage limits. Ownership, active accounts, exact mutation Origin and optimistic policy version are rechecked. These saves do not require a production grant or confer production capability.

New work can return `station_budget_exhausted` or `shared_budget_exhausted` (429), `generation_busy` (503), or configuration/Stop/payer/rate/unknown-cost blocks (409). Legacy financial error codes remain readable before migration. Monetary blocks are terminal for automatic playback retries. Temporary generation capacity and provider delays retain the existing bounded playback retry behavior. These reads never reserve capacity.

The local operator can inspect, save and pause/resume without starting a worker or calling providers:

```sh
scripts/go.sh run ./cmd/rill-access -data /path/to/data -production-status
scripts/go.sh run ./cmd/rill-access -data /path/to/data -production-policy /path/to/policy.json
scripts/go.sh run ./cmd/rill-access -data /path/to/data -stop-production
scripts/go.sh run ./cmd/rill-access -data /path/to/data -resume-production
```

Choose exactly one action and use the current version. Operator policy saves share the same production-policy writer. Unknown usage, rate snapshots and reservations remain distinct from invoices. Speech bounds and configured rates cannot guarantee a provider invoice ceiling.

## Story judge evaluation

**AI story judge** is a default-on administrator switch in existing production-policy JSON. Its save uses the production version and preserves Stop, weekly limits and historical charges. Missing switch values read as on without modifying stored rows. Turning it off ignores cached judgments and prevents new ones; ordinary selection and explanation targets apply to unjudged stories. Its injected text getter initially selects the producer's text provider and can select the `judge` role independently. `JudgePromptIdentity` supplies the effective editable judge-instruction fingerprint so instruction edits invalidate judgments without changing model settings here. Missing/preview/failing providers and admission blocks fail open for this auxiliary step. Actual writer/speech work retains all existing admission requirements.

The optional local `story-judge-eval` command uses normal environment-selected production text transports, a separate station/usage SQLite ledger and an explicit isolated usage limit. It never opens application data, loads `.env`, changes saved model choices or spends application usage limits. Supply a new output directory for every run. Stories use the frozen rating-sheet JSON array shape `{id,title,publisher,published_at,summary,url}`; ratings use an object mapping IDs to `skip`, `mention`, `segment` or `deep` (`deep dive` is accepted as an alias).

```sh
scripts/go.sh run ./cmd/story-judge-eval -stories rating-stories.json -ratings ratings.json -brief "AI and technology, explained for a first-time listener." -out /tmp/judge-fixture -dry-run
scripts/go.sh run ./cmd/story-judge-eval -stories rating-stories.json -ratings ratings.json -brief "AI and technology, explained for a first-time listener." -out /tmp/judge-live -budget-usd 1
```

Live evaluation requires explicit environment credentials and a priced generated text provider. Optional `-pricing` supplies versioned pricing overrides; optional `-fixtures` supplies synthetic structured responses for `-dry-run`. Each attempt uses the normal `story_judge` metering/admission path. Output includes each fit/weight/kind/reason/model, a gold-versus-prediction confusion matrix, exact agreement and false skips (human segment/deep rated skip or no-fit), plus cost with unknown estimates distinct from zero. Failed model calls are recorded as failures rather than skips or agreements. Synthetic fixtures test protocol/accounting and do not establish agreement with human ratings, model quality or real-provider cost.

## Verification and remaining beta gates

Local fixtures cover weekly timezone/DST boundaries, effective minimums, pinned new-station defaults, Shared stage aliases and historical attribution, concurrent exact-limit reservations, per-retry admission, unknown-cost blocking, legacy compatibility and explicit migration, owner maximums and authority, operator socket, derived totals and unchanged Stop/Resume. Browser fixtures exercise administrator/owner saves, retained drafts, pause/resume, weekly summary links and light/dark desktop/phone layouts. They call no paid provider.

Weekly usage limits alone do not establish beta readiness. Recovery, editorial/listening review, provider usage-limit verification and physical-device playback remain separate release checks.

## References

- [Accounts and access](invited-access.md)
- [System settings](system-settings.md)
- [Finite listening](finite-listening.md)
