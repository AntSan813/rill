# Source and topic model

Sources → dated reports → topic classification and story grouping → stations → immutable published segments → finite listener selection.

| Term | Meaning |
| --- | --- |
| Source | Reusable connector configuration: feed URL, category tags, public/paid designation and enabled state. |
| Report | One publisher's dated source item. Canonical URL identifies it; corrections retain report versions. The legacy API calls this `Article`. |
| Topic | Editable name and keyword rules. An empty keyword list accepts every report delivered through its connections. |
| Connection | One source–topic pair with its own enabled state, fetch interval and attempt/success/due times. |
| Story | An event supported by multiple reports, classified into multiple topics. Shared topics alone never merge events. |
| Evidence revision | A new immutable snapshot whenever evidence or classification changes. |
| Development | A reported change that qualifies the story for update coverage; separate from corroborating evidence. |
| Station | Editorial identity, owner/sharing, selected sources/topics, cast and producer preferences. The code/API still calls this `Channel`. |
| Producer | Editorial service that selects stories, retrieves context, prepares the brief and orders the rundown. |
| Host | A consistent personality, voice and conversational role within the generated dialogue. |
| Talking point | A question, explanation or implication selected for the conversation. |
| Segment | A standalone conversation with frozen evidence, cast, transcript and coverage mode. |
| Queue | The listener's replenished sequence of story conversations. New reporting joins at a story boundary. |
| Edition / queue snapshot | Immutable ordered segment references and selection decisions, retained for inspection/cache/history. The legacy code/API calls this `Show`; it is not a listening session. |

The catalog is persisted in SQLite. Startup seeds the existing RSS feeds and eight topics once. Saved edits win on restart. Migration backfills relationships without rewriting historical story snapshots, published casts, transcripts or recording identities.

RSS is the working acquisition connector. A connector registry separates transport from configuration; scraping, authenticated APIs and paid-source credentials/entitlements remain future integrations. `paid` labels a source's access designation and does not unlock a publisher or account for its subscription cost.

The worker fetches each due source once per batch, sharing the response across its due connections. Faster connections do not advance slower connections' attempt times. Newly delivered reports are classified only against due connections; stories already shared across topics receive evidence updates within their acquisition scope. Catalog and creator-owned evidence remain separate. A schedule is an acquisition cadence, not an isolated copy of a story within that scope. Empty feeds are successful zero-report checks. Errors advance the next due time by that connection's interval while retaining its last success and existing reporting.

Editing topic rules/connections reclassifies cached reports immediately; disabling a source removes its routing while keeping evidence/history. A source or connection edited during a fetch cannot be overwritten by that old run. A superseded source fetch is discarded before import.

Identical reported text from another publisher adds an evidence revision without advancing the development or resetting story freshness. A changed existing title/excerpt qualifies conservatively. New reports qualify when at least three novel tokens make up at least 20% of their title/excerpt tokens. This inspectable heuristic can miss subtle changes or overvalue paraphrases; it is not semantic fact checking. Each revision records the decision and reason.

Same-event identity retains the four-token, 0.78 headline-overlap fast path. Optional AI matching considers at most eight plausible same-scope stories within seven days, accepting only an exact candidate ID with confidence at least 0.85. Company/topic overlap alone is insufficient. A new empty `story_match_decisions` table retains each attempted classification, including none, uncertainty and failure, without changing existing reports at startup. Matching runs outside the atomic import transaction with the existing production admission and usage accounting; missing/preview/stopped/unfunded/failed matching preserves the deterministic rule. Settings saves and inspection never request matching. [Story matching](matching.md) defines the shortlist, prompt, audit and bounded fallback.

The producer compares scoped meaningful developments with the station's last published coverage. Edition ranking is fresh breaking → new/update → replay, with relevance, freshness, importance and soft topic/publisher variety. `recap` remains the legacy API name for replay selection; unchanged stories reuse a complete conversation. Listener selection excludes exact completed/active coverage and run-local passed items, then orders arrivals, fresh breaking coverage, fresh coverage and older unheard stories. Its score omits the producer's coverage-mode term, so scripting an unheard story cannot demote it. Exhaustion waits without automatically restarting a replay cycle. All automatic stations require a 15-minute listening window for worker dialogue; reporting acquisition continues while they are idle. A saved checkpoint leaves changes arriving during generation and failed scripts pending for a later cycle.

Admin inspection is read-only and uses stored fetch attempts, their exact report versions, story revisions, producer stages and immutable editions. It never generates dialogue or speech. Trusted local mode uses a header toggle; invited mode enforces authenticated account roles.
