# Rill curation

[Open Rill](http://127.0.0.1:8768). **Stations** discovers and creates stations; each station's **Studio** holds its hosts, sources and selection rules. **Your listening** in the account menu tracks personal listening. **Admin** in the account menu opens production, sources and topics, the pipeline and cost settings.

**Sources → reports → stories → topics → stations → segments → finite listening.**

Sources deliver dated reports. Related reports build evolving stories within their catalog or owner acquisition scope; editable topic rules classify them for interested stations. The producer selects eligible developments and related context, gives the hosts a sourced brief, reviews their conversation and queues reusable segments. An edition is an internal immutable queue snapshot, rather than a show that listeners must restart.

![Source-to-radio pipeline](News%20curation.svg)

[SVG](News%20curation.svg).

| Read next | What it explains |
| --- | --- |
| [Stations and listening](stations.md) | Ownership/sharing, source/topic scope, personal settings and measured listening. |
| [Source ownership and isolation](../source-isolation.md) | Private connector settings, scoped evidence, network limits and deliberate publication audiences. |
| [Admin guide](admin.md) | Controls, drilldowns, concurrent edits and record limits. |
| [Terminology and model](model.md) | Sources, reports, stories, topics, stations and immutable coverage. |
| [Database schema](schema.md) | Actual tables, relationship cardinalities and JSON snapshots. |
| [Fetch schedules](scheduling.md) | Independent source–topic cadences and shared fetches. |
| [Story updates and hosts](production.md) | Corroboration versus developments, ranking, context, review and recordings. |
| [Same-event matching](matching.md) | Bounded candidates, optional metered AI decisions, retained receipts and safe fallback. |
| [Playback and recordings](playback.md) | First-listener generation, shared recordings, cancellation and cache identity. |
| [Station listening](queue.md) | Story boundaries, bounded preparation, exact completions and caught-up waiting. |
| [Listening critique](listening-review.md) | Observed playback, transcript weaknesses and the next quality improvements. |
| [Usage and costs](usage.md) | Attempt accounting, missing metadata and estimated prices. |

## Review and refine

1. **Admin → Sources & topics → Topics:** edit a name, description and keyword rules; connect sources and set each interval. Empty keywords accept every connected report. Saved rules reclassify cached reports.
2. **Admin → Sources & topics → Sources:** add/edit RSS or Atom feeds, categories and enabled state. Sources are reusable across topics. Paid access is a designation; its integration is future work.
3. **Admin → Pipeline:** start from **Needs attention** and **Last 24 hours**, trace a story from its reports to its shows, or open the activity log to follow a fetch into the exact reports observed and a story revision to see why evidence did or did not qualify as a development.
4. **Admin → Pipeline → Queues:** inspect queued segments, score factors, frozen transcripts and dated context. Historical snapshots can retain old handoffs. Inspection makes no dialogue or speech request.
5. **Stations → station → Studio:** edit hosts, select catalog/owned sources and topics, add RSS connections and tune selection rules. Administrators configure the system station the same way. Preview the next lineup without generating it; saved preferences apply to future production. Creator stations still publish manually.

Same-event grouping combines an inspectable shortlist and exact-headline fast path with optional AI matching. Update detection remains an inspectable text heuristic. Reports retain the longer RSS/Atom summary or embedded content, bounded to 4,000 characters. Optional permitted article acquisition is implemented as a default-off RSS policy, preserving the original excerpt, source scope and publication snapshots; [fuller evidence](../fuller-evidence.md) defines its limits and provenance. Summaries are source excerpts; the hosts are two roles in one writing request with a separate review request. Real-model matching quality, multi-source fact synthesis, API/paid connectors, guest explanations and public playout require separate validation or delivery. Invited access enforces account roles; the Admin toggle remains a trusted-local convention.

All automatic stations share a 15-minute listening window for worker dialogue production, including the public primary station. Reporting continues while idle; pressing play prepares one exact story on demand. Listener ranking excludes station-coverage mode, so preparing an unheard story does not demote it. Reviewed scripts survive a later story failure in a private cache, with atomic publication of successful conversations and failed reporting left pending. Overload/rate-limit retries use longer exponential jitter and a bounded wait budget; [production](production.md) defines the exact policy.

The six current diagrams describe the **implemented system**. Two **target experience** drawings show the broader station experience and creator workflow. Native Excalidraw shapes, text and bound arrows have portable SVG/PNG previews. Future guest requests, public analytics sharing and creator rewards remain explicit roadmap capabilities.

Roadmap · [Architecture](../architecture.md) · [API](../api.md) · Verification.
