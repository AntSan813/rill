# Blue/green application overlap

## Scope and rollout contract

The application supports cooperating processes on one VM sharing a WAL SQLite database and audio directory. HTTP readiness is independent of background leadership, so a standby can serve traffic before the old slot stops. Systemd templates, nginx switching, the stable operator symlink and promotion are separate work.

Both overlapping releases must implement this coordination protocol. The first installation from a pre-protocol release requires stop/start; a pre-protocol rollback must also use stop/start. A binary that ignores leases/claims cannot safely overlap a cooperating binary. This requires an operational bootstrap, not a product decision.

## Leadership and scheduled work

`cmd/rill/main.go:249` creates a random process identity shared by the background leader and audio manager. `internal/store/background_lease.go:28` acquires leadership with an atomic conditional write. Renewal and release require the current owner; an expired heartbeat cannot resurrect a term. The existing immediate SQLite transaction configuration remains in use; no row-lock SQL is introduced.

`internal/background/leader.go` specifies 15-second renewals, 45-second persisted expiry and one-second contender polling. The holder fences itself on a monotonic deadline five seconds before persisted expiry, including while a SQLite busy wait outlasts a renewal context. Successful renewal must finish before that earlier deadline. Renewal continues while workers drain; release follows actual worker completion.

These bounds assume one stable shared host wall clock and prompt scheduling/cancellation. The five-second margin accommodates only combined forward clock movement, timer/scheduling delay and cancellation delay smaller than that margin. An arbitrary forward step (for example 60 seconds) or a suspended process can still permit overlap before the holder observes loss. A backward step can extend a crashed holder's apparent lifetime by the size of the step. The 45-second crash-takeover bound therefore applies under the stable-clock assumption, not across arbitrary clock changes. The same assumption applies to recording claims and capacity expiry. Coordinate disruptive clock changes with stopped application slots; this protocol supplies no distributed fencing at a provider. Eliminating arbitrary-step/suspension overlap would require a different shared-clock/fencing protocol and is deferred from this application fix. Revisit if host clock discipline or observed process suspension cannot meet the margin; the residual risk follows from the clock model, not an executed host-clock experiment.

The following autonomous work runs only inside the acquired term (`cmd/rill/lifecycle.go:17`):

| Work | Schedule / lifetime | Location |
| --- | --- | --- |
| Creator-generation and station-suggestion recovery | Before any worker starts; thereafter every 15 seconds for a retiring HTTP process that subsequently dies | `cmd/rill/lifecycle.go:17`; `internal/store/creator_generation.go:42`; `internal/store/station_assistant.go:33` |
| Temporal runtime, SDK worker/pollers, reconnect and health observation | Reconnect delay 5 seconds; health interval 15 seconds | `internal/workflows/runtime.go:128` |
| Temporal activity heartbeat | Every 10 seconds during a registered activity | `internal/api/workflows.go:275` |
| Workflow dispatch and expired-pending reconciliation | Every 5 seconds | `internal/api/workflows.go:457` |
| News acquisition / `StartNews` | Immediate check, then configured interval, default 2 minutes; explicit wakes | `internal/api/news.go:144` |
| `runDeveloperPreparation` | At most 30 seconds between passes, plus source/settings wakes | `internal/api/developer_preparation.go:50` |
| Optional/durable audio continuations of those workers | Canceled with the worker and joined by `WaitBackground` before release | `internal/audio/shared.go:245` |

The audit also found request-derived fanout/continuations: source/article fetching, provider-catalog metadata, audio tasks, password-reset mail, and access-request mail. They are not autonomous production schedules. They retain their request/job bounds and shutdown handling. The new leadership, claim and capacity heartbeats/watchdogs are coordination operations; they run as needed even on a process serving requests without background leadership.

Recovery updates exclude exact station/resource receipts with an unexpired `production_capacity` job row. Job admission precedes receipt creation, protecting the creation-to-task-start interval as well as active jobs on either slot. Expiry does not restart a failed creator/setup request; recovery records interruption. The periodic leader sweep closes the case where blue dies during HTTP drain after green has acquired leadership.

Graceful stopping and hard abort have separate contexts throughout the leader, background lifecycle and Temporal runtime. SIGTERM stops dispatch/polling through SDK `Worker.Stop`, while existing activity roots, their ten-second heartbeats and completion RPC transport remain live. SDK stop grace uses the same configured application drain bound (12 minutes by default), rather than the former 25 seconds. Startup namespace verification still stops promptly. Actual lease loss, the earlier lease safety deadline, or the final drain deadline hard-cancels activity/provider work and RPCs.

The draining process keeps renewing background leadership until the SDK has joined its activities and their exact task-token completion responses, and background audio has joined. Only then does it release the lease. Under healthy Temporal transport and the stated clock assumptions, the successor cannot poll while blue is still finishing, so graceful promotion does not wait for heartbeat expiry or purchase a replacement activity. New background dispatch waits for that handover. Hard loss, crashes or an outage long enough to lose the Temporal activity remain uncertain outcomes, not provider-side exactly-once guarantees.

Browser-owned renders retain their separate final-abort lifetime and recording claims while HTTP drains. Optional work joined from another process retains its original optional priority: a leader stop may cancel it and share the canceled outcome with that waiter. A live waiter preserves that remote cancellation as an error; it substitutes a local cancellation cause only when that cause is non-nil. It does not turn cancellation into an empty successful asset or silently purchase a replacement.

## Startup audit

The HTTP binary uses `Store.OpenApplication` (`internal/store/store.go:51`). `internal/store/application_schema.go:12` refuses legacy schemas requiring old ALTER/drop/copy migrations before changing schema or rows. Fresh schemas create complete table definitions. Application startup skips the historical usage-charge backfill; `internal/store/admission_historical.go:14` computes the same known historical charges at read time, leaving stored JSON and NULL charge columns unchanged. Legacy `Store.Open` remains available for the repository's explicit offline compatibility/migration tools and tests; it is not the HTTP startup path.

| Startup operation | Overlap behavior |
| --- | --- |
| Additive table/index creation | `IF NOT EXISTS`; new coordination tables remain empty until runtime acquisition/admission |
| `EnsureChannel` | Insert-on-conflict-do-nothing; saved settings win (`internal/store/channels.go:13`) |
| `EnsureCatalog` | Immediate transaction; an initialized catalog only reads its marker. Application preflight refuses populated pre-catalog legacy data requiring rewrites (`internal/store/catalog.go:56`) |
| Usage pricing / production policy / advertising defaults | Insert-on-conflict-do-nothing; existing policy, Stop, allowances and tracking boundary are preserved |
| Listener schema/tracking | Complete fresh definitions; existing required columns checked by application preflight; tracking insert ignores an existing row (`internal/store/listeners.go:110`) |
| Model selections and provider credentials | Read locally without provider requests; missing initial settings seed once |
| Runtime speech-identity reconciliation | Can append a settings revision, so moved under leadership. Takeover reloads saved models/providers under the existing settings mutex, retaining the manager and gate (`internal/api/leader_settings.go:14`; `internal/providers/credentials.go:270`) |
| Optional seed import | Moved after leader acquisition and recovery because it can change reporting and invoke matching |
| Matcher registration, auth construction, feed validation, static-file checks | Local construction/read-only configuration; no provider dispatch |

Cached primary and secondary producers refresh station saves from SQLite at their next boundary without regressing a newer local version (`internal/api/stations.go:91`; `internal/editorial/producer.go:109`). This prevents a standby from retaining old cast/settings indefinitely after another slot saves them.

## Paid entry-point audit

| Entry point | Request on a non-leader? | Cross-process protection |
| --- | --- | --- |
| Segment/show/bridge speech, voice auditions, host-segue text plus speech | Yes | Audio claims wrap the same shared-job keys; legacy individual utterances have their own existing-cache-key claims (`internal/audio/claims.go:51`; `internal/audio/audio.go:301`) |
| Missing finite-listening script/review/publication and speech | Yes | Composite audio claim; an additional station production lock spans script/frame cache lookup through private-cache/publication persistence, covering different listener preparation identities (`internal/store/production_lock.go:15`; `internal/editorial/prepare_listening.go:44`) |
| Ordinary dialogue, length correction, review and frame explanation | Through explicit preparation or activity | Same station lock; successful waiters reread their own selection/history and existing caches, rather than reuse another listener's personalized result |
| Creator document drafting | Yes | Existing immediate transaction and unique `(station_id,request_id)` receipt; only `started=true` starts a task (`internal/store/creator_generation.go:182`) |
| Station setup suggestions | Yes | Existing exact durable request receipt (`internal/store/station_assistant.go:82`) |
| Story matching | Yes, through explicit import/refresh | Existing article claim and compare-and-swap retry receipt (`internal/store/story_matching.go:42`) |
| Story judge | Yes, through explicit preparation | Existing attempted claim keyed to exact evidence/settings; failed/uncertain attempts retain it (`internal/store/story_judge.go:23`) |
| Storyline grouping and review | Yes | Existing durable frame-assessment claim (`internal/store/storylines.go:35`) |
| Durable dialogue/review/cut/speech activities | Worker only | Single leader plus existing workflow/stage attempt receipts (`internal/store/workflows.go:484`), and audio claims where applicable |
| Research evaluation CLIs | Separate explicitly executed tools | Not started by the app; excluded from slot orchestration |

Claim owners renew every 15 seconds with a 45-second wall-clock expiry; other processes poll every 250ms. Only the owner consumes job admission capacity. Outcomes retain media/publication identifiers and safe error categories, excluding prompts, transcripts, response bodies and filesystem paths. A completed generation remains addressable while a later explicit retry owns the same key, so existing waiters receive the generation they joined. An expired owner cannot publish its claim outcome or audio cache. Same-process in-memory joining remains in place.

Receipt-backed creator/setup `StartTask` jobs use the shared bounded/detached/drained lifecycle directly. Their existing unique durable receipts own deduplication, and their callbacks own failure persistence and capacity release. No asynchronous second recording-claim acquisition can bypass those callbacks after task acceptance. Recording jobs continue to acquire claims and admission normally.

A lease cannot establish provider-side exactly-once execution after a crash that loses an in-flight response. Expiry takeover can make a new attempt; unresolved prior monetary reservations remain charged as before. No provider idempotency guarantee or realized-price ceiling is added.

## Added SQL

All three additions are empty at schema creation. Runtime clocks are application-supplied integer Unix nanoseconds; schema contains no SQLite date/time functions.

```sql
CREATE TABLE IF NOT EXISTS background_leases(
  name TEXT PRIMARY KEY,
  owner_id TEXT NOT NULL,
  expires_at_ns INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS work_claims(
  key TEXT NOT NULL,
  token TEXT NOT NULL,
  owner TEXT NOT NULL,
  state TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  completed_at INTEGER NOT NULL DEFAULT 0,
  outcome BLOB,
  PRIMARY KEY(key, token)
);
CREATE UNIQUE INDEX IF NOT EXISTS work_claim_running
  ON work_claims(key) WHERE state='running';
CREATE INDEX IF NOT EXISTS work_claim_completed
  ON work_claims(key, completed_at);

CREATE TABLE IF NOT EXISTS production_capacity(
  id TEXT PRIMARY KEY,
  owner_id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('job','attempt')),
  payer_id TEXT NOT NULL,
  station_id TEXT NOT NULL,
  resource_id TEXT NOT NULL,
  expires_at_ns INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS production_capacity_live
  ON production_capacity(kind, expires_at_ns, payer_id);
CREATE INDEX IF NOT EXISTS production_capacity_resource
  ON production_capacity(station_id, resource_id, kind, expires_at_ns);
```

Sources: `internal/store/background_lease.go:10`, `internal/store/work_claims.go:24`.

## Admission

Attempts were already persisted before `Client.Do`, not merely at settlement. `internal/store/admission.go:264` inserts the reserved usage event, and now its attempt-capacity row, in the same immediate transaction that checks policy, money and live global/payer counts. `internal/store/capacity.go:53` similarly checks and reserves job capacity atomically.

The new `production_capacity` rows expire after 45 seconds and renew every 15 seconds, subject to the shared-wall-clock qualification above. Independent watchdog cancellation survives `context.WithoutCancel` for detached jobs (`internal/usage/capacity.go:48`). A crashed process frees concurrency after that expiry. Releasing/expiring capacity never releases unresolved dollar reservations. Overall/payer/scoped/weekly budget logic, rate snapshots, Stop and retries retain their existing semantics. Status reports shared SQLite concurrency rather than process-local scope.

Expired capacity metadata and completed work generations are retained. Pruning/retention policy is deferred maintenance: the trigger is sustained accumulation, impact is database growth rather than incorrect admission, and it should be revisited with measured row volume. No startup cleanup rewrites are introduced.

## Readiness, drain and operator sockets

`GET /health/ready` returns HTTP 200 with exact JSON `{"status":"ready"}` only after request-service startup, and HTTP 503 with exact JSON `{"status":"unavailable"}` before readiness or once drain starts. Both have `Content-Type: application/json`; the route requires no credentials and exposes no runtime details (`internal/api/readiness.go`). `/health` retains its existing response. During drain, newly entering application requests receive retryable 503 while handlers already entered may finish.

`cmd/rill/lifecycle.go:72` orders shutdown as follows:

1. Mark readiness draining.
2. Stop autonomous production and Temporal polling; join in-flight activities with live heartbeat/completion transport and their audio continuations while renewing leadership, then explicitly release leadership.
3. Call HTTP `Shutdown` for both TCP/operator servers concurrently and wait for completion.
4. Wait for retained request-driven audio tasks.
5. Cancel the final audio lifetime and return, allowing auth cleanup and the deferred store close.

`-drain-timeout` defaults to **12 minutes**, covering the 10-minute recording/job bound and 11-minute HTTP write timeout with margin. The Temporal worker stop timeout is wired to that same flag. This is one shared bound, including background stop. Expiry closes HTTP connections, aborts audio/activities/transport and allows up to five seconds to join audio and background receipt cleanup. Set **`TimeoutStopSec=13min`** for the default; retain at least roughly one minute above a changed drain flag. A 60-second unit cannot support the advertised drain. Slot units with the required timeout belong to the separate host branch; no unit/promoter edit or host verification is included here. Unexpected HTTP serve failures retain a nonzero exit status after the drain and deferred cleanup (`cmd/rill/main.go:37`).

Slots bind distinct protected absolute operator socket paths. Directory locking and no-replace publication prevent concurrent starts from replacing a live socket (`internal/auth/operator_linux.go:81`); close removes only the socket inode it created (`:162`). A client may connect through a stable symlink, but a server refuses to bind over a symlink. `scripts/rill-operator --socket ...` selects a concrete or stable client path; the existing path is only its default. No stable symlink is implemented.

## Frontend

Safe GET/HEAD reads retry 502/503/504 up to three times using the existing 3/6/12-second backoff, Retry-After and cancellation (`frontend/src/lib/transient-retry.ts:13`; `frontend/src/lib/http.ts:77`). Existing retryable production calls recognize gateway failures; existing explicit business/configuration blocked states remain terminal (`frontend/src/lib/production-retry.ts:12`). Ordinary mutations and 4xx retain their previous behavior. Session/public-read deadlines remain bounded.

Server-URL native recording network errors retry the same URL at most three times, restore the current position after metadata, and preserve explicit seeks during backoff. Each reload snapshots the latest `playbackRate` immediately before `load()` resets it, then restores it before `play()`, including speed changes during backoff and repeated retries. Blob, decoding and unsupported-source errors retain their previous behavior. Pause, Stop, source replacement and stale play promises cancel/fence continuation (`frontend/src/lib/recording-playback.ts`; `frontend/src/hooks/use-player.ts:569`). Owner/system analytics retain automatic transient-read recovery and separately test retry exhaustion, visible error text and successful manual Retry.

## Verification

All provider checks use local fakes; no real provider call or deployment is part of this change. Aggregate command results are recorded at the end of this report.

New behavioral checks cover two SQLite handles, exclusive leadership, explicit handover, expiry takeover, recovery protected by live jobs, two managers sharing one paid recording, dead-owner takeover, shared failures, legacy utterance sharing, script serialization, durable global/payer caps, unchanged monetary reservations, strict startup, stale takeover settings, operator socket races/symlinks, and slow HTTP/audio drain with readiness 503 and storage available until completion.

Negative controls use Go overlays unless otherwise stated, leaving the final tree intact:

| Removed behavior | Observed failure |
| --- | --- |
| Live-leader acquisition condition | Second handle acquired while first lease remained live |
| Explicit release / expired acquisition | Successor failed to acquire after release / expiry |
| Background expiry cancellation | Fake worker remained running past its term |
| Standby gating | Fake recovery ran on the non-holder |
| Each recovery live-capacity exclusion | Live creator/setup receipt changed to failed |
| SQLite audio claims | Duplicate recording/failure/legacy utterance provider calls and premature takeover |
| Audio workflow cancellation | Background drain failed to stop its detached activity |
| Claim renewal fencing / completion lookup | Expired owner resurrected / cache-acquire race purchased again |
| Durable capacity branch | Two processes admitted two jobs/attempts at each one-slot global/payer cap |
| Capacity expiry / cancellation / monetary fallback | Crashed slot retained, detached work survived, or historical charge totals changed |
| Awaiting HTTP shutdown | In-flight handler lost its context/store before completion |
| Request audio tied to immediate shutdown cancellation | Audio ended before the request drain finished |
| Draining readiness condition | Readiness stayed 200 during drain |
| Station script lock | Second process purchased identical script |
| Strict application startup | Legacy ALTER/copy migration ran instead of refusal |
| Standby model refresh | Leadership remained stuck on an obsolete revision |
| Station snapshot refresh | Other-slot save remained stale |
| Equal-clock generation fence | Existing deterministic grouped-preparation fixture looped until timeout |
| Gateway/media recognition (temporary frontend revert, restored) | GET/production returned gateway failure; recording entered failed state without retry |
| Metadata restoration guard (temporary frontend revert, restored) | Reload reset saved media position to zero |

Independent review findings accepted and fixed: background audio must be joined before release; late dying HTTP jobs need bounded recovery; takeover must refresh persisted model state and share the settings-save lock; cached stations must refresh another slot's saves; media retry must respect a seek during backoff. No accepted high-impact finding remains open. No product decision is required for the implemented application changes.

### Initial implementation checks

| Check | Result |
| --- | --- |
| `GOFLAGS=-p=1 scripts/go.sh test ./...` | Exit 0 on the final application tree. Package concurrency was bounded while other local checks ran. |
| `scripts/go.sh vet ./...` | Exit 0, no diagnostics. |
| `scripts/go.sh build ./...` | Exit 0. |
| Race checks | Exit 0 for new overlap/claim/drain/station/model tests in audio, background, main, editorial and API; separate usage/store capacity/historical race checks also exited 0. |
| `npm run build` and `npm run typecheck` | Both passed. |
| Frontend module units and native media journeys | 28 new cases qualified through `npm run test:e2e`; there is no standalone unit-test script in the existing package. |
| Player browser run | 315 cases: 306 passed, seven existing skips, two failures. One admin-screen assertion still expected an immediate persistent 503; it was updated to verify all bounded retries before the same error/auth assertions. The other was a neon Stop-click stability timeout. Both isolated final reruns passed; all 308 executable cases are qualified across these runs, rather than an exit-zero full browser rerun. |
| `python3 -m unittest discover -s deployment -p '*_test.py'` | 492 passed, including schema portability and promoter tests. |
| Documentation links | 1,050 local links across 125 Markdown files checked. File enumeration used `rg` instead of invoking git. |

The browser run used the final bundled frontend, four workers, no retries and the installed Chromium:

```sh
PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH=$HOME/.cache/ms-playwright/chromium-1234/chrome-linux64/chrome \
FINALFM_E2E_BUILT=1 E2E_PORT=5195 npm run test:e2e -- \
  tests/finite.spec.ts tests/listener.spec.ts tests/prepared-recordings.spec.ts \
  tests/story-boundaries.spec.ts tests/stage-continuity.spec.ts \
  tests/transition-sounds.spec.ts tests/transition-sounds-ui.spec.ts \
  tests/transition-sound-contract.spec.ts tests/player-styles.spec.ts \
  tests/player-style-contract.spec.ts tests/commercial-ads.spec.ts \
  tests/public-listening.spec.ts tests/accounts.spec.ts tests/onboarding.spec.ts \
  tests/recording-network.spec.ts tests/recording-playback-unit.spec.ts \
  tests/transient-retry-unit.spec.ts
```

`finite.spec.ts` “Play requests replacement preparation while retaining ready cached audio” passed in that run. The two isolated reruns used one worker and retained their assertions; the neon case passed without a source/test change. Desktop dark and phone light caught-up screenshots were inspected; internal scrolling and player controls remained within their viewports.

An early Go run exposed an equal-clock completed-claim loop; the existing deterministic grouped-preparation fixture reproduced it, the generation fence was fixed, and removing that fence again failed the fixture by timeout. Another full Go attempt found the expected schema allowlist updates plus one untouched article-capture timing failure under concurrent load. The allowlists now pin the exact new SQL and require the three new tables to remain empty; the capture test passed alone and the final complete Go run passed. Assertions and capture deadlines were retained.

Representative regression locations: `internal/store/background_lease_test.go:12`, `internal/background/leader_test.go:14`, `internal/store/background_lease_test.go:49`, `internal/audio/claims_test.go:74`, `internal/audio/claims_test.go:107`, `cmd/rill/lifecycle_test.go:18`, `internal/editorial/process_test.go:37`, `internal/api/station_overlap_test.go:13`, and `cmd/rill/models_test.go:98`.

No git operation, commit, dependency installation, protected configuration edit, live data access, production listener, SSH identity, remote host, real provider request or deployment was used. Fixture URLs containing the default port are inert test inputs; test listeners use isolated ports.


### Review corrections and negative controls

The follow-up review accepted the application findings below. The systemd finding remains a required host-branch integration: this worktree deliberately leaves deployment units unchanged and requires the slot units to provide `TimeoutStopSec=13min`. Independent source/test review of these corrections found no further consequential issue.

| Finding | Correction and regression coverage | Observed negative control |
| --- | --- | --- |
| Paid Temporal work canceled by SIGTERM | Separate graceful-stop and hard-abort contexts; retain leadership, activity heartbeats and completion transport until SDK stop joins. The real SDK/bufconn test blocks a local activity and then its exact completion acknowledgement; separate tests cover hard abort, stolen lease, three-TTL drain, namespace startup and lifecycle wiring. | Binding the activity root to graceful stop fails both drain/abort tests; binding only RPC transport to graceful stop prevents drain heartbeats. Restoring 25-second worker stop grace fails its configured-bound assertion. Binding the leader activity root to graceful stop fails the two-handle drain; removing hard-loss cancellation fails stolen-lease coverage. Passing the wrong lifecycle root fails the activity-lifetime test. Removing namespace startup cancellation fails prompt graceful stop. Removing final-bound background join returns before cleanup. All controls exit 1. |
| Accepted creator/setup task skips cleanup after failed recording claim | Receipt-backed `StartTask` bypasses redundant audio claims/admission, retaining callback execution and the existing bounded/drained lifecycle. Both creator and setup tests create real SQLite receipts and one-slot durable capacity, prove a claim-acquisition rejection, and verify failed receipt persistence, slot release and subsequent admission. | Restoring claim-backed task dispatch leaves both receipts running, live job/payer counts at one, and the next one-slot job denied. Both subtests fail. The acquisition fault uses a SQLite rejection trigger; the literal five-second busy wait was not replayed. |
| Shared cancellation becomes empty successful audio | Preserve the shared error unless the local context has a non-nil cancellation cause. Two managers/two SQLite handles join one blocked recording; blue aborts while green stays live. | Restoring unconditional cause substitution returns green nil error and an empty asset. The regression fails; it also asserts one provider call and no cached playable recording. |
| Native reload resets playback speed | Restore the latest rate immediately around `load()`. Unit coverage models the native reset, changes speed during backoff and covers all three retries; a native Chromium player journey verifies saved/UI 1.5×, the same recording and restored position. | Removing rate restoration makes the unit observe 0.75→1 and the real media element observe 1.5→1. Both fail while URL/position checks still pass. |
| Wall-clock steps invalidate an unconditional expiry bound | Fence the holder at monotonic elapsed 40 seconds for the default 45-second lease, and qualify takeover/expiry under clock/scheduling assumptions. A virtual-clock test blocks renewal beyond its context and checks hard cancellation at the five-second margin. | Removing the safety margin leaves the draining activity live at 40 seconds and fails the watchdog test. This is no claim of safety across arbitrary real clock steps. |
| Analytics error/manual Retry assertions removed | Keep automatic recovery and add owner/system exhaustion → visible error text/button → manual successful recovery, with exactly four failed GETs and one manual GET; read-only/auth assertions remain. | Temporarily disabling each manual Retry handler fails both new owner/system tests after exhaustion/error assertions pass. Original component files were restored exactly. |
| Dead `ownerIndex` | Remove the unused count/scan and retain the legacy-index decision and existing source-scope migration checks. | No new behavioral test for dead-code removal; existing store checks cover the retained contract. |

Go controls use isolated overlays and keep the application tree intact. Frontend controls temporarily remove only the relevant behavior and restore exact files before final builds/checks. Every new regression test was observed failing under its corresponding control. The host timeout/documentation qualification introduces no artificial application test.

These checks do not establish live production-schema compatibility, real Temporal-server failover, systemd integration, physical-device playback or provider-side exactly-once behavior. No live database, host clock, service manager or deployment was inspected or changed. The real SDK fixture runs against a local in-memory gRPC server and a local function; no paid provider runs. Real clock discontinuities, disruptive process suspension and completion cleanup beyond the final bounded grace remain outside the guarantee.


Review-fix locations (line numbers refer to this working tree):

| Area | Application changes | Regression locations |
| --- | --- | --- |
| Graceful activity/transport drain | `internal/workflows/runtime.go:120`, `:169`, `:340`; `internal/workflows/config.go:16`, `:28`; `cmd/rill/main.go:271`, `:279`; `cmd/rill/lifecycle.go:17`, `:55`, `:105` | `internal/workflows/runtime_drain_test.go:97`, `:174`; `internal/workflows/runtime_test.go:150`, `:628`; `cmd/rill/lifecycle_test.go:181`, `:218` |
| Leader lifetimes and early watchdog | `internal/background/leader.go:36`, `:101`; `internal/store/background_lease.go:9` | `internal/background/leader_test.go:14`, `:83`; `internal/background/leader_clock_test.go:21` |
| Receipt task cleanup | `internal/audio/shared.go:31`, `:129`, `:139` | `internal/audio/task_receipts_test.go:17` (creator and setup) |
| Shared canceled outcome | `internal/audio/shared.go:214` | `internal/audio/claims_test.go:165` |
| Claim clock qualification | `internal/audio/claims.go:17` | Covered by the documented stable-wall-clock assumption; no arbitrary-step proof |
| Playback speed after reload | `frontend/src/lib/recording-playback.ts:33` | `frontend/tests/recording-playback-unit.spec.ts:69`; `frontend/tests/recording-network.spec.ts:51` |
| Analytics exhaustion/manual recovery | Existing application behavior retained | `frontend/tests/analytics.spec.ts:8`, `:22`, `:110` (owner and system) |
| Dead source index count | `internal/store/source_scope.go:22` | Existing source-scope/store tests |
| Runtime signature compatibility | `internal/api/temporal_integration_test.go:83` | Existing explicit-local-Temporal helper; not activated against a real server |
| Required host drain and exact readiness response | Documentation only: timeout and readiness sections above | Existing `cmd/rill/lifecycle_test.go:18` still checks exact readiness JSON/content type before startup, when ready and during drain |


### Review-fix executed checks

All checks use local fixtures and the existing dependencies. Go package concurrency was bounded with `GOFLAGS=-p=1`; the final test/race commands also used `GOMAXPROCS=2`. The final Go build disabled VCS stamping with `-buildvcs=false`. Normal successful-package caching remains enabled.

| Check | Result |
| --- | --- |
| `scripts/go.sh test ./...` | Final complete command exit 0. |
| `scripts/go.sh vet ./...` | Exit 0, no diagnostics. |
| `scripts/go.sh test -race ./internal/background ./internal/audio ./internal/store ./internal/workflows ./cmd/rill` | Final complete command exit 0 for all five packages. |
| `scripts/go.sh build ./...` | Exit 0. |
| `npm run typecheck`; `npm run build` | Both passed on the final frontend source. |
| Frontend module units and touched/player Playwright specs | Exit 0: **324 passed, seven existing onboarding skips, zero failures**, all 331 cases accounted for in 17.4 minutes, two workers, zero retries. Includes all new rate/manual-recovery cases and all recording, transient-retry and usage-limit module units. |
| Go and frontend negative controls | Each new test fails under its respective control as described above; final controls retain the corrected test fixtures. |
| Documentation links | 1,050 local links across 125 Markdown files passed; enumeration uses `rg`, with no git invocation. |

The first complete Go run failed only the newly shortened 200ms leadership fixture: its lease expired under concurrent machine load while the fixture held the simulated activity open. The final fixture uses a two-second lease with 100ms renewals and a six-second held-open drain, preserving three full lease lifetimes and every no-overlap/lifetime assertion. The final focused check, complete Go command and all requested race packages pass. Restoring the old cancellation behavior still fails the final six-second fixture; this was a test timing correction, not an application behavior change.

An initial four-worker frontend development-server run was stopped after 16 passes and seven initial-loading/journey deadline failures, leaving the rest unfinished. The final browser run uses the bundled frontend, two workers, zero retries and the requested installed Chromium. The initial failures passed unchanged in that mode; no application assertion or deadline was relaxed.


Final browser command, run in `frontend/` against the final bundled assets:

```sh
PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH=$HOME/.cache/ms-playwright/chromium-1234/chrome-linux64/chrome \
FINALFM_E2E_BUILT=1 E2E_PORT=5196 npm run test:e2e -- \
  tests/finite.spec.ts tests/listener.spec.ts tests/prepared-recordings.spec.ts \
  tests/story-boundaries.spec.ts tests/stage-continuity.spec.ts \
  tests/transition-sounds.spec.ts tests/transition-sounds-ui.spec.ts \
  tests/transition-sound-contract.spec.ts tests/player-styles.spec.ts \
  tests/player-style-contract.spec.ts tests/commercial-ads.spec.ts \
  tests/public-listening.spec.ts tests/accounts.spec.ts tests/onboarding.spec.ts \
  tests/recording-network.spec.ts tests/recording-playback-unit.spec.ts \
  tests/transient-retry-unit.spec.ts tests/analytics.spec.ts \
  tests/usage-limits-unit.spec.ts --workers=2
```

Final check logs: `/tmp/rill-overlap-review-fixes/go-test-final.log`, `go-vet-final.log`, `go-race-final.log`, `go-build-final.log`; browser log: `/tmp/rill-frontend-final-player.log`. Root Go negative controls and their failure logs are in `/tmp/rill-overlap-review-fixes/controls/`; audio controls are in `/tmp/rill-audio-review-controls/`; frontend controls are `/tmp/rill-frontend-negative-speed.log` and `/tmp/rill-frontend-negative-analytics.log`. These are local review artifacts, not repository dependencies. A final hash check confirms all 22 recorded changed source/test/readiness files match the final-check tree. Readiness JSON is retained; deployment units, protected frontend configuration, live data and remote hosts were not changed. No commit or push is part of this no-git task.
