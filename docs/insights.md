# Insights metric catalog

The metric catalog defines administrator measurements over records Rill already retains. These routes are read-only except for explicit annotation creation. They do not acquire sources, generate dialogue, render speech or change listening history. The existing `GET /v1/admin/insights` contract is unchanged.

## Definitions and counting

`internal/insights` owns the metric definitions, series policies and pure aggregation rules. Each definition exposes `id`, `name`, `definition`, `unit`, `counts`, `breakdowns`, `day_basis`, `records`, `cohorted`, `series`, `series_reason` and `small_sample_below` (the shared `SmallSampleBelow` policy). The internal `Source` and `Measure` fields select a reusable SQL calculation independently of the metric ID; unsupported combinations fail validation. A new definition using an existing source and calculation needs no endpoint or table.

SQLite computes counts, sums, distinct selection, nearest-rank percentiles and daily groups over bounded authorized relations. Compatible real/UTC listening cards share a slim authorized relation; judged/accepted cards share latest-pair selection, and timing cards reuse one bounded relation for window and day ranks. Canonical and legacy report branches aggregate before their union, retaining exact clocks and current ownership filters. Aggregate reads construct neither records nor listener labels. Immutable daily totals and comparisons use saved rollups; current-state and nonadditive measurements remain live. Record queries apply visibility, distinct selection, keyset predicates and `LIMIT limit+1` in SQL. Expensive report/listening/usage record projections follow bounded selection.

| Metric ID | Counting clock and rule | Breakdowns | Series | Reason |
| --- | --- | --- | --- | --- |
| `reports_imported` | Distinct report IDs, by `retrieved_at` of their first `report_versions` version. | source, topic | rollup | First-version retrieval fixes each report to one import day. |
| `reports_matched` | Imported-report cohort currently linked through `story_reports`, divided by imported reports. | source, topic | live | A later story association changes the imported report cohort. |
| `stories_new` | Story `first_seen`. | topic | live | Material frame developments can replace a story first_seen timestamp. |
| `stories_judged` | Distinct station/story pairs with succeeded judgments by judgment JSON `at`; latest succeeded judgment in the window determines classification. | station, kind, model | live | Distinct station and story pairs can recur across days. |
| `stories_accepted` | Judged pairs with `fit` and weight other than `skip`, divided by judged pairs. Brief treatments and editorial overrides may still change selection. | station, kind | live | The latest judgment of a distinct station and story pair determines acceptance. |
| `scripts_started` | Dialogue workflow operations by `created_at`, once per logical operation. | station, outcome | live | Operation outcomes can change after their creation day. |
| `scripts_passed` | Started operations that published a segment, divided by terminal started operations. | station | live | A later preparation can publish a previously created dialogue. |
| `segments_published` | Distinct automatic station-coverage and creator publications, by association/publication time. | station, format, source | rollup | Each immutable publication has one association time. |
| `time_to_publish` | Publication time minus earliest report retrieval among the segment's pinned `report_ids`. | station, source | live | Percentiles require the window distribution rather than daily sums. |
| `recorded_publications` | Publications in the window with a retained station workflow receipt naming their segment and audio key; absent receipts remain unknown. | station, format, source | live | Recording receipts can arrive after publication; legacy files are outside this query. |
| `publication_played` | Window publications with an exact play that reached audio, divided by all window publications. | station, format, source | live | The cohort follows later play receipts. |
| `publication_completed` | Window publications with an exact completion, divided by all window publications. | station, format, source | live | The cohort follows later completion receipts. |
| `publication_unheard` | Confirmed recorded window publications with no retained positive activity/completion in the selected cohort, divided by confirmed recordings. | station, format, source | live | Later listening changes the measured share. |
| `time_to_first_play` | Earliest pinned-report retrieval to server start receipt of the first exact play that reached audio, for publications associated in the window. | station, source | live | A later exact play can supply the second clock. |
| `listeners` | Distinct attributed accounts with positive UTC-day activity. | none | live | Distinct accounts cannot be summed across days. |
| `listening_minutes` | Positive `listener_activity.listened_ms` divided by 60000. | station, format | rollup | Accepted audible milliseconds are additive UTC-day observations. |
| `listened_segments` | Distinct listener/session/segment combinations with positive UTC-day activity. | station, format | live | A listener session and segment can have activity on multiple days. |
| `completions` | Exact `listener_completion_facts` rows by `completed_at`. | station, format | rollup | Each accepted exact completion has one server completion time. |
| `skip_rate` | Skips by `skipped_at`, divided by listened listener/session/segment combinations. A session records a segment's skip once. | station | live | Its listened-segment denominator is distinct across days. |
| `first_audio_wait` | Play `first_audio_ms`, by `started_at`; legacy `start` waits are a fallback only when no measured play exists for the same listener/session/segment. | station | live | Percentiles require the window distribution rather than daily sums. |
| `plays` | Playback occurrences by server first receipt, `started_at`. | station, format, player_style, client, control, end_reason, guest | rollup | Each occurrence retains one immutable start clock. |
| `play_completion` | Plays ended `completed` divided by all ended plays, by server `ended_at`. | station, format, client, end_reason, guest | rollup | The first end receipt fixes both ratio contributions to one end day. |
| `play_skip_rate` | Plays ended `skipped` divided by all ended plays, by server `ended_at`. | station, format, client, end_reason, guest | rollup | The first end receipt fixes both ratio contributions to one end day. |
| `play_lighter_visuals` | Occurrences with effective lighter visuals divided by all occurrences first received in the window. | station, player_style | rollup | Visuals are pinned on the first receipt. |
| `session_length` | Accepted audible milliseconds of sessions started in the window; includes unfinished sessions. | station, length_band | live | An active session can accumulate audible time. |
| `listening_coverage` | Breakdown only: ended plays covering each five-percent band divided by ended plays, by `ended_at`. | band (0–19) | live | Later end retries can add coverage bits. |
| `listening_by_local_time` | UTC-hour audible milliseconds divided by 60000, converted using each listener's latest prior play timezone. | local_band, local_hour | live | Retained play timezone attribution and policy fallback remain live. |
| `client_errors` | Structured accepted browser errors by server `at`. | kind, fingerprint, client, build | rollup | Accepted errors retain one immutable receipt clock. |
| `operations_failed` | Dialogue and station-preparation operations closed as failed, expired or interrupted, by their closing update time; checker rejection excluded. | station, kind, code | rollup | A terminal failed operation has one immutable close time. |
| `operations_rejected` | Closed checker rejections, including canonical legacy rejection codes. | station, code | rollup | A terminal rejected operation has one immutable close time. |
| `provider_attempts` | Usage events by event time and recorded JSON outcome; attempts, rather than logical operations. | provider, stage, outcome, model | rollup | Each recorded transport attempt has one immutable event time. |
| `source_fetch_errors` | Finished fetches with status `error`, divided by finished fetches, by fetch start time. | source | live | Fetch completion has no age fence and can change the started-day cohort. |
| `capture_rate` | Acquired captures divided by recorded attempts, by `checked_at_unix`. | source, code | rollup | Capture and acquired counts add by the recorded check time. |
| `spend_usd` | Known charged USD, preferring provider-reported cost then estimated cost, by usage event time. | stage, model, provider, station | live | A supported late settlement can change spend on an older attempt day. |
| `cost_per_listened_hour` | Known charged USD divided by measured audible hours in the same window and station filter, always using the real listening cohort. | station | live | Late settlement can change the spend numerator after its attempt day. |
| `cost_per_prepared_story` | Known charged USD divided by confirmed recorded publications associated in the same window; a period efficiency ratio, not allocated story cost. | station | live | Settlements and recording receipts can change either side. |
| `reports_filed` | Legacy `feedback_reports` rows by creation time; kind means feedback category, status is current open/resolved triage status. Excludes `listener_reports`. | station, kind, status | rollup | Each report has one immutable filing time; triage breakdowns remain live. |
| `listener_reports_filed` | New `listener_reports` rows by creation time, including rating-created problems; excludes `feedback_reports`. | kind, category, status, station | rollup | Each report has one immutable filing time; triage breakdowns remain live. |
| `ratings` | Current `segment_ratings` up/down rows by `updated_at`; excludes removed (`none`) votes. | rating, reason, station, format, station_reason, format_reason | live | A changed or removed vote changes its current updated-at cohort. |
| `rating_helpful` | Current up votes divided by current up/down votes, using the same clock and cohort as `ratings`. | rating, reason, station, format, station_reason, format_reason | live | Changed votes change both sides. |
| `rating_participation` | Distinct signed-in listener/publication pairs played while the ratings switch was on, with a current up/down vote, divided by all such pairs. Uses play `started_at`. | station, format | live | Repeat plays deduplicate within the window; later rating changes participation. |

Report source/topic associations and story links are read at query time. These are imported-report cohorts, not historical station consumption. Reports, shared new stories, source fetches and capture attempts have no trustworthy historical station attribution. A station filter therefore returns `value: null` and `reason: "not_station_attributable"` for those metrics, with no drill-down records, rather than inferring consumption from mutable station settings. `status` is an additional allowed breakdown specifically for `reports_filed`.

An absent segment format is `unknown`. Canonical workflow outcomes use `internal/domain/workflows.go`; nonterminal script outcomes are `pending`. Editorial rejection is a separate outcome and never a failed operation. Records justify ratios on both sides, so a ratio's drill-down includes its denominator records as well as its successful numerator records.

Ratios always retain `numerator` and `denominator`. A zero denominator produces `value: null` with a reason; `cost_per_listened_hour` uses `no_listening`. Unknown-cost attempts are returned in `unknown`, never imputed as zero-cost attempts. A spend value is the known amount and may therefore be incomplete when `unknown` is positive. When every attempt has unknown cost, spend and cost per listened hour return `value: null` with `reason: "unknown_cost"`; their numerator still shows the known subtotal. No listening takes precedence over unknown cost.

Latency metrics return nearest-rank `median`, `p90` and `count`. `value` equals the median. Below `SmallSampleBelow`, percentile fields are omitted and `value` is null with `reason: "small_sample"`; individual timings remain available in records. Missing report timing contributes to `unknown`, not a fabricated latency.

## Dashboard measurements

Throughput counts events timestamped in the selected window. The imported-report cohort (`reports_imported`/`reports_matched`) follows those reports' current story association. The publication cohort (`segments_published`/`publication_played`/`publication_completed`) follows publications associated in the window to their retained later activity, including after the window closes. These are separate cohorts: their units and historical lineage do not establish a uniform report-to-completion conversion funnel. Judgment acceptance and terminal-script publication remain separate ratios with their own denominators. Recording readiness and checker-pass timestamps are not inferred from publication timing.

`recorded_publications` requires either a retained `station_preparation` workflow receipt with matching station, story, segment and a nonempty exact audio key, or a completed finite-preparation `work_claims` receipt at or after publication with exact show/segment membership, matching station, nonempty `station_asset` and no job or recording error. The finite receipt scan uses the plain `(state,completed_at)` index from the selected window's lower bound forward and checks each exact publication clock, so a comparison cannot change the current denominator. Cache-only or earlier finite preparations may therefore remain unknown. Non-JSON production-lock outcomes and asset-only speech claims do not establish a station recording. These are historical saved-recording receipts; later operation cancellation does not erase that proof, and no current-cache availability is claimed. A missing receipt remains unknown rather than proof that no file exists. `publication_played` requires an exact station/publication/segment play with first audio or positive audible time, starting at or after publication; `publication_completed` requires an exact completion at or after publication. `time_to_first_play` retains both `retrieved_at` and `first_play_at` in records; absent or contradictory clocks remain unknown. The server start receipt is a clock proxy, not an exact first audible timestamp.

`publication_unheard` is labeled **No measured listening**. Positive exact play or completion evidence and positive same-station segment heartbeat history exclude a publication from its numerator. It is not proof that a recording has never been heard: plays have retention, older telemetry may be absent, and heartbeat history identifies the same segment rather than a distinct publication. Missing recording proof contributes to `unknown`. No dollar amount is allocated to this count. `cost_per_prepared_story` uses known total period spend and confirmed recorded publications; legacy cache-only preparations do not enter its denominator, and unknown attempt costs stay separate.

Publication source breakdowns follow the segment's frozen `report_ids`, then current authorized connector/report associations. Repeated report IDs or two reports from one source contribute only once per publication/source pair. A publication can contribute to several sources, so source rows are not additive. Evidence without an authorized connector association uses key `unknown` and label `Unknown source`; source names and IDs from other owners are never exposed.

`session_length` uses the heartbeat session's accepted audible milliseconds, not wall time or the sum of play observations. Session records expose `listened_ms` and `terminal` (`false` means still active) with anonymous listener labels. The start window selects entire sessions; subsequent listening can change their duration. Standalone sessions whose segment history includes inaccessible content are excluded. `length_band` keys are `under_2`, `2_to_5`, `5_to_15`, `15_to_30`, `30_plus`; boundaries use audible minutes and lower bounds are inclusive. Guest play telemetry has no heartbeat duration. `play_skip_rate` is the occurrence measure used beside play completion; the older `skip_rate` retains its session/segment denominator.

The `station_reason` and `format_reason` rating breakdown keys are JSON arrays encoded as strings: `[station_id,reason]` and `[format,reason]`. Their labels join the human station/format label and reason with ` · `. Generic record filtering accepts the returned key unchanged. These aggregates cover the full bounded vote set; the page does not estimate reasons from a truncated record page.

## Cohorts and privacy

Raw signed-in `listener_id` values remain internal join keys in `listener_plays` and `listener_activity_hours`, consistent with existing listening tables; the privacy rule requires labels rather than identities in responses and exposed records.

`cohort=real` is the default and excludes guest occurrences; `cohort=all` includes every retained attribution cohort for listening metrics, including guests; `cohort=guests` selects only anonymous guest play occurrences. Guest plays have cohort value `guests`, independently of unknown account attribution. Older heartbeat, completion, skip and wait facts have no guest provenance, so their guest cohort is empty. Noncohorted metrics such as client errors ignore this filter. The same exported `analytics.Cohort` classification used by audience analytics excludes synthetic QA, owner-self listening and unknown account attribution from `real`. Cost per listened hour always uses real listening, including when another metric in the request uses `cohort=all`; its `cohorted` catalog flag is false because the filter does not change it. Cost remains the actual station/window spend.

`analytics.CohortSQL(account, test, listener, owner)` in `internal/analytics/analytics.go` defines the portable SQL expression beside `Cohort`. Its arguments are trusted column expressions; values must be bound separately. Application connections use plain `sqlite3`. Saved operator queries can reuse the following expression in a separate SQLite connection, substituting their pinned account/test columns, listener ID and station owner ID:

```sql
CASE
  WHEN COALESCE(account_id,'')<>'' AND test_traffic THEN 'synthetic_qa'
  WHEN owner_id NOT IN ('','system') AND listener_id=owner_id THEN 'owner_self'
  WHEN COALESCE(account_id,'')='' THEN 'unknown'
  ELSE 'real'
END
```

Classification follows this order: authenticated synthetic QA, owner-self, unknown account, real. The parity test executes the SQL expression through plain SQLite against `analytics.Cohort` for all 24 combinations of empty/nonempty account, test flag 0/1, listener equal/unequal to owner, and owner empty/`system`/another value.

Every station-bearing fact is checked against `Channel.HiddenFrom(actor)` before aggregation, breakdown and record delivery. Administrator authority does not grant access to another owner's private station. Global acquisition facts retain source and story scope checks. A hidden station filter returns 404.

Records contain only an explicit safe projection: linking IDs for stories, segments, publications, operations, fetches, reports, sources and stations; title and publisher where permitted; classifications, clocks and measurements that explain inclusion. They never contain workflow inputs/outputs, scripts, report bodies, listener IDs, account IDs, emails or handles. Listeners with pinned account provenance or an account-bound rating display `listener_label: "Listener N"`, ordered by their earliest authenticated session, non-guest play start or rating creation, with listener ID as the internal tie-breaker. A play does not require a heartbeat session. Completion-only identities and starts without pinned account provenance never enter that ordinal sequence; missing provenance displays `Listener (unknown)`. Guests use a separate `Guest N` sequence ordered by first retained play, then the internal hashed identity. Guest ordinals can change after raw-play retention removes earlier identities. Record IDs use public resource IDs or opaque table-row identifiers; records and cursors contain no listener identity.

## Ratings and listener reports

`ratings` reads current votes rather than vote-revision events. Moving a vote changes its `updated_at`; removing it retains its row and history with `rating: "none"` and removes it from this metric. The `reason` breakdown counts one contribution per selected reason, so its total may exceed the scalar rating count. A vote without reasons contributes to the scalar but has no reason row. Records contain anonymous listener labels, rating/reason codes, server-derived segment format and exact station/publication/segment links; notes are excluded. Since rating rows have no receipt-time account/test snapshot, their real/all cohorts use the current durable account association and test flag. Participation uses the existing play's pinned account/test provenance instead.

`rating_participation` reconstructs enabled intervals entirely in SQL from successful `developer_settings_revisions`. An explicit boolean `segment_ratings` value starts at the revision's `updated_at` and ends at the next explicit boolean revision. Missing values carry the previous value, initially false, preserving the setting when an overlapping old binary saves settings without the field. An on boundary is included and an off boundary excluded. The denominator contains only signed-in, account-attributed plays with an exact publication and a start in the query window and an enabled interval. Guests and unknown account attribution are excluded. Repeat plays of the same listener/publication count once for a window, and independently once per day in its daily series. The numerator joins those pairs to a current up/down rating, even when that vote was saved later; unplayed or switch-off-only votes cannot inflate participation. Removed ratings are not in the numerator. Daily distinct denominators are not additive across days.

`listener_reports_filed` counts the new problem/idea table; `reports_filed` continues to count only legacy segment-specific feedback. Nullable idea category is the `unknown` breakdown key; no attached station is the empty key with label `Standalone`. Status breakdowns reflect current triage. Insights records never expose the free-form description, rating note, submitter hash or account identity. The administrator report detail endpoint separately exposes the listener's own unredacted description as private report content. All three new metrics apply station visibility before aggregation, breakdown and records, including reports or ratings linked to another owner's hidden station. The ratings feature does not change story ranking.

## Time windows and daily series

Windows are RFC 3339 instants and use the half-open range `[from, to)`: a row exactly at `from` is included and a row exactly at `to` is excluded. The maximum window is `InsightWindowMaxDays` elapsed days. `compare=previous` uses the equal-duration window immediately before `from`.

Pipeline, production reliability, feedback and spend use `day_basis: "station_timezone"`; this means the production weekly-policy timezone, not a separate per-station timezone. Its effective zone follows `usage.WeeklyLimits`. Listening metrics, including cost per listened hour, and client errors use `day_basis: "utc"` and `time_zone: "UTC"`.

Existing audible activity retains a UTC date, not an exact audible timestamp. Queries treat its recorded UTC midnight as the bucket time; partial-day listening windows include a bucket only when that timestamp is in the window. These older day buckets cannot reconstruct time of day, playback starts, player styles, guest listening or drop-off. New accepted heartbeats additionally retain UTC hours, preserving the existing day allocation in the same transaction; older activity is not backfilled. Guest plays measure occurrence starts, ends and coverage; they do not manufacture heartbeat minutes. Completion, skip and wait facts retain their own precise server timestamps.

`series` contains one point per intersecting calendar day. `Series="rollup"` is reserved for daily contributions that remain fixed after their event day and recomputation window. Completed full days, window totals and previous-window comparisons use saved visibility partitions. Today, partial boundary days and absent or incompatible rollups use bounded SQL aggregates.

`Series="live"` always computes its daily series with SQL `GROUP BY`. Distinct accounts, station/story judgments and listener/session/segment tuples retain window-wide distinctness. Percentiles use SQL window ranks. Mutable additive contributions can compute current and previous totals from one live daily grouping, including separately clipped comparison boundaries.

Late usage settlement is supported without an age fence, so spend and cost efficiency remain live. Material frame approvals can replace `first_seen`, so new stories remain live. Fetch completion has no age fence, so the fetch-start cohort remains live. These assignments preserve the existing event clocks and write contracts. No historical invalidation or maintenance cache is required.

## Playback and local-time records

Play records contain the safe play/publication/segment/station links, context, first-audio wait, first end receipt, audible maximum and merged `covered_mask`. Their `timeline` is a 20-element Boolean array in band order; bit 0 represents 0–5%, bit 19 represents 95–100%. A timeline describes cumulative observed coverage rather than continuous progress or independently verified completion. Backward seeks can leave covered bands beyond the final playback position; end receipts retain those bands for every end reason. The `guest` breakdown uses keys `0` (signed-in/local) and `1` (guest); omitted style and unended reason have key `unknown`. Segment format comes from stored segment JSON.

`listening_coverage` advertises `breakdown_only: true`. Its scalar and optional comparison return null with `reason: "breakdown_only"` and an empty series. The `band` breakdown returns all 20 denominators for a nonempty ended-play cohort, including zero numerators. Drill-down includes each ended play in that band's denominator.

Hour windows use each UTC-hour start in the same exact half-open bounds as other facts. Timezone attribution selects the most recent play at or before that hour, with play ID breaking equal start-time ties; a later play in the same hour cannot relabel the hour. Missing play timezone falls back to the production weekly-policy timezone effective at the query end, with `timezone_inferred: true` in records. Go's IANA timezone offsets become small query-only SQL interval relations, including daylight-saving boundaries; SQLite performs all event conversion and aggregation without an application-defined function. `local_hour` has keys 0–23; `local_band` is night [0,6), morning [6,12), afternoon [12,18) or evening [18,24). Half-hour-offset locations classify the UTC bucket by its converted hour start. Series days remain UTC, and no finer audible-time precision is inferred from an hour bucket.

`first_audio_wait` uses every measured play occurrence, including a zero-millisecond measurement, by its immutable start clock. A legacy start wait contributes only when **no** measured play exists for that listener/session/segment, across all retained times. A play without `first_audio_ms` leaves that legacy fallback intact. A replay is another play sample; it is not collapsed to the session's one legacy wait. This tuple-level fallback avoids double counting during the server-first rollout without requiring new fields on heartbeats.

Client errors are structured only. Requests containing `message` fail strict decoding with 400; the new, unreleased `client_errors` table and diagnostic records have `name` and no `message` field. Records expose the constructor `name`, machine `code`, bundled `frame`, build/route/client metadata and play/station links, with opaque row IDs; they omit `listener_key`.

`name` must match `^[A-Z][A-Za-z0-9]{0,39}$`, otherwise it is stored as `Other`. For `media_error`, only code strings `"1"`–`"4"` survive; other kinds require `^[a-z][a-z0-9_]{0,39}$`. Invalid codes are stored empty. A frame retains only `<bundled asset basename>:<line>:<col>` up to 120 characters, with a basename matching Vite's `[A-Za-z0-9_.-]+-[A-Za-z0-9_-]{8}\.js` and decimal line/column numbers. Invalid frames are stored empty; origins, extensions, paths and query strings are never stripped into an accepted basename. Build labels retain only the bounded release-identifier form `^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`, otherwise `unknown`. Routes use the exact router-template allowlist, maintained by a parity test; other bounded routes become `other`. There is no free-text redaction pipeline.

The fingerprint is the first 16 lowercase hex characters of `sha256(kind + "|" + name + "|" + code + "|" + frame-without-column)` after applying the structured fallbacks. Bundle hash and exact line distinguish groups; column, build, route and identity fields do not. Debugging uses `build` plus frame, through the release's source maps where available. Accepted/dropped response counts report rate limiting; dropped errors do not enter this metric.

## Browser recording

The frontend records play starts and ends independently of existing listening heartbeats and exact completions. Starts pin one random occurrence ID, the current session, station/segment/publication, timezone, coarse device class, action origin and effective player style. Resume and deliberate replay start another occurrence. Completed, skipped, paused, stopped, station-changed, error and unknown endings reflect the player's existing events. Manual story replacements without a station change use unknown. Page departure sends an unknown ending with keepalive. Lock-screen and CarPlay Media Session actions share the `lock_screen` origin; CarPlay is not detected separately.

Coverage marks only the current five-percent band on audible media updates. Seeking leaves skipped bands unset. Device speech has no measured media duration: its duration is unknown (`0`), and its coverage mask stays `0` rather than using the display estimate. If an end position exceeds a positive duration by more than the server's tolerance, the client reports unknown duration. Elapsed wall-clock time is settled at changes in story audibility, excluding transitions, ads and buffering; it remains best-effort telemetry, separate from the heartbeat accounting contract. Guest occurrences use a persistent random device code, or a page-local code when browser storage is unavailable. No guest completion or heartbeat is inferred.

The client error collector batches JavaScript failures, unhandled rejections, media codes 1–4, blocked autoplay, exhausted recording retries and first-audio failures. It constructs only the structured fields in the [API contract](api.md#playback-occurrences-and-client-errors), deduplicates normalized fingerprint inputs without their column, and discards messages, full URLs and stack text before buffering. Routes are matched templates; public routes outside the account allowlist use `other`. The build is the bundled module's asset hash, with `development` in an unbundled development run.

| Browser limit | Value | Reason |
| --- | --- | --- |
| `TelemetryQueueMax` | 50 items | Bound buffered errors and queued/in-flight sends together. |
| `TelemetryRetryDelayMs` | 10,000 ms | Permit one delayed transient retry without a loop. |
| `TelemetryMaxRetries` | 1 | Cap every failed send's retry budget. |
| `TelemetryTimeoutMs` | 15,000 ms | Release stalled sends and their memory budget. |
| `TelemetryConcurrency` | 2 | Allow an end while its start is still pending. |
| `TelemetryPhoneBreakpoint` | 768 CSS pixels | Coarse device classification without browser strings. |
| `PlayClockMaxMs` | 21,600,000 ms | Match the server's six-hour clock bound. |
| `PlayPositionToleranceMS` | 2,000 ms | Match the server's media-clock rounding tolerance. |
| `PlayCoverageBands` | 20 | One bit for each observed five-percent band. |
| `ClientErrorsPerRequest` | 20 | Match the server batch bound. |
| `ClientErrorFlushIntervalMs` | 10,000 ms | Batch routine delivery. |
| `ClientErrorDedupWindowMs` | 60,000 ms | Suppress repeated failures within the page session. |
| `ClientErrorDedupMax` | 200 fingerprints | Bound diagnostic grouping memory. |
| `ClientErrorStackMaxChars` | 8,192 characters | Bound local stack inspection. |
| `ClientErrorNameMax`, `ClientErrorCodeMax`, `ClientErrorFrameMax` | 40, 40, 120 characters | Match the structured server field bounds. |
| `ClientErrorAssetHashLength` | 8 characters | Match Vite asset and server frame identities. |

The transport uses deferred, independent fetches and silently discards permanent failures. `401` and `404` disable only the affected endpoint for that page session; they never trigger sign-out. Network failures, `429` and server errors receive at most one delayed retry. These sends cannot gate media calls, change existing listening payloads or generate content. Media changes require physical iPhone Safari, home-screen, lock-screen and CarPlay checks before merge; synthetic browser fixtures establish request behavior only.

## Daily rollups

Startup creates `insight_rollups` with `IF NOT EXISTS`:

```sql
CREATE TABLE IF NOT EXISTS insight_rollups(
  day TEXT, metric_id TEXT, breakdown TEXT, key TEXT, cohort TEXT,
  numerator REAL, denominator REAL, unknown REAL, computed_at TEXT,
  PRIMARY KEY(day,metric_id,breakdown,key,cohort)
);
```

The total uses `breakdown=''` and `key=''`. The store also saves internal partition/count/timezone rows in the same table so that saved aggregates retain current visibility and sample counts. Breakdown queries remain live because triage status, source/topic associations and classifications can change later. These internal row names are not catalog breakdowns and are never accepted by the public API. Rollups contain no listener identities.

The leader-owned loop runs immediately and every `InsightRollupInterval`. It backfills completed days from the earliest retained record within `InsightRollupBackfillDays`, fills missing completed days and recomputes the most recent `InsightRollupRecomputeDays` completed days. Replacement is atomic per day. Shutdown cancels and joins this work with the other leader-owned loops. Rollups are retained indefinitely. The same leader-owned pass prunes only the three new telemetry tables, at most `InsightPruneBatchSize` rows per table per pass: plays and UTC hours older than 396 elapsed days, client errors older than 90 elapsed days. Exact-cutoff rows remain. Existing sessions, day activity, completion history and wait tables are not pruned or rewritten.

The first-version report clock is read directly through the portable index `insight_report_retrieved ON report_versions(json_extract(data,'$.retrieved_at'))`. SQL bounds candidate versions, selects the minimum version number per report, normalizes offsets and fractional precision, and applies the exact half-open window. Nanoseconds are preserved; fetch-start clocks never substitute for retrieval clocks. No process-local report-clock cache or append watermark exists.

| Named limit | Value | Reason |
| --- | --- | --- |
| `InsightRollupInterval` | 15 minutes | Refresh trends without competing with interactive work. |
| `InsightRollupRecomputeDays` | 2 | Include recent late-arriving records on every pass. |
| `InsightRollupBackfillDays` | 400 | Bound initial history to a little over one year. |
| `SmallSampleBelow` | 20 | Avoid suggesting stable percentiles from a handful of observations. |
| `InsightRecordsPageMax` | 100 | Bound each drill-down response. |
| `InsightWindowMaxDays` | 400 | Bound interactive and comparison-window work. |
| `InsightQueryConcurrency` | 4 | Match the store pool while bounding dashboard SQL work. |
| `InsightClockIndexMargin` | 24 hours + 1 second | Admit legacy offset dates and variable fractional edges before exact filtering. |
| `InsightAnnotationLabelMax` | 120 characters | Keep chart labels concise. |
| `InsightAnnotationRefMax` | 200 characters | Bound release and external references. |
| `InsightCursorBytesMax` | 2048 bytes | Bound decoded keyset cursor parsing to a small envelope. |

All are defined in `internal/insights/limits.go`. Telemetry uses the following additional named limits in the same file:

| Named limit | Value | Reason |
| --- | --- | --- |
| `PlayIDMax`, `PlaySessionIDMax`, `PlayTimezoneMax` | 64, 80, 64 | Bound occurrence/device keys, heartbeat-compatible sessions and IANA names. |
| `PlayClockMaxMS` | 21,600,000 (6 hours) | Bound media positions, durations, audible time and first-audio waits. |
| `PlayPositionToleranceMS` | 2,000 | Allow small media-clock rounding differences beyond a known duration. |
| `PlayCoverageBands`, `PlayCoveredMaskMax` | 20, 1,048,575 | One bit per five-percent band. |
| `PublicTelemetryPerPeerPerMinute` | 60 | Bound combined anonymous play receipts and error items before device admission. |
| `TelemetryLimitKeysMax` | 4,096 | Bound telemetry keys independently of sign-in admission. |
| `PublicPlaysPerMinute` | 30 | Bound anonymous play receipts per device. |
| `ClientErrorsPerRequest`, `ClientErrorsPerMinute` | 20, 30 | Bound batches and per-identity diagnostic traffic. |
| `ClientErrorBuildMax`, `ClientErrorNameMax`, `ClientErrorCodeMax` | 40, 40, 40 | Bound release identifiers, error constructor names and machine codes. |
| `ClientErrorFrameMax`, `ClientErrorRouteMax` | 120, 80 | Bound retained bundle frames and incoming route templates. |
| `ClientErrorAssetHashLength` | 8 | Match the current Vite JS bundle hash length. |
| `ClientErrorFingerprintHexLength` | 16 | Keep stable structured error groups compact. |
| `PlaysRetentionDays`, `ClientErrorsRetentionDays` | 396, 90 | Retain thirteen months of plays/hours and ninety days of errors. |
| `InsightPruneBatchSize` | 1,000 | Bound each table's deletion work per leader pass. |

`auth.RequestLimitKeysMax` (4,096) separately bounds account-attempt admission. The same limiter implementation serves independent account and telemetry key pools. Full telemetry capacity refuses new keys while existing keys retain their quotas; errors are dropped and plays return 429. Telemetry counters expire after a minute and reset on process restart.

## Local index build measurements

A local synthetic copy sized to the supplied production row counts measured additive index construction at 20.228 ms total. It used 6,296 report versions, 3,123 usage events, 2,715 capture attempts, 2,509 articles, 207 operations, 128 coverage rows, 121 activity rows, 82 completions and 60 sessions. Feedback, skip and wait tables were empty. The measurements used local Python SQLite and synthetic retained JSON; no production data or host was accessed. They describe this fixture, not a bound on deployment lock duration.

| Index | Build time (ms) |
| --- | ---: |
| `insight_activity_day` | 1.806 |
| `insight_article_scope` | 1.527 |
| `insight_capture_time` | 1.45 |
| `insight_completion_time` | 0.625 |
| `insight_coverage_time` | 0.721 |
| `insight_feedback_time` | 0.458 |
| `insight_operation_created` | 0.521 |
| `insight_report_retrieved` | 5.537 |
| `insight_session_started` | 4.303 |
| `insight_skip_time` | 0.669 |
| `insight_usage_station_time` | 2.016 |
| `insight_wait_time` | 0.595 |

All indexes remain additive startup statements. The retrieval index uses stored-JSON extraction, which the portability guard permits; date arithmetic and application-defined functions remain absent from persisted schema. The plain `articles(id,acquisition_scope)` covering index authorizes reports without loading article JSON pages.

The extended 10× year fixture contains 400,000 reports, 20,000 segments, 200,000 day-activity rows, 300,000 usage events, 300,000 plays, 200,000 hourly rows and 30,000 client errors. Its asserted measurements were 74.594 ms for one rollup day, 436.990 ms for a 28-day request covering all 28 metrics with comparison, and at most 158.426 ms for each metric's 56-day `limit=1` page. The limits remain 2 seconds, 500 ms and 200 ms respectively. Exact percentile SQL groups repeated equal samples into weighted ranks, avoiding a separate rank per duplicate without approximating the distribution. The volume test is excluded under race instrumentation and skips in short mode.

## HTTP contract

All new routes require an administrator or the protected operator socket and return `Cache-Control: private, no-store`, including validation errors. GET requests reject unknown, duplicate and malformed query parameters. Unknown metric IDs, unsupported breakdowns, invalid ranges, cohort values (`real`, `all`, `guests`), comparisons, cursors and page sizes return 400. The existing aggregate Insights route remains unchanged. The administrator dashboard discovers catalog IDs and dimensions before querying, so a rollback to a server without a new metric leaves it unavailable without sending unsupported parameters.

| Method | Route | Response |
| --- | --- | --- |
| GET | `/v1/admin/insights/catalog` | Array of public metric definitions. |
| GET | `/v1/admin/insights/metrics?ids=a,b&from=...&to=...&compare=previous&station=...&cohort=real` | Array of metric results; omitted `ids` selects the complete catalog. `compare` defaults to `previous`, or accepts `none`. |
| GET | `/v1/admin/insights/metrics/{id}/breakdown?by=station&from=...&to=...&station=...&cohort=real` | Array of `{key,label,numerator,denominator,unknown,count}`, ordered by count descending and key for ties. |
| GET | `/v1/admin/insights/metrics/{id}/records?from=...&to=...&station=...&cohort=real&by=...&key=...&cursor=...&limit=100` | `{kind,records,next_cursor?}`. `by` and `key` are optional together; an explicitly empty key selects an unassigned/standalone station when returned by its breakdown. Use the returned cursor for the next keyset page. |
| POST | `/v1/admin/insights/annotations` | Saved annotation projection. |
| GET | `/v1/admin/insights/annotations?from=...&to=...` | `{annotations:[...]}`, merging saved and live markers. |

Metric results contain `id`, `value`, `numerator`, `denominator`, `unknown`, `count`, `small_sample`, optional `previous`, `series`, `day_basis` and `time_zone`. Each series point adds `day` to the same measurement fields. `small_sample` compares the denominator for ratios, or count otherwise, with `SmallSampleBelow`. A null value has a `reason` when there is no valid measurement.

Annotations accept strictly decoded JSON `{kind,label,ref?,at?}`. `kind` is `deploy` or `note`; labels must be nonempty and at most 120 Unicode characters, and references at most 200. Omitted `at` uses server time. Deploy annotations are idempotent by nonempty `ref`, so retrying a release cannot duplicate its marker. Notes do not deduplicate by reference.

Startup creates `insight_annotations(id TEXT PRIMARY KEY, at TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('deploy','note')), label TEXT NOT NULL, ref TEXT, created_by TEXT NOT NULL)` and a plain index on `at`. The response omits `created_by`.

Annotation reads merge saved rows with live producer-brief revisions (`brief`, label `<station> brief revised`), model settings revisions (`models`), developer settings revisions (`developer`) and source/connection saves from pipeline events (`sources`). Revision rows remain in their original tables. Hidden stations and inaccessible source settings are excluded.

After successful promotion, `deployment/deploy.py` posts `{"kind":"deploy","label":"Release <short sha>","ref":"<release archive name>"}` through the operator socket. Failure, including 404 from an older binary, prints a warning and leaves the successful deployment intact.

## Adding a metric

1. Add one `Metric` value in `internal/insights/catalog.go`, selecting an existing `Source` and `Measure`, allowed breakdowns, clock basis and safe record kind. Declare `Series` and a one-line reason. `DailyAdditive` permits summing daily contributions within a live read; it does not establish historical immutability.
2. Add known-count fixtures for values, every breakdown, records and visibility. Every rollup metric needs a supported later-mutation test proving its past live aggregate is unchanged; every live metric needs series-versus-live daily checks. A genuinely new calculation extends its source adapter rather than adding an endpoint or metric-specific table.
3. Verify ratio numerators/denominators, unknown amounts, half-open boundaries and cohort behavior. The existing generic APIs and leader loop discover the definition automatically.

The schema is additive. Older binaries ignore the new tables and additive indexes; newer binaries read old retained data without requiring clients to send new fields. Query cohort classification uses the portable `analytics.CohortSQL` expression; no query or persisted schema expression requires an application-defined cohort function. Stored-JSON extraction is explicitly allowed by the schema portability guard. Rollback does not require a data migration, and annotation posting tolerates an older route set.
