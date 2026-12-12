# Finite station listening

The listening API gives each listener a finite station selection and exact
completion facts. It preserves shared reporting, immutable publications and
recording reuse. The browser owns its active publication, configurable successor
preparation, passed items and Stop fencing. There is no server listening-run,
device-authority or preparation-slot ledger. Production attempt and concurrency
controls remain those in [production controls](production-controls.md).
This document describes the repository contract; hosted workflow activation and
physical-device reliability require separate verification.

Continuous station listening remains active until the listener pauses or stops it.
There is no inactivity cutoff or sleep timer. Healthy caught-up waiting continues
when a new eligible story is ready. Pause, Stop, account changes and playback
replacement fence pending browser preparation and late responses. Shared server
jobs retain their existing deadlines and production admission controls.
Single-story library replays retain their ordinary end-of-story stop.

At an automatic boundary, a ready successor keeps the finished story and stage
visible through selection reads, transition playback and recording loading.
The preparation view appears promptly when the selected story still needs
writing or recording. Boundary readiness comes from the exact successor's
readiness fields, independently of the timed Up next preview card.
Successful preparation supplies displayed script/audio readiness while an older
unpublished selection is awaiting its next poll. A different coverage or explicit
publication/segment mismatch cannot inherit that readiness.

### Background continuation contract

While a story plays, the existing preparation window resolves the selected exact
successor and confirms its recording on the server. The one recording warmup
fetches its bytes when possible. Visible selection updates replace or invalidate
that held successor, preserving arrivals and breaking-news priority. There is no
additional preparation pipeline or new production allowance.

When a confirmed successor exists, the native story `ended` callback assigns the
cue source and calls native `play()` in the same call stack. The cue or buffered
host line's own `ended` callback assigns the story source and calls `play()` in
that same stack. Neither handoff awaits a promise, schedules a delay, fetches a
response or empties the persistent element before assigning the next source.
Optional transition failure can immediately fall back to the local cue; native
play rejection retains the ordinary explicit-play recovery. Visible configured
ad breaks remain a separate intentional interruption before continuation.
Failed or stalled transitions stop and detach their source before any fallback
or device-speech continuation. Successful recorded handoffs retain the element.

This is last-confirmed-snapshot continuation, not a server reservation or an
atomic boundary-time access guarantee. Capabilities and ad policy refresh during
playback. Exact publication access and current selection eligibility are checked
alongside the successor after its native play call. Selection freshness controls
the following successor; a ranking change alone does not replace the immutable
story already on air. The read-only exact coverage request with
`?continuation=1` includes `continuation_eligible`, derived from the full shared
listening pool and recording-policy fallback, independently of display truncation.
The shared eligibility predicate preserves exact-completion and skip suppression;
the successor's own audible-half history does not revoke delayed validation.
A confirmed full frame remains eligible when
the preceding completion only makes a follow-up the preferred presentation.
A false result, an exact-identity mismatch or
an explicit 401/403/404/410 stops playback, clears the recording and reports the
existing recovery error without completing the rejected occurrence. A network
failure alone does not invalidate previously confirmed bytes. An older binary
ignores the query and returns the ordinary exact access mapping; an absent
eligibility flag retains that binary's access-only validation. Ordinary coverage
reads and completion request bodies are unchanged.
If the cached successor requires a replacement script, its current-story
preparation request runs after native playback starts alongside validation,
using the existing preparation path without replacing the active publication.
That request shares the active story's lifecycle: its browser wait and retries
survive Pause/Play, without resuming paused audio or replacing the recording.
Replacing or stopping the story cancels its wait and retries. Pause still cancels
speculative successor preparation; already admitted server production continues
normally.

Completion assertions persist and exclude finished coverage synchronously;
receipt transport, listening snapshots and ordinary telemetry dispatch follow the
native handoff. Pause fences automatic continuation. Stop and station/account
replacement fence late validation and continuation callbacks. Native pause and
end sample the media element's current position, independently of the last
`timeupdate`. MediaSession Play and Pause are idempotent commands against live
player state, including station-start setup, rather than toggles against rendered
state.
Pause retains the source, position and current-story admission once the recording
is installed, including while its initial native start or resume is pending.

A due ad is skipped at a hidden boundary: neither the Google SDK nor a timed beta
house card can delay the confirmed successor. Skipping does not count an ad as
delivered or reset its cadence; a later visible eligible boundary can show it.
Policy refreshes remain ahead of playback, on visible wake and at the existing
poll interval. No fresh policy read gates the native handoff.
The playing station retains its boundary policy across route navigation;
Google setup and placement retain their existing route restrictions.

Without a confirmed successor the existing asynchronous preparation/waiting path
remains. Hidden display polling stays disabled because a network-wait restart
cannot establish background native play permission. Becoming visible rechecks
selection and can continue an active waiting station. This change cannot force
iOS to dispatch a withheld native `ended` event or grant background autoplay;
Safari, home-screen, lock-screen and CarPlay verification on a physical iPhone is
required before shipping.

Stories, local cues and buffered host lines play sequentially on one persistent
media element. Explicit listening gestures initialize its media session before
asynchronous preparation. A source change retains that element's ordinary WebKit
playback permission. A new element can receive forwarded permission only during
the one-second window after an activated element ends; preparation waits cannot
rely on that window. This contract does not establish background, lock-screen or
CarPlay permission on a particular device.

Automatic story boundaries resolve the account's `transition_style`: `station`
follows the station's optional `transition_sound`; `chime` (Bright chime), `ident`
(Station ident), `classic` (Classic chime) and `host` (Host segue) are explicit
choices. Missing station choices resolve to Bright chime. Legacy stored or
submitted `cue` means `station` without a startup rewrite. Local sounds rotate
through six pitches and last 1.0, 1.1 and 0.46 seconds respectively, normalized
to approximately −21.5 dBFS over active 50 ms windows. Their playback deadlines
include the selected duration. They are synthesized in the browser with no
recording file or provider request.

Host mode retains preparation during active listening and the shared immutable
pair/cast/provider/variant cache. A missing, late or failed line uses the station's
local sound without waiting; an unset or host station default uses Bright chime
for that fallback. A host station default increases potential uncached demand
under the same station-owner/platform payer, Stop, funding and per-attempt
admission controls. Changing defaults or overrides preserves current playback
and publications. Transitions and picker previews never add listening time or
completion evidence. First play, manual jumps and standalone completion have no
automatic transition. Volume applies to all sounds; speed affects host speech
only. Pause, Stop and replacement cancel a boundary and fence continuation.

Browser preparation fetches the complete exact recording with the existing actor
credentials and cancellation signal. A successor whose bytes are complete at the
boundary loads those bytes through an object URL on the persistent element, with
no second server recording request. If the byte download is still pending, the
browser cancels it and streams the exact confirmed server URL with one additional
recording request. An unresolved server confirmation uses the existing asynchronous waiting path;
it is not a confirmed synchronous successor. Exact publication and eligibility
validation follow the continuation contract above. Host lines play only when already buffered; otherwise the local cue
plays without waiting. Media `preload="auto"` is not a reliable byte preload on
iOS, and invited recording responses require cache revalidation. Unprepared
starts stream the server URL directly. The server URL remains the recording
identity for exact voice maps and cached host variants.

Browser recording bytes are bounded to the current recording, one prepared
successor and one buffered host line, independently of the configurable server
preparation targets (zero to two). An object URL remains valid while playing or
paused. Its owner revokes it
once after all media elements detach it on replacement, Stop, station/account
change or abandonment. Pause cancels and releases speculative preparation; the
current paused recording remains available for resume. Host fallback checks only
an already cached alternative and never generates that fallback at a boundary.

## Read-only selection

`POST /v1/listeners/{listener}/stations/{station}/selection` accepts JSON:

```json
{
  "active_publication_id": "optional exact pinned publication",
  "prepared_coverage_ids": [],
  "passed_coverage_ids": [],
  "completed_coverage_ids": [],
  "known_coverage_ids": [],
  "baseline_complete": true
}
```

All fields are optional; each ID set has at most 1,000 unique nonempty IDs.
`GET` on the same path supplies the empty/default projection. Both handlers make
zero writes, provider calls, memory recalls or worker activations. Invited POSTs
still require the configured Origin and authenticated listener path.

`passed_coverage_ids` lasts only for this client listening run. A persisted skip
also suppresses its exact station coverage on reads, without becoming a
completion. `completed_coverage_ids` covers accepted local completions awaiting
delivery, preventing an outbox retry from temporarily reintroducing that
coverage. Neither set changes shared production or durable history.

The response is:

```ts
type CoverageKey = {
  station_id: string; story_id: string; development: number;
  treatment_epoch: number; correction_epoch: number;
};
type Candidate = {
  publication_id?: string; segment_id?: string;
  coverage: CoverageKey; coverage_id: string; coverage_provenance: string;
  story_id: string; title: string; origin: "reported" | "creator";
  mode: string; breaking: boolean; first_eligible_at: string; older?: boolean;
  script_ready: boolean; audio_ready: boolean; selection: Selection;
  preparation_needed?: boolean;
  preparation?: { id: string; state: string; stage: string; code?: string; message: string; retry_at?: string; generation?: number };
};
type SelectionResponse = {
  station_id: string; at: string; policy_version: string; preparation_depth: number;
  state: "ready" | "preparing" | "caught_up" | "passed_for_now"
    | "reporting_unavailable" | "production_blocked";
  selected?: Candidate; upcoming: Candidate[]; production_targets: Candidate[];
  incoming_count: number | null; incoming: string[];
  known_coverage: string[]; baseline_complete: boolean;
  count_unavailable_reason?: string;
  source_health: { state: string; connections: {
    source_id: string; topic_id?: string; state: string;
    last_attempt?: string; last_success?: string; next_due?: string;
  }[] };
  production_block?: { code: string; message: string };
};
```

`Selection` uses the existing curation explanation shape. Here it describes the
current listener selection, not the historical publication decision or time.
Published manifest explanations remain immutable. Connection health contains
safe source/topic IDs and check timestamps, never connector
URLs, credentials or provider error bodies. A pending script has a canonical
coverage key/ID but no publication or segment yet. Readiness checks inspect only
the existing script and local recording cache. A ready cached item remains
playable during an outage or Stop; those limitations stay visible separately.

Full production concurrency is temporary, including preparation of this
listener's successor. `generation_busy` does not become `production_block` or
`production_blocked` on a selection read. Pending coverage retains its ordinary
readiness state. Stop, configuration, payer availability, station/Shared usage
limits and unavailable speech remain separate blocks. Legacy explicit-window
restrictions remain active until weekly limits are saved.

When active selection, an exact segment read, preparation or recording encounters
a temporary transport failure, or preparation/recording
returns `generation_busy`, `provider_busy`, `request_timeout` or a recoverable
`recording_delayed` error, the player keeps preparing and
retries after 3 seconds, doubling to a maximum 30-second interval. Provider
retry advice can lengthen this wait, bounded to five minutes. Dollar exhaustion,
including `owner_budget_exhausted` and `station_budget_exhausted`, Stop, unpriced
models, authorization failures and unavailable speech never enter this retry loop.
These direct admission/error responses do not refill production allowances.
An already admitted durable operation instead reports HTTP 202 while its workflow
waits for budget or Stop to change; browser polling makes no provider request.
An offline boundary retains the active listening intent and resumes when the
connection returns; it does not mark the successor heard or create a caught-up
state. This retry policy applies to explicit listening operations, not generic
configuration mutations. A lost transport response is distinct from a confirmed
server rejection: creator writes retain their existing uncertain-operation
receipts and explicit reconciliation/retry behavior. When a story
ends with no eligible ready recording and a successor still being written, reviewed or voiced, the
between-stories handoff shows the waiting screen headed **Up next** with that
story's title, the preparing light and “Getting this story ready. It starts on
its own when the recording is done.” Its Written → Recording → Plays steps come
only from the selection's script and recording readiness; no unavailable screen
interrupts the handoff and no time is promised. Playback continues automatically
when the exact recording is ready. “You're caught up.” is reserved for a healthy exhausted
selection with no successor being prepared. Real production blocks retain
their explicit recovery screens. Pause and
Stop cancel retries; playback replacement also fences late responses. Retry preserves the listener order and arrival baseline before an exact entry
is accepted. Previously requested scripts and recordings remain cached.

On the first request omit `baseline_complete`: existing backlog has incoming
count zero. Retain that initial full `known_coverage` as the boundary baseline;
send it with `baseline_complete:true` on later polls. A later accepted boundary
acknowledges only the incoming coverage whose exact entry was accepted. Other
incoming IDs stay outside the acknowledged baseline, including when an older
ready story starts while they are preparing. Display polls and failed
preparations never acknowledge them. Retain previously known IDs across
boundaries; temporary source/config ineligibility and later reappearance of the
same coverage cannot manufacture an arrival.
The response unions a supplied complete baseline with the current pool while
within the bound. Incoming counts newly observed eligible coverage absent from
that baseline, excluding the active
coverage, durable heard facts, passed items and pending local completions. It
does not count raw evidence versions or every older unheard story. A new
baseline is appropriate when starting/reopening a station run.

The server never silently truncates the baseline. If the eligible pool exceeds
1,000, or the complete run union exceeds that bound, it returns
`baseline_complete:false`, an empty `known_coverage` and
`incoming_count:null`. An explicitly incomplete client baseline also yields a
null count. Selection still operates on the full pool; the UI must not label an
unavailable count as new stories.

The versioned working policy is `station-unheard-v3-scored`. Apply
current access, source scope, manual exclusions, active coverage, completed,
skipped or audible-half coverage and run-local passes before considering recording readiness.
Rank the full remaining pool by kind + reach + freshness + topic fit + publisher
preference, less the existing deterministic lineup diversity penalty. There are
no arrival or freshness tiers. Incoming counts and the run baseline remain
independent telemetry. Explicit manual station running-order entries lead within
each readiness group. At startup and
each story boundary, choose the highest-ranked eligible unheard story with both
script and recording ready. Preserve the same ranking among ready stories.
Higher-ranked pending stories remain unheard and retain their age, coverage and
incoming count while production proceeds separately. Reconsider them at the next
boundary once recorded; current playback remains pinned. If no recording is
ready, select the highest-ranked pending story and show its preparation state.
Listener scoring sets the producer's station-coverage mode term to zero and
recomputes the total from the same factors. Kind points use the saved judge kind
and the owner's airtime override: mention 1, segment 2.6, deep 4. Built-in segment
kinds are news, policy, politics, launch, research and funding; customer_story,
tips, event_coverage, opinion and other use mention; event_promotion uses skip.
Absent or `producer` overrides use the built-in treatment. False fit, saved
weight-skip and kind-skip exclude ordinary judged candidates; the existing
editorial override remains authoritative. Judge weight otherwise has no ranking
effect. Unjudged candidates receive 2 points; editorial importance contributes
importance × 4. The v6 judge contract and cached labels remain unchanged.

Reach is `ReachPoints × min(max(outlets − 1, 0), ReachCap)`, with
`ReachPoints = 1` and `ReachCap = 3`, counting distinct normalized publishers
in the station-scoped story sources. Shared RSS/Bluesky publisher names count
once; blank names do not count. Zero known publishers contributes 0. Freshness is
`4 × exp(-age / 24 hours)`, measured from immutable coverage `FirstEligibleAt`.
Breaking adds 3 points while that nonzero age is in `[0, FreshWindow)`, with
`FreshWindow = 24 hours`. The existing maximum-age eligibility cutoff remains.
All scoring values and treatment points are defined in
[`internal/domain/station_queue.go`](../internal/domain/station_queue.go).
The optional response field `older:true` labels coverage at or beyond
`FreshWindow`; fresh, future or unknown ages omit it. Clients treat an absent
field as no label. No last-visit boundary is used.
Selection, exact preparation and preparation-status candidates use the same
coverage-age projection. Preparation/status responses use the request clock;
the published show and its saved selection explanation remain immutable.

Heard coverage determines
eligibility; having a station script is not a reason to demote an unheard
story. The breaking boost likewise depends on the reporting-age anchor
and story flag, retaining the first immutable publication's breaking decision
after scripting. A later editorial flag cannot manufacture breaking status for
unchanged published coverage. Preparation never changes reporting age or heard
coverage. `prepared_coverage_ids` retains the client's requested order through clock or
score changes. Only a breaking story within `FreshWindow` outside that
order can take the next boundary; retained stories follow it. The server still
excludes completed, passed, unavailable and unauthorized coverage. Manual
stations continue to apply their owner's current running order within readiness
groups; retained automatic order does not override it. Edition ranking retains
its coverage-mode priority and mode term while sharing the new score terms.
The selected item plus upcoming items respect the station's configured queue
depth, with a minimum of the saved developer preparation depth to expose
the allowed successors. The browser retains displaced preparation IDs even when
an injection pushes them outside this displayed batch. That batch size does not limit
eligibility, incoming counts or the search for a ready recording.
`production_targets` independently lists at most `preparation_depth` of the
highest-ranked eligible stories without a complete recording. A ready playback
choice can therefore coexist with fresher production targets outside the
displayed batch. This field advertises possible work; the browser's retained
per-occurrence allowance still determines which targets it requests.
Rejected preparations stay visible and unheard after usable pending candidates.
Rejection, waiting backoff and exhausted automatic generations are excluded from
new production targets. Other expired or legacy transient failures remain
reopenable below the generation cap. Failure never adds a heard fact or a
run-local pass. A complete authorized cached recording remains ready.
The list uses safe status to distinguish **Being checked**, **Waiting** and
**Unavailable** from ordinary writing and recording. Only editorial rejection is
Unavailable. A rejected-only remainder shows its saved reason and offers a fresh
readiness check without rerunning rejected work or claiming the station is caught up.
Responses include `preparation_depth`, read from [Developer settings](developer-settings.md).
Its default is two; administrators can choose zero, one or two. Zero keeps
selection read-only while playing and requests the next story only at its boundary.
Publication arrival is distinct from reporting age: a creator treatment can
advance coverage while retaining its original reporting age. An active exact
publication remains pinned in the client even when it leaves the current pool.

No remaining items means `caught_up` only when reporting health and production
status support that conclusion. Passed-only remainder yields `passed_for_now`;
pending scripts, source failures and blocked production never masquerade as an
exhausted healthy station. The UI decides when to poll/auto-continue its active
run; the server creates no event bus or takeover protocol.

## Manual station programming

Owners can enqueue, remove and reorder exact publications on manual stations.
These operations affect subsequent finite selections without replacing the
active publication, changing news age or clearing completed/passed coverage.
An explicit entry leads ordinary items within its readiness group;
new arrivals retain their incoming count without extra ordering priority.
Authored publications do not gain a breaking flag
through programming.

Removal is a reversible selection override, separate from withdrawal. Current
playback, exact completion and authorized historical reading/audio remain
available. Removed eligible coverage stays in the run's known baseline, so
removing and re-enqueuing it cannot manufacture an incoming story. A newer
publication is assessed independently under the existing coverage rules.
Stations with no overrides preserve the default selection behavior.

The creator pipeline API defines revision checks, exact retry receipts and
complete-entry-set reordering. Programming never requests dialogue or speech.

## Exact completions and immutable coverage

`POST /v1/listeners/{listener}/completed` accepts:

```json
{
  "completion_id": "stable unique client occurrence ID",
  "station_id": "station",
  "publication_id": "exact mapped station publication",
  "segment_id": "exact immutable segment",
  "coverage": {
    "station_id": "station", "story_id": "story", "development": 1,
    "treatment_epoch": 0, "correction_epoch": 0
  }
}
```

The coverage echo is an assertion. The server derives and validates the value
from the immutable station publication/segment association, checks current
access, and accepts one occurrence per listener/completion ID. The response
`{status:"recorded",completion:...}` returns the original accepted timestamp,
canonical coverage ID and provenance. An identical retry returns the same fact;
reuse with another payload returns `409 completion_changed`. Do not generate a
new completion ID merely because delivery failed. A rejected exact assertion is
`409 completion_mismatch`. This is a client completion assertion with exact
idempotent storage, not proof of a physical listener's attention.

Creator `Publication.Coverage()` is authoritative. Forward automatic
`station_segment_coverage` associations use a visibly distinct station-local
development lineage: initial coverage starts at one; a real scoped update
advances it; recap, cast/context/style rewrites preserve key and age. The exact
segment still pins its global evidence revision, reports, source bodies and
cast. Evidence fingerprints are not meaningful-development keys. A synthetic
automatic publication ID identifies the exact station/segment pair.

Selection projects a read-time union of accepted exact completions, persisted
segment skips and audible-half coverage for the same listener and station. Skips resolve through the
immutable station/segment association and never add completion facts or rewrite
history. Another development or treatment of the same story remains unheard.
Run-local passes alone do not persist. In the API layer, one batched store query
per selection sums `listener_segment_time.listened_ms` across this listener's
sessions in the station, joined to immutable segment/coverage associations. A
coverage counts as heard if any one of its segments has
`listened_ms ≥ HeardFraction × duration_ms`, with `HeardFraction = 0.5` and
duration read from that segment's existing recording asset. Exactly half counts.
Repeated audible playback of the same portion accumulates, including across
sessions; seeks count only actual audible time, bounded by the existing session
rules. Time from different segments is not combined to cross the threshold.
Another listener, another station, standalone playback and unmapped segments
cannot supply that station's audible-time suppression. A missing recording or
unknown/nonpositive duration contributes no heard fact. Duration lookups are
read-only and never render audio. No durations are stored and no client field is
added; skip position and client duration are not substitutes. Audible-half
suppression creates no completion receipt or completed-history entry.

Hearing Station A never suppresses Station B. History retains exact publication
evidence independently of the coarser station coverage projection. New exact
facts pin server-authenticated account/test-traffic provenance at acceptance;
older records are never assigned an account retroactively.

The old `{segment_id}` completion body and array history remain compatible.
Legacy segment-only history remains unknown for finite station suppression.
Historical show timestamps describe generation and do not prove which station
association was visible at the old completion. Later or backdated associations
never relabel that history. Previously unscoped completions may therefore not
suppress upgraded station coverage until a new exact completion is accepted.
For a new explicit exact completion on a verified legacy publication, coverage
uses that immutable segment's development, never today's Story.
Existing JSON bodies, source snapshots and completion timestamps are not
rewritten. The legacy endpoint does not have the new occurrence receipt
contract. `GET /v1/listeners/{listener}/completions` exposes exact facts.

This policy adds no schema, stored format or request fields. Old and new binaries
read the same stored stories, judgments, publications, completions and skips;
rollback restores the old selection policy without a data migration. Old clients
ignore optional `older`; new clients on old servers receive no label. Unknown
request fields remain rejected, so future browser request additions still
require a prior server release that accepts them.

Deliberate library/history playback can read
`GET /v1/listeners/{listener}/stations/{station}/segments/{segment}/coverage`.
It returns `StationCoverage`: `station_id`, `segment_id`, `publication_id`,
`coverage`, `coverage_id`, `provenance`, `first_eligible_at`, `associated_at` and
`global_development`. It requires the explicit authorized station/segment
association and makes no writes or provider calls. Missing/unreliable historical
mapping remains 404/unknown. The browser never derives a publication ID or heard
coverage from mutable story data.

## Explicit preparation

A writing-policy rollout retains an authorized cached recording of the same
exact coverage until replacement audio is ready, including during Production
Stop or exhausted funding. Source/context access and heard suppression still
apply. Such candidates expose `preparation_needed: true`; ordinary Play receives
the cached recording immediately and requests replacement only through durable
preparation. With Temporal disabled, cached Play starts no replacement work.
Selection reads create no work. Ready successor warmups read the cache without
requesting a replacement, preserving the existing bounded production window. Optional
ahead-of-time preparation fills the station's readiness target through its
recent-listening policy. Durable preparation identities include the writing
policy version, including for stations without saved curation settings.

Source acquisition, grouping and classification continue while stations are
idle and never write dialogue themselves. By default the worker does not
prewrite stories. The optional **Ahead of time** developer setting fills each
station's readiness target from fresh approved stories through the shared
preparation path, with background priority and the same production controls.
Under that same default-off setting, the pass also judges new eligible stories
for stations heard within 30 days; the [judging limits and cache behavior](developer-settings.md#optional-preparation)
apply. Recording preparation counts ready stories in the top twice-target margin,
excludes exact coverage heard by all current regulars, and respects the station's
weekly ahead share and local-day pacing. Its internal production ranking remains
independent of the listener's ready fallback and lookahead depth. Saved rejections
and future retry waits are skipped. See [readiness policy](developer-settings.md#optional-preparation).
The readiness regulars-overlap uses the completion and skip union only; it does
not apply audible-half suppression, avoiding per-pass recording-duration lookups
across all regulars.
Automatic edition endpoints assemble existing eligible conversations only; the lineup preview remains read-only. Creator publications
and manual running orders retain their existing semantics.

When a story actually starts playing, the browser may request writing, review
and speech for zero, one or two ranked pending `production_targets`, as specified
by the saved `preparation_depth` (default two). Requested target identities retain
their slots for the same playback occurrence across polls, successful or failed
preparation and pause/resume. Becoming ready does not free a slot for the next
ordinary pending story. A new active playback occurrence resets the allowance.
Breaking coverage younger than `FreshWindow` can replace a target; an explicit
`selection_changed` rejection permits its replacement in the same slot. Cached
ready playback reads and byte warmup are provider-free and consume no production
slot. Displaced scripts and
recordings persist for reuse and return behind the injected story. Pause, Stop,
replacement cancel browser preparation waits;
already requested shared server work retains its bounded lifetime. Missing work
uses the existing payer, dollar admission and three-job concurrency gates.
Standalone library playback still prepares only its selected story.

Finished scripts persist privately before publication, so a failed edition or
later story review does not require paying for the same approved work again.
The exact manifest, segment and coverage still publish atomically. Private
scripts alone never become listener-readable publications or heard coverage.
Overloaded/rate-limited transports allow at most three attempts, with 10–20
then 20–40 seconds of exponential equal jitter, longer `Retry-After` honored,
and at most one minute of scheduled retry waits per request. Gemini speech
pacing adds cancelable waits before admission, within the preparation deadline.
A retry that cannot fit its wait budget or the preparation deadline is declined; it never shortens the
provider's requested delay. Admission remains per dispatched attempt.
[Production](curation/production.md) defines edition failures and retry limits.

`POST /v1/listeners/{listener}/stations/{station}/prepare` accepts
`{expected_coverage_id,selection?:SelectionRequest,ahead?:boolean}`, where `selection` has the
same fields as the read-only request. An optional `ahead:true` permits only
the bounded `production_targets` while an exact active publication is named.
Authorized already cached requests remain provider-free when their target has
become ready. Ordinary boundary preparation accepts only the selected candidate.
Depth zero rejects all ahead generation requests before starting work.
A stale client assertion after an injection returns
`409 selection_changed`; the client rereads and prepares the injected story.
This is the user-intent preparation boundary. It verifies the current selection, prepares one exact
conversation through the shared producer/cache path, associates an immutable
single-item manifest, then prepares its recording. Durable production uses a
Temporal workflow with private local operation and stage receipts. The frozen
intent, settings and provider identities survive request boundaries; duplicate
starts join that exact operation, including the interval between publication and
speech. Saved drafts and review objections support a bounded correction and
re-review branch. A retained editorial rejection is not an instruction to rerun
the original writer. Private drafts and review details never enter ordinary
listener responses or heard coverage.

Pending durable preparation returns HTTP 202:

```json
{
  "preparation": {
    "id": "exact 24-character operation ID",
    "state": "running",
    "stage": "review",
    "message": "Safe preparation status",
    "status_url": "/v1/listeners/{listener}/stations/{station}/preparations/{id}",
    "retry_after_seconds": 2
  }
}
```

After this one start request, the browser follows the returned exact status URL with
read-only `GET`s using the same actor, account generation and cancellation signal. It
validates the account/station path and operation ID, polls at the short server-advised
interval, and receives further 202 status or the ordinary HTTP 200 prepared response.
Pending status and temporary status-read connection failures do not repeat the POST or
admit another operation. Terminal rejection returns a safe named error; provider bodies
and private review objections remain private. HTTP 422 is final only for editorial
rejection or invalid dialogue after the bounded correction. Legacy transient 422 codes
do not make a story permanently unavailable. A live operation can return
`state:"waiting"`, its reason code, safe “Waiting for …” message and optional
`retry_at`. Provider/budget/Stop waits remain in the same generation. Polling retries
only the exact GET; it never repeats the admission POST. Completed authorized cache
reads and status reads make no provider request.

The listener rechecks selection every two seconds while waiting for an unready story.
Another ready candidate can take over immediately; abandoning that listener wait leaves
shared production running. HTTP request/poll intervals do not bound production. Each
generation has a configurable six-hour default deadline
(`FINALFM_TEMPORAL_PRODUCTION_DEADLINE`). Temporal durable timers honor provider
Retry-After and exponential backoff from five seconds to five minutes. Budget and Stop
waits recheck admission without dispatching until room/release is available.

When a generation ends without editorial rejection, status GET returns `409
preparation_expired`. The next explicit Play or ahead-of-time pass may reopen it as a
distinct operation/workflow ID, up to three automatic generations for that story
version. The successor reuses completed draft, correction, review, publication and audio
receipts rather than purchasing them again; uncertain attempts remain spent and
unfinished stages retain bounded attempts per generation. Generation 1 preserves the
legacy ID. No existing rows are rewritten at startup. Rejected work requires `POST
/v1/admin/production/operations/{operation}/retry`; this administrator-only action
starts a fresh editorial lineage and can exceed the automatic cap. Selection/production
ranking skips rejected operations, operations in backoff and exhausted automatic
generations while leaving their unheard coverage intact.

Each listener can stop waiting independently. Pause, Stop, account changes and
replacement cancel polling and fence late autoplay; disconnecting a browser does not
discard shared admitted work. Work retains its generation's fixed production deadline,
exact receipts and per-attempt production checks. Background recording preemption yields
to foreground listening, records a waiting reason, and retries later. It never rejects
the story. Production Stop blocks new admission while authorized cached content remains
readable. There is still no server listening-run, device-authority or preparation-slot
ledger.

A `selection_changed` response during lookahead immediately cancels that
batch's browser waits, rereads selection with the same active publication and
refills the preparation window. It does not wait for the other successor or a
display poll. This also applies while the page is hidden and display polling is
suspended. Shared requested work remains cached; current access, eligibility,
admission and cancellation still control the replacement requests. Other
preparation errors retain their existing retry or explicit recovery behavior.

It leaves shared `channel_playout` and reporting checkpoints unchanged. The
producer mutex is released before speech rendering or waiting. Completed-cache
reuse checks the current shared eligibility rules before reading the exact
publication and recording; an unchanged coverage key alone cannot authorize
reuse after the station's source context changes. Each response rechecks the
requester's current access. Browser cancellation still fences late autoplay.

An already prepared exact single-item publication is read without acquiring
the producer mutex, including a retry that still needs speech. Missing or
ineligible manifests use the normal producer path. Independent
whole-conversation recording jobs can render concurrently within saved
production limits; show assembly joins those same exact jobs. Legacy turn-cache
generation stays serialized. The complete script must pass review before its
speech begins. Provider pacing and retry waits remain applicable, and the
two-successor window does not guarantee continuous playback during provider
outages or admission refusal.

The HTTP 200 response is `{candidate,show,segment,audio?,preparation_error?}`. The exact
candidate and immutable association stay pinned if another arrival ranks ahead
after preparation begins. If recording fails after publication, HTTP 200
retains that association with `audio_ready:false` and a safe
`preparation_error:{code,message,retry_after_seconds?}`; this is not playable success. A selection
mismatch returns `409 selection_changed` before generation. Provider failures
before publication use the existing API error response. Cache hits and shared
recording joiners make no additional provider attempts; missing work rechecks
the persisted Stop/payer/usage-limit gate at actual dispatch. Existing endpoints
for explicit library/admin production remain compatible; selection reads never
invoke them.

Trusted local mode with non-generated providers can publish an attributed
preview script for disclosed device voices when recorded speech is unavailable.
The response retains `audio_ready:false` and `speech_unavailable`; it does not
claim recorded or generated dialogue. Invited or generated configurations reject
missing speech before preparing a conversation or dispatching paid text.

## Worked ordering trace

1. A listener starts with older unheard A and B. The initial full baseline
   labels neither incoming. A becomes the pinned active publication.
2. Two newly eligible unscripted coverages C and D arrive while A is playing.
   Both are incoming relative to the boundary baseline. Ranked C and D can fill
   the bounded production window while B remains the ready playback choice.
3. A style republish retains coverage and reporting age. Corroborating evidence
   may revise the global evidence snapshot without advancing station coverage.
   Neither creates another incoming/heard key.
4. A source/settings reread of unchanged scoped facts retains coverage. A true
   selected-source development advances the station lineage. The completed
   exact A publication remains historical evidence.
5. A finishes and its stable completion ID is retried after a network failure.
   Local pending-completion exclusion and then the durable fact suppress A only
   on this station. If C is still pending, B starts and C/D remain counted as
   incoming and unheard. Once C is recorded, its score can take the next boundary;
   arrival alone cannot interrupt retained prepared pins. If no eligible recording
   is ready, preparation waits without declaring the station caught up. A run-local
   pass of D can return in a new run; a persisted station skip suppresses its exact
   coverage without creating a completion.

## References

- [Creator publication](creator-publication.md)
- [Invited access](invited-access.md)
- [Production controls](production-controls.md)
