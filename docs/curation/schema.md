# Database schema

This is the implemented SQLite model. Relationship keys are relational; current configuration and immutable evidence/publication bodies use JSON `data` columns.

![Database relationships](Database%20schema.svg)

[SVG](Database%20schema.svg).

| Relationship | Tables and constraints |
| --- | --- |
| Source → owner | Empty `owner_id` denotes the shared catalog; owned source names are unique within an account. |
| Sources ⇄ topics | `topic_sources` has one row per `(topic_id, source_id)`, with a version and schedule. |
| Sources ⇄ reports | `source_reports` preserves discovery provenance. Several sources in the same acquisition scope can observe one report. |
| Report → revisions | `articles` is unique by `(acquisition_scope, url)`; `report_versions` keys immutable bodies by `(report_id, version)`. Legacy catalog IDs are preserved. |
| Report → topic classifications | `report_topics` keys `(report_id, source_id, topic_id)`, preserving the connection responsible for classification. |
| Story → reports | `story_reports.report_id` is unique: each report currently belongs to one story; a story can have many reports. |
| Report → matching receipt | `story_match_decisions(article_id TEXT PRIMARY KEY, acquisition_scope TEXT NOT NULL, data TEXT NOT NULL)` retains the report evidence key, candidate IDs, proposed/accepted story ID, nullable confidence, reason, station/provider/model, prompt version, time and outcome. The claim precedes dispatch and may exist before the report; import rollback cannot repurchase it. Startup creates this table empty, without altering/backfilling existing tables. |
| Story → evidence revisions | `stories` is current; `story_versions` keys `(story_id, version)`. Acquisition scope isolates matching/development. Development version is a separate JSON field. |
| Stories ⇄ topics | `story_topics` is derived from the classifications of contributing reports. |
| Stations ⇄ topics | `channel_topics` relates saved station settings to stable topic IDs. Renames retain the relationship. |
| Station → selected sources | `channels.data` stores selected source IDs, ownership, sharing and curation; source/report/topic association tables scope current briefs. |
| Account → access | `accounts`, `account_sessions`, `account_invitations`, `account_password_resets`, `account_grants` and `account_login_codes` hold roles, credentials, invitations, recovery, timed capabilities, revocable sessions and operator codes. `account_actions` records administrative changes. |
| Visitor → access request | `access_requests` stores normalized email, pending/invited/dismissed state, request/receipt times and administrator decisions with invitation linkage. One pending request per email is enforced. `access_request_deliveries` reserves hourly recipient attempts and the shared daily requester-mail cooldown using address hashes; existing account tables remain unchanged. |
| Account → onboarding | `onboarding_progress` keys `(listener_id, flow)` with separate revisions, saved choices and first-start/completion events. Invited records pin the account and per-event QA classification. |
| Station → creator publications | `creator_drafts` stores private optimistic drafts; `station_publications` freezes published story/script/cast/coverage snapshots and audience. Publication operations provide exact idempotent receipts. |
| Station + segment → automatic coverage | `station_segment_coverage` freezes the publication association, station-local coverage lineage and first-eligible reporting age. |
| Story → segments | `segments.story_id` references the story; `story_version` identifies the evidence snapshot. Cast, sources, context, development and transcript are frozen in JSON. |
| Reviewed script → private cache | `reviewed_segments` keys exact completed script snapshots by `cache_key`. These rows have no show membership or coverage and are excluded from library/segment reads. Publication promotes them atomically and removes the private cache row. |
| Editions ⇄ segments | `show_segments` records ordered positions. `shows` freezes queue manifests/selection decisions; historical snapshots can retain handoffs. `channel_playout` points to the current production snapshot. |
| Fetch → report versions | `fetch_runs` records configuration/outcome; `fetch_reports` references the exact `(report_id, report_version)` observed. |
| Debugging and processing | `pipeline_events` records stages and reasons; `pipeline_checkpoints` remembers the configuration/evidence change acknowledged by each station. |
| Station + published pair → host segue | `transition_lines` references station/from/to segments and freezes the line or rejection per identity; `transition_audio` references that key and indexes the shared WAV or oversized-audio rejection. Segues do not become story segments or completion history. |
| Listener → preferences | `listener_preferences` stores authenticated/local listener identity, favorites, speed, volume, transition style and a monotonic version; favorites are a JSON list. |
| Listener → player style | `listener_player_styles` keys `listener_id` and stores a non-null `player_style` override. A missing row means `station`. |
| Listener → sessions → segment time | `listener_sessions` keys `(listener_id, session_id)` and optionally references a station; new registrations pin account/test-traffic provenance. `listener_segment_time` references the session and segment, with cumulative measured milliseconds. |
| Listener → daily activity | `listener_activity` keys listener/session/segment/UTC day and stores accepted positive time deltas. `listener_tracking` preserves the one-time tracking start. |
| Exact completion occurrences | `listener_completion_facts` stores stable per-listener completion IDs with immutable station/publication/segment/coverage and accepted account provenance. `listener_history` preserves compatible per-segment history. |
| Feedback and test traffic | `feedback_reports` retains an exact publication anchor, submitter text and revisioned administrator triage. `account_traffic_flags` controls test attribution for future registrations. |
| Provider accounting | `usage_events` and `usage_settings` store attempt reservations, usage outcomes and model prices. Unknown usage or prices remain unknown. |
| System configuration | `system_settings` holds revisioned model/ad policy; `system_settings_revisions` retains accepted administrative mutations with actor and immutable data. Credentials are excluded. |

`sources`, `topics` and `channels` use optimistic configuration versions. `catalog_meta` records the one-time seed/migration. Foreign keys are enabled; imports and edition publication are transactional. Historical sources/casts/transcripts remain snapshots, so a source rename or topic rule edit cannot rewrite what the hosts previously said.

Legacy physical/API names remain `Article`, `Channel` and `Show`; the product vocabulary is **Report**, **Station** and **Queue snapshot** (internally Edition). This compatibility layer avoids an unnecessary recording/API migration.

The separate expands ownership, accounts, preferences, measured activity and completion history. Trusted-local identity and authenticated invited identity are explicit runtime modes. Historical unassigned records are not silently relabeled as authenticated traffic.

Station JSON stores an optional `player_style`; absence or null means no chosen default and resolves to `disc`. It uses the existing channel settings version without a schema change. Listener overrides use the separate `listener_player_styles(listener_id TEXT PRIMARY KEY, player_style TEXT NOT NULL)` table. `Store.Open` creates this table empty without changing any existing table's SQL or rows, satisfying the [additive-empty promotion rule](../deployment.md#upload-and-promotion). Missing override rows resolve to `station`; startup does not backfill them. The existing transition column and its SQL default remain unchanged. Preference reads include the override, and saves write it only when the patch supplies `player_style`, in the same transaction as the existing preference row and version increment. Unrelated saves preserve the override.

## References

- [Source ownership, migration and isolation](../source-isolation.md)
- [Listening and creator onboarding](../onboarding.md)

Station JSON also stores optional `transition_sound`; absence or null resolves to `chime`. Supported values are `chime`, `ident`, `classic` and `host`, saved through the shared settings version. Listener `transition_style` remains in `listener_preferences` with its existing SQL and `cue` column default. Reads interpret stored `cue` as `station`; normal saves accept that legacy alias and persist the normalized choice. Existing `host` remains explicit. No table, index, startup rewrite or backfill is required for transition sounds.
