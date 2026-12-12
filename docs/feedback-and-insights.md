# Feedback and insights

Problem reports attach to exact published segments. Station owners can inspect audience trends and publication performance; administrators can inspect account activation, onboarding, usage and operational health. Reads, reports, triage and listening snapshots call no providers. These metrics describe accepted client-reported activity; they do not verify humans or establish payout entitlement.

## Routes

| Method and route | Payload and response |
| --- | --- |
| `POST /v1/channels/{station}/feedback` | `{ "request_id": "stable-client-id", "segment_id": "exact-id", "category": "content" | "audio" | "playback" | "other", "text"?: "optional description" }`; returns a receipt `{ "id", "station_id", "segment_id", "received_at" }`. |
| `GET /v1/admin/feedback?status=open\|resolved\|all` | Administrator-only newest-first list, capped at 100 reports; default is `open`. Contains report anchors, category, submitted text, dates, status and triage revision. |
| `GET /v1/admin/feedback/{report}` | Administrator-only `{ "report", "context" }`. Context includes recent station usage totals, exact segment-attributed attempt totals, usage-recording failures and current typed production/job state, observed at `context.observed_at`. It describes current state, not incident-time state. No transcript, draft, prompt, response body, raw provider error or connector settings are copied into this record. |
| `PATCH /v1/admin/feedback/{report}` | `{ "revision": N, "status": "open" | "resolved" }`; returns the current report. An unchanged status retains its revision. |
| `GET /v1/channels/{station}/owner-insights?days=7\|30\|90` | Station owner or administrator reads station aggregates and immutable publication/coverage performance. Defaults to 30 days. |
| `GET /v1/admin/insights?days=7\|30\|90` | Administrator-only system aggregates, account/grant state, onboarding events, provider usage and sanitized operational counts. Defaults to 30 days. |

Reports require an authenticated invited account, or an explicit local prototype listener in local mode. Request IDs use 1–80 letters, numbers, underscores or hyphens. Optional text is trimmed at its ends and limited to 2,000 Unicode characters. The backend binds the exact station/segment association, canonical publication ID and script revision where present, and the immutable story/global development version. Automatic publications retain their exact station association ID separately from their coverage key. The client cannot claim a publication revision or reporter identity.

Idempotency is scoped to submitter, station and request ID. An exact completed retry returns only that submitter's receipt before rechecking a later withdrawal; it does not reopen access to the transcript. Reusing the key with a different normalized payload returns `409 feedback_request_changed`. New reports must pass live station and publication-audience access checks, including withdrawal. Unavailable members return `404 not_found`; missing local identity returns `401 feedback_identity_required`, and invited mode requires authentication before the route. Malformed report input returns `400 invalid_feedback`.

Admin triage uses optimistic revisions. A stale change returns `409 feedback_changed`; invalid triage status/revision or list filter returns `400 invalid_feedback_status`. Nonadmins receive `403 admin_required`. Owner-insights reads by another visible station listener receive `403 owner_required`. Every sensitive response is private/no-store. Reports remain operational records after a publication is superseded or withdrawn.

## Periods and audience

Owner and system reports accept 7, 30 or 90 UTC dates. A window starts at UTC midnight `days − 1` dates before today and ends at server `as_of`/`to`; today is partial. Invalid periods return `400 invalid_period`. Daily series include empty dates. Current account, grant and operational state is labeled separately from period activity.

Audience totals count distinct authenticated accounts with positive measured milliseconds in the period. Returning listeners have positive activity on at least two distinct UTC dates in that same period; this is repeat activity, not a retention cohort. Minutes are exactly `listened_ms / 60000`, without media-duration or playback-speed conversion. Cumulative heartbeat retries add no time. Daily listener counts cannot be summed into a period's distinct audience.

A session pins its account ID and QA flag when registered at zero time. Later authentication or flag changes cannot upgrade historical provenance. Owner audience excludes the current owner's listener identity, marked QA traffic and unknown-account rows. Unassigned standalone/library activity does not enter a station total; auditions never become listening activity. System reports separate real audience, synthetic QA, owner self-listening and unknown measured time. These measured-time buckets reconcile to the total; their distinct listener counts can overlap across sessions.

The operator action is `finalfm-access -data <directory> -mark-test-traffic <account-id> -test-traffic=true|false`. It accepts exactly one action and affects future registrations. It does not retrospectively classify invitations, publications, provider attempts or feedback.

## Owner performance

The response retains `station_id`, `days`, `from`, `to`, `authenticated_listeners`, `listened_ms`, `listening_minutes`, nullable `published_treatments`, `audience_attribution_complete`, `publication_lineage_complete` and optional `publication_incomplete_reason`. Additions include `as_of`, `time_zone`, `returning_listeners`, `daily`, `coverage`, `publications`, counts/limits for those lists, `unmapped_listened_ms` and aggregate `feedback`.

Creator and Studio receive the same released advanced analytics. Access requires station ownership plus the current analytics capability, or administrator authority. Another visible station listener receives `403 owner_required`; a Free owner retains their work but cannot load advanced analytics.

Published treatments group all immutable history by `(station, story, coverage development, treatment_epoch)`, take the first introduction of each lineage, then filter by the selected window. Style revisions and corrections do not introduce a treatment. Correction epoch does belong to heard coverage and therefore appears separately in coverage performance. Superseded and withdrawn publications still establish the first introduction date. Draft saves, queue copies, voice retries and repeated listening add no treatments.

Verified creator and forward automatic publication associations establish lineage. Legacy automatic script/cast changes cannot establish distinct treatments: incomplete lineage returns `published_treatments: null` and `publication_incomplete_reason: legacy_automatic_lineage_unknown`. Introduction-derived counts stay unknown when incomplete history could conceal an earlier introduction. Exact observed audience and publication performance remain available.

Performance rows group activity by exact publication and canonical coverage. They expose the authorized immutable segment title, identity, introduction date, distinct listeners, measured time, accepted completion occurrences and report counts. Historical publications with period activity remain eligible. Rows are ordered by measured time, then completions and publication time; each list returns at most 20 rows with its full eligible count. Time that cannot map to verified publication lineage remains `unmapped_listened_ms`. Legacy segment-only completions are not reassigned to a guessed publication.

Feedback totals contain counts and categories only. They include all reporters because historical reports do not have pinned traffic classification. Owners never receive reporter identities or descriptions through analytics. Publication performance is not a completion rate: measured-time sessions and completion receipts are independent facts, and neither provides a reliable starts denominator.

## System insights

The retained `GET /v1/admin/insights` aggregate report combines shared pure aggregates with a consistent SQLite read snapshot:

- **Accounts and grants:** current active/pending/suspended accounts and grant records; invitation issues/activations and grant actions within the period. Current QA-account counts are distinct from historical event classification.
- **Onboarding:** each flow's first starts and first completions in the period, separated into known real, pinned QA and unknown events. Completions can come from starts before the window; the displayed counts are not a conversion rate.
- **Publishing:** verified new treatments and owners introducing them. Repeat publishers introduce at least two treatments in the period. Attribution uses current persisted station-owner accounts and includes all publishers; publication-time QA and historical owner cohorts are unavailable. Incomplete lineage leaves introduction-derived publisher counts unknown.
- **Usage:** all recorded provider attempts, daily totals and existing model/activity summaries, including QA, retries, failures, cancellations and unresolved reservations. Known estimated costs stay separate from unknown usage/rates. The result is an estimate, not an invoice or strict dollar limit.
- **Operations:** current content counts, source connection errors, open feedback, current process job/attempt counts and production Stop state; period fetch outcomes and recent typed pipeline failure references. Raw provider errors, connector configuration, drafts, transcripts and feedback descriptions are absent.

Live process state is observed after the stored aggregate snapshot and describes the current process, not incident-time concurrency. Usage-recording failures are process-local. Older unclassified completion history remains an explicit count. Feedback triage and the producer desk retain the detailed protected workflows; system insights does not copy their private content into a new analytics store.

The administrator dashboard uses the [metric catalog](insights.md) and its generic metric, breakdown, annotation and record routes. Its five views are Overview, Listening, Pipeline, Cost and Feedback. Reliability and Findings are separate future work. Shared controls select the last 24 hours, 7, 28 or 90 days, or inclusive custom UTC dates within the server's 400-day limit; previous-period comparisons use equal-duration windows. Real listeners are the default. Including owner and QA also includes guest and unattributed activity where the metric supports it. Cost per listened hour always uses real listening, independently of that control.

Audience totals retain their UTC-day-bucket contract. Play events use server receipt times; session length follows cumulative audible time for sessions started in the window, including unfinished sessions and later activity. Time-of-day bands use listener-reported time zones with marked production-zone inference. Format starts and ended-play ratios can have different populations at period boundaries. Publication follow-through shares an association-time cohort; earlier report-to-script conversion and recording-ready latency remain unknown. Confirmed recording receipts, retained telemetry and unknown cost allocation limit preparation-efficiency and waste interpretation.

Definitions and paged records remain accessible from cards, breakdown values and keyboard-focusable chart points. Drill-down navigation retains filters and the persistent player; record links reuse existing authorized Pipeline details. Listener labels are anonymous numbers. Neither missing measurements nor failed reads become zero. The dashboard discovers supported definitions before requesting optional newer metrics so an older overlapping server receives no new query fields. All dashboard actions are read-only.

## Frontend experience

The publication reader and exact segment evidence dialog offer **Report a problem**. Opening the dialog freezes its station and segment, so an active playback boundary cannot retarget the report. A lost response keeps the same request ID for a retry of the same description. The station owner's Overview offers the period selector, audience trend and publication/coverage performance. Admin → Insights offers the system view. Admin → Problem reports retains descriptions and revisioned triage with safe current operational context.

Admin production controls read the saved status and change only Stop/Resume plus the current policy revision. Stop prevents new provider dispatch; already dispatched calls may finish. Resume retains the configured usage limits. Weekly station and Shared limits are edited under **Admin → Usage limits**. A report is a user's description of a possible problem; resolving it is an operational triage action rather than factual approval.

## Earlier feedback fixture evidence

Seven component fixtures passed for frozen report anchors, lost-response retries, visible unknown totals, triage revisions and Stop/Resume policy conflicts. Two real-application fixtures passed for Admin navigation and listener-role exclusion. The creator/account/station integration run passed 40 fixtures, including owner-only totals and exact publication reporting after an account switch. A final pair of layout fixtures checked desktop light appearance at 1440 × 900 and mobile dark appearance at 390 × 844. These local checks use fictional data and emulated account responses, make no provider requests, and establish no deployed HTTPS or physical-device playback result.

| Component fixture | Desktop light | Mobile dark |
| --- | --- | --- |
| Owner totals | Capture | Capture |
| Exact report | Capture | Capture |
| Admin production | Capture | Capture |
| Admin triage and current context | Capture | Capture |

## Related documentation

- [Listening and creator onboarding](onboarding.md)
- [Creator publication](creator-publication.md)
- [Invited account access](invited-access.md)
- [Production controls](production-controls.md)
- [API](api.md)
