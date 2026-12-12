# Station listening

Press Play once to hear the highest-ranked eligible ready unheard stories while ranked pending recordings prepare. When the station has no eligible unheard coverage, **We'll be back** keeps the active session waiting. New stories can resume that session automatically. The station does not generate filler or repeat completed coverage to fill airtime. This describes repository behavior; hosted activation requires separate verification.

![Finite station listening](Station%20queue.svg)

## Listening flow

1. Read the listener's eligible station selection. Scope, current access, exact heard coverage and items passed during this run determine what remains available.
2. Read the selected ready conversation or prepare the highest-ranked pending conversation when none is ready, then pin its immutable publication. During actual playback, request up to zero to two ranked pending targets under the saved [developer preparation depth](../developer-settings.md). A newly arrived story can change the next choice without interrupting the current conversation.
3. At a completed story boundary, save an exact completion occurrence locally and deliver it idempotently. A persisted station skip or accumulated audible time of at least half of a segment's recording also suppresses its exact coverage on selection reads, without creating a completion receipt. Partial playback below that threshold remains unheard.
4. Recheck the whole eligible pool and choose its highest-ranked ready unheard recording. Ready playback and pending production use the shared kind, reach, coverage-age freshness, topic fit and publisher-preference score, with diversity and explicit owner order within each readiness group. Arrival counts remain telemetry; arrivals and freshness have no hard priority tiers. Pending coverage retains its original age and incoming count; reconsider it at the next boundary once recorded.
5. When healthy reporting confirms that nothing remains, enter the waiting screen. Reporting failures, production blocks and passed-only stories have distinct states. Read-only polling can discover new coverage; only the still-active session can prepare and resume it.
6. Pause, Stop, station replacement or standalone playback cancels browser preparation and waiting. Late responses cannot restart audio. Already admitted server work can finish into the shared cache.

The production window follows the separately ranked pending targets. Requested identities retain their slots across readiness polls and pause/resume; a completed or failed request does not open a slot for another ordinary pending story during the same occurrence. Breaking coverage younger than `FreshWindow` or an explicitly invalidated exact request can replace a target. Cached reads and ready byte warmup are provider-free and consume no production slot. Displaced reviewed scripts and recordings remain cached. Pause, Stop and station replacement cancel browser waits. Already requested server work retains its original deadline and admission limits. An accepted next publication becomes the new active occurrence and resets the configured successor window. Browser audio restrictions may require an explicit **Resume**.

**Queue depth** is a selection batch size (1–15, default 5), not a listening limit. Eligibility, ready-recording selection and incoming counts cover the whole eligible pool. Display polls preserve the incoming baseline; accepting an older fallback does not acknowledge pending arrivals. A failed preparation preserves that baseline and incoming telemetry. The incoming-stories control offers an explicit jump. It never cuts into speech automatically.

Durable preparation admits one exact operation with a POST, then waits through read-only status GETs. Pending status never restarts production. Pause, Stop, account changes and replacement cancel polling and fence late autoplay. Private drafts and review objections remain in production records; listener status carries safe stage/error messages. See the [finite listening API](../finite-listening.md#explicit-preparation) for the response contract.
Saved failures remain visible as **Unavailable** after usable pending stories,
with their safe reason. They are excluded from new production targets and remain
unheard; the interface does not turn a failed preparation into a skip. A
terminal-only remainder offers **Check for ready stories** instead of silently
starting the failed operation again.

## History and recovery

The right panel is **Stories**: up to 40 completed occurrences in muted color, the current conversation, then upcoming stories. The trail persists across view navigation; changing stations or starting standalone playback resets it. Past entries retain source access and deliberate cached replay. Standalone playback stops after its selected segment.

Completion delivery uses separate durable browser records for each account and occurrence. Retries retain the exact station, publication, segment and coverage; an acknowledgement removes only its matching record. Pending completions suppress local repeats while delivery is retried. Storage or reconciliation failures remain visible. Older segment-only history has unknown finite coverage and is not retrospectively assigned a station development.

Completion durability is separate from listening-time heartbeats. A browser closing offline can still lose an unsent final audible-time snapshot.

## Story transitions

Choose **Each station's default**, **Bright chime**, **Station ident**, **Classic chime** or **Host segue** in **Preferences** (account menu). The override persists for the listener's account. Each station's Studio supplies its optional default; an unchosen station uses Bright chime. Legacy `cue` preferences follow the station at read time without startup rewrites. The three local sounds rotate through six pitches, last 1.0, 1.1 and 0.46 seconds respectively and target approximately −21.5 dBFS over active 50 ms windows, without clipping. Synthesis and explicit previews make no provider request. Local previews play once after a click at the current volume; the host preview explains its short spoken line. Each station's default has no preview in either the sound or player-style picker.

A host segue connects the exact two published stories, uses the upcoming story's saved cast and targets 8–18 words, with a hard cap of 24. It excludes generic recaps, recording announcements and invented freshness. Two alternating variants bound preparation costs. If the preferred variant fails, a read-only check can reuse the other variant only when already cached. Otherwise the player uses the local cue.

Segues are shared by immutable pair, cast, variant and provider identities. Only active listening requests preparation. A host station default uses the same station-owner/platform-funded per-attempt admission and Stop controls; additional distinct uncached pairs or variants can consume the existing budget faster. At the boundary, a missing, failed or incompletely buffered line immediately uses the station's local sound, then Bright chime if that default is unset or host. A prepared line cannot be reused for a different next story.

Stories, cues and host lines play sequentially through one persistent media
element. Explicit listening gestures initialize that element before asynchronous
preparation; explicit fetches retain one successor's bytes and a host line, with
separate elements reading only their local object URLs without playing them.
This retains the playing element's browser permission across story boundaries.
A rejected or stalled buffered host line falls back to the cue on that same
element. A ready successor keeps the finished story visible during the handoff;
unfinished writing or recording uses the preparation view.

All transitions follow volume. Host speech follows listening speed; local sounds retain their fixed duration and use a deadline that includes that duration. First play, manual jumps and standalone completion have no transition. Transition and preview time contribute neither listening time nor story completion. Provider attempts appear under Admin → Production.

The segment cap is a script budget, estimated at 150 words/minute, with a three-minute default. Actual voice duration varies. First-listener generation can outlast the current story and cause a preparation wait. Each browser owns its active playhead; synchronized public broadcasting remains future work.

## References

- [Finite listening API and coverage](../finite-listening.md)
- [Production](production.md)
- [Shared recordings](playback.md)
- [Listening critique](listening-review.md)
- [SVG preview](Station%20queue.svg)
