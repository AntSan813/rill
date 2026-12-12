# Developer settings

**Admin → Developer** contains temporary controls for this stage of development.
Changes apply to new work. Historical publications, recordings, heard coverage
and current playback remain immutable.

| Setting | Default | Behavior |
| --- | --- | --- |
| Prepare stories | When I press play | No background story judging, writing, checking or speech. Ahead of time enables bounded judging and fills each station's readiness target within its weekly share and daily pace. |
| Prepare while a story plays | 2 next stories | The server advertises and enforces 0, 1 or 2 successor preparations. Zero waits until the next boundary before requesting missing work. |
| Story length | Normal | Normal retains station depth and maximum seconds. Short only requests Brief depth and at most 180 words, or the station ceiling when lower. |
| Show story details in the player | On | Administrator preference for the player Details control. Ordinary listeners have no access to developer settings or story diagnostics. |
| Catalog refresh time limit | 120 seconds | Total deadline for a catalog refresh, including fetches, article capture and matching. Integer 30–600 seconds; each feed retains a separate 20-second cap. Applies to subsequent refreshes, preserving the current refresh's pinned limit. |

## Optional preparation

Ahead of time runs alongside the existing news worker, with a separate serial
preparation pass. A disabled worker does not prepare stories. The pass checks
the current shared selection at most every 30 seconds and wakes after acquisition,
settings saves, a session's first heartbeat and completed stories. Measured
audible sessions determine readiness stage; a zero-time session alone cannot
activate production. Deleted stations are excluded.

When Ahead of time is enabled, the same pass also judges unjudged eligible
stories first seen within 48 hours for stations with measured audible time in
the last 30 days. Candidates are newest first within each station, with at most
20 new judgments across the pass, including advice requested by recording
preparation. Judging waits until pending fuller article acquisition is resolved;
it does not fetch articles itself. Existing evidence/brief/model cache keys and
attempt receipts prevent duplicate purchases. Judging uses the Shared
`story_judge` stage, listener-reserved admission capacity and background pacing
priority. These limits are named beside the judge in
`internal/editorial/story_judge.go`. The default `on_play` mode starts none of
this background work.

Each station's separate readiness revision sets its target: Always ready keeps
five; When people listen keeps three while active or idle for a day, then one
for a week, returning to three in the hour before a supported usual tune-in hour;
On play keeps none. Always ready stops after 30 days without audible listening.
Idle fills occur at most every two hours. Customize retains its saved bounds.

Candidates are fresh within 24 hours of first eligibility, judge-approved and
ranked through the shared production selection. Approved grouped targets retain
their existing approval contract. Authored/manual publications and unjudged agent
stories do not enter this automatic recording pool. Exact coverage heard by every current regular
is excluded; hearing by only some regulars does not remove it. Recorded stories
within the top twice-target margin count as ready. Ready plus open preparations
fills the target, with at most target background preparations open per station.
Idle developments retain authorized old recordings unless immediate updates
were selected. There is no per-listener background queue. The existing producer,
exact publication, recording manager and caches serve both the pass and explicit
listening. Concurrent callers join the same preparation. Owned stations retain
their owner's production capability, source scope and payer checks.

Before each story starts, marked ahead spend plus a $0.16 story estimate must fit
the default 50% share of the station's effective weekly limit and twice its even
daily share. Calendar days use the weekly-limit timezone. A blocked station is
checked again the next local day; a consumed weekly share remains spent until the
weekly reset. Unknown charges are not treated as zero. The atomic weekly admission
limit remains the hard cap. Limits are named in `internal/domain/readiness.go`.

The insert-only `readiness_preparations` audit pins operation, station, story,
coverage, stage, target and start time, surviving listener promotion. Usage JSON
adds `background: true` at reservation/write time; promotion changes future
attempt priority without reclassifying already reserved spending. Old binaries
ignore the new table and JSON field. Disable Ahead of time before binary rollback.

Optional work waits for provider pacing with background priority and bounded
deadlines. It leaves one job and transport-attempt slot available under the process
and payer concurrency limits. A limit of one therefore defers optional work.
An explicit listener target cancels different optional work before its next
attempt; the same exact preparation identity joins useful shared work. Direct
library recording requests use the same priority rule. An exact recording join
promotes the shared work, retaining its bounded server lifetime when optional
preparation is later disabled. Stop, funding windows, prices
and all usage limits still apply to each generated attempt and retry. Turning
Ahead of time off cancels its active wait and prevents further optional work.
Already admitted attempts can still complete and incur cost.
At activity boundaries, optional Temporal operations whose switch is off or whose
station is asleep/on-play close as `canceled` with `background_preempted`. Listener
promotion is serialized against cancellation. Workflow command code is unchanged.

## Writing length

The effective developer cap is pinned with a generation job and included in
script and shared preparation identities. Unpublished scripts from a different
cap cannot satisfy a new writing request. Normal uses the shared evidence/safety plan and
the normal cache identity. Existing published
conversations remain available under their original policy.

Newly written automatic and grouped-story segments retain this object inside
their existing JSON, with no segment-table migration:

```json
{
  "length": {
    "depth": "auto",
    "weight": "segment",
    "long_form": "not_permitted",
    "evidence": "normal",
    "evidence_chars": 3400,
    "word_ceiling": 600,
    "words": 298,
    "cap": "evidence",
    "reason": "Auto depth · segment · normal reporting (0 full articles, 3,400 characters) · long-form not permitted · up to 600 words (twice the 300 words of reporting)"
  }
}
```

`depth` is the saved `auto`, `brief`, `standard` or `deep` preference, with Brief guidance for the explicit developer Short-only control. Judge `weight` is retained separately; `evidence` and `long_form` record the plan classification. `evidence_chars` counts Unicode
characters from the current evidence actually submitted to the writer, after
input bounds; related memories and headlines do not buy additional depth.
`word_ceiling` is the hard writer/checker ceiling, and `words` counts the saved
spoken turns. `cap` identifies the binding evidence, safety or developer ceiling. The
reason is one plain sentence from those inputs. These figures describe the
writing policy, not measured audio duration or a content-quality guarantee.
Unedited generated creator drafts retain their frozen length record through
publication. A human save clears the current generated-length provenance;
earlier publications and the exact generation receipt retain it. Newly authored
or edited creator work has no generated-length record. Older generated segments
omit `length`; their UI label is **Not recorded for stories written before
October 15**. Authored publications do not acquire invented generation provenance.

## API and persistence

`GET /v1/admin/settings/developer` returns the flat settings document:

```json
{
  "revision": 1,
  "prepare_stories": "on_play",
  "preparation_depth": 2,
  "story_length": "normal",
  "show_story_details": true,
  "catalog_refresh_seconds": 120
}
```

`PATCH` on the same path requires `revision` and accepts any subset of
`prepare_stories` (`on_play` or `ahead_of_time`), `preparation_depth` (integer
0–2), `story_length` (`short` or `normal`), `show_story_details`
(boolean) and `catalog_refresh_seconds` (integer 30–600). Omitted fields are preserved. Invalid values return 400
`invalid_developer_settings`; stale saves return 409 `settings_changed`.
Unchanged saves retain the revision and create no audit entry. Successful
changes return the complete document with its new revision and `updated_at`.

`GET /v1/admin/settings/developer/revisions` returns `{revisions:[...]}` with
at most 50 accepted snapshots, newest first, including `actor_id`, `action`
and `result`. Settings and audit writes share one transaction and recheck
administrator authority there. Reads and saves make no direct provider request.
Invited mutations require the exact application Origin; the authenticated local
operator socket has the same settings authority. Responses use private,
non-cacheable access. Ordinary listener and machine credentials cannot use them.

The document uses new empty `developer_settings` and
`developer_settings_revisions` tables. Revision 1 is a virtual default: startup,
reopen and reads write no settings rows and change no existing table SQL or rows.
Runtime saves persist the first change as revision 2.

The refresh limit extends the existing JSON document and its audit snapshots;
it adds no store or table. Existing documents without `catalog_refresh_seconds`
read with the 120-second default without rewriting stored rows at startup or
advancing their revision. The two-minute default permits several four-feed
batches under the 20-second per-feed cap. It does not change polling cadence,
the article request allowance or the eight active seconds of story matching.
See [source schedules](curation/scheduling.md) for admission and cancellation.

See [system settings](system-settings.md), [finite listening](finite-listening.md)
and [production controls](production-controls.md).
