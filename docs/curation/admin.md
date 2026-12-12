# Administration

Open **Admin** from the account menu. The player keeps its selected conversation while you work. Invited mode requires an administrator account; in trusted-local mode every visitor administers the server.

## Areas

| Area | Purpose |
| --- | --- |
| Overview | The three switches new audio depends on (feed worker, allowances, production switch), with links to change them. |
| Production | Production Stop/Resume, attempt allowances, supported models, usage and rates. |
| Sources & topics | The shared catalog: reusable RSS/Atom sources and keyword topics with per-connection fetch intervals. |
| Pipeline | Health, the last 24 hours, a filterable lineage map, story traces, activity and queue history. |
| Accounts | Create invitations; manage account state, complimentary access and sessions. |
| Problem reports | Read exact listener reports and triage their current operational context. |
| Insights | Inspect audience, activation, independent onboarding, production health and provider costs over 7, 30 or 90 UTC dates. |
| Advertising | Advertising status, Google placements, break schedule, break content and the audio/display switches. |

A station's hosts, sources and selection rules live in its **Studio** (**Stations → station → Studio**), including the system public station. **Your listening** and **Preferences** in the account menu hold personal listening, history, favorites and playback choices. Queues and previews follow the selected station, while acquisition records remain the shared source catalog. Insights links to Pipeline, Problem reports and Production.

## Pipeline and catalog records

| Tab | What to inspect or change |
| --- | --- |
| Pipeline | Failing sources and unfinished conversations with their fixes; last 24 hours' counts; story traces and the collapsed activity log. |
| Map | Source → article → story → segment → station lineage, date/station/source/status filters, connected-lineage hover, grouped records and on-demand details. |
| Topics | Name, description, keyword rules, enabled state, connected sources and each connection's fetch interval. |
| Sources | Reusable RSS/Atom configurations, URL, category tags, public/paid designation, enabled state, full-article page-fetch switch, feed preview and catalog-wide enable action. |
| Queues | The actual queue snapshot, even an older cached one; recent history, selection reasons/scores, transcripts and dated source context. Legacy snapshots can include old handoffs. |

Records update every five seconds and the 24-hour counts every 30 seconds. A failing feed opens its source editor; an unfinished conversation opens its story trace. A story trace lists the story's current reports, evidence revisions, conversations and the recent queues that carried it. In the activity log, a fetch step shows its source configuration and captured reports; follow a report to its version history and linked story. Queue rows link back to their stories.

The 24-hour counts cover the period ending at the request, excluding its start. Sources checked counts distinct active, visible sources with a fetch attempt started in the period, against all active visible sources. Reports counts distinct reports with a new or revised version; stories updated counts distinct stories with a new evidence revision; segments counts conversations saved. A writing start counts as unfinished when no conversation for its story was saved at or after it and the 10-minute shared preparation limit has passed; a newer one counts as being written. Unfinished starts include canceled preparations; production does not yet record explicit per-attempt failure events. A later saved conversation for the story resolves an earlier unfinished start. Another listener's own feeds and the reporting they acquired are excluded, as in the rest of Pipeline. The current snapshot is a server production record; each browser has its own playhead and may still be playing an earlier conversation.

Drilldowns carry an amber inspection badge: a magnifier paired with the target's symbol. Sources, topics, fetches, reports, stories, conversations and editions each have their own symbol; ranking, handoff and dated-context expansions do too. Text labels remain beside the badges, and inspection controls work with the keyboard. Activity without a linked record has no inspection badge.

Configuration edits are versioned. A stale topic/source draft stays visible until you explicitly reload saved settings. Changing rules/connections reclassifies cached reports; it does not rewrite published segments. A listener who finishes eligible coverage sees **We’ll be back** until new coverage becomes available. Queue inspection does not advance that listener's playback or heard history.

## Lineage map and story details

**Map** defaults to the last 24 hours and all visible stations. **Last 7 days** and an inclusive custom calendar range are available; requests use UTC timestamps. Station and source filters can be combined with **Aired**, **Waiting** or **Ignored**. A station-specific ignored decision applies to that station. A failed or uncertain same-event match is not itself an ignored article. Unclassified articles retain the saved topic decision. The graph reads existing reporting, matching, judgments and publication associations without creating production work.

The fixed columns run from sources through articles, stories and segments to stations; ignored stories appear beneath Stories. Hover and keyboard focus follow ancestors and descendants without highlighting unrelated siblings. Nodes are bounded to 500 per response. Large article groups show a count and open a narrower filter; continuation groups expose remaining records with their connected context. An unusually large set of source or station connections may instead require an explicit source or station filter. **Back to overview** restores the preceding map. The map supports pan, zoom and Fit view, with a desktop minimap.

Select a source, article, story, segment or station to open its details. The desktop sheet opens on the right and fills a phone screen, with internal scrolling. Article details preserve the stored feed summary and fuller capture and identify the stored evidence text. Published prompts may use an earlier version or a bounded excerpt; a current article read is not an exact historical prompt trace. They do not refetch the publisher. Story details show the digest, change reasons, matching decisions, saved judgments and linked articles and segments. Segment details show immutable station publications, recorded listening and completion counts, format, script, recording duration, models and resource-linked estimated costs. A publication connection is not a claim of audible playback. Missing history is not reported as zero; shared story-level charges are not silently allocated to one segment.

The player exposes the same **Details** read to administrators, subject to the default-on developer setting. Older segments without a length record show **Not recorded for stories written before October 15**. Private stations and another account's own feeds remain excluded even for administrators.

## Full articles and feed preview

Substantial article text included in an RSS or Atom item is used automatically, with the publisher's separate summary retained as the listener excerpt. In a source editor, **Use full articles** also permits a bounded fetch of linked article pages. Exact permitted hosts are suggested from the feed address and its recent item links, up to four, and remain editable. Leaving **Permission basis** blank uses the site-wide default, so enabling page capture requires only the switch.

**Full articles → Default permission basis** edits the site-wide note with a revision check. **Use full articles for all catalog sources** saves each catalog source through its ordinary versioned operation and shows individual results. It preserves source-specific settings and excludes account-owned feeds; a paid source can fail without undoing successful sources. Neither action fetches feeds, fetches articles or calls providers.

**Find** in the add form discovers a site's RSS/Atom feed and shows up to ten latest items; an existing source uses **Preview**. Creators with source access use the same flow in their own-source editors. Administrator results include summaries and word counts, full-article presence and exact article-host permissions; explicit host edits are preserved. Changing the address clears the old preview. The guarded client reads only the address and advertised feeds, with no writes, linked article fetches or providers. See [source discovery and preview](../fuller-evidence.md#source-discovery-and-preview) for authorization, request limits and bounds.

Current limits: the activity view shows the latest 100 events, fetches the latest 40 attempts, queue history and story-trace shows the latest 12 manifests, and Needs attention lists at most 10 unfinished writing starts. The current queue snapshot is separately retrieved. Reports contain available feed text; classification/grouping/update detection are heuristics. RSS is the working connector. Opening Admin or a detail view does not produce dialogue or speech, although the server worker may independently prepare a queue.

## Feedback and production

Problem reports retain the exact station and published segment described by the listener. Select a report to read its description and current operational context, then mark it open or resolved. Triage uses revisions so a stale view cannot overwrite a newer action. The context describes current production state, rather than reconstructing the incident.

**Stop new production** prevents new provider dispatch. Calls already dispatched may finish, and cached recordings remain playable. **Resume production** retains the saved attempt allowances; an operator must configure allowances before Resume is available. These controls do not change pricing or grant additional quota.

## References

- [Accounts and access](../invited-access.md)
- [Feedback and insights](../feedback-and-insights.md)
- [Production controls](../production-controls.md)
- [Fuller article evidence](../fuller-evidence.md)
- [Production models and advertising settings](../system-settings.md)
- [Station listening](queue.md)
