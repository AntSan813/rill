# Station setup assistant

Start with assistant is an optional creation path. It saves an owner-held private manual station before requesting suggestions. The creator chooses original-only or catalog sources first; catalog creation uses existing permitted topics and sources. Closing the assistant preserves the station. Ordinary station creation remains available.

The owner supplies one purpose or setup question and deliberately requests a concrete proposal: name, description, permitted source/topic selections, allowed formats, preferred explanation depth and duration ceiling. The proposal explains its choices and remains private and editable. Explicit application saves the chosen fields through the existing station validation and versioned `SaveChannel` transaction. It preserves ownership, sharing, cast, source mode and manual publication. No suggestion publishes a story, acquires a link, generates speech or starts listening.

## API

An editable setup proposal can include `brief`, a station remit separate from the public description and limited to 1000 Unicode characters. Applying it shares the optimistic station save; an older proposal that omits it preserves the saved brief. Writing instructions remain a separate owner field under Studio → Brief & writing. Editing and applying a proposal make no provider request.

All endpoints are browser-owner operations; creator machine credentials are excluded.

- `POST /v1/channels/{id}/setup-suggestions`: `request_id`, `settings_version`, `prompt` (nonempty, up to 2,000 characters). Returns an exact operation receipt with `running`, `succeeded` or `failed` status. A successful receipt includes `proposal` and the pinned writer identity.
- `GET /v1/channels/{id}/setup-suggestions`: up to ten latest private receipts, read-only.
- `GET /v1/channels/{id}/setup-suggestions/{suggestion}`: one exact private receipt, read-only.
- `POST /v1/channels/{id}/setup-suggestions/{suggestion}/apply`: pinned `settings_version` and edited `proposal`. Saves settings only; it makes no provider call.

Proposal fields are `name`, `description`, optional `brief`, `source_ids`, `topic_ids`, `allowed_formats`, `preferred_depth`, `max_segment_seconds` and `explanation`. Original-only proposals retain empty source/topic selections. Catalog proposals select exclusively from the supplied enabled catalog and owner's sources and enabled topics. Arbitrary URLs, discovery and acquisition are excluded. Presentation validation uses the existing formats/depth and 60–600 second duration contract. The ceiling does not require sparse stories to fill their allotted duration.

An exact retry returns its original receipt before provider, Stop or concurrency checks. Reusing a request ID with changed inputs returns `setup_request_changed` (409). Failed or interrupted receipts never restart implicitly. Stale station/catalog settings return `settings_changed` (409); malformed requests/proposals return `invalid_setup_request` (422). Existing production admission errors explain exhausted usage limits, Production Stop and concurrency blocks. No failure embeds provider output or diagnostic source content.

## Admission and persistence

The saved station determines the owner payer. Requests use the existing text adapter and bounded production manager, with a five-minute job deadline and a 1,800-token output bound. The exact model adapter, station settings, question, account credential epoch, original admission week or legacy window and authorized source/topic versions are pinned before dispatch. Every generated transport attempt and retry reserves usage in the existing ledger with stage `station_setup`; no separate helper usage limit, funding reset or new billing identity exists.

The usage reservation transaction checks current account/owner capabilities, credential epoch, manual station ownership, settings and source/topic scope before each attempt. A retry cannot move to a replacement funding window. Result persistence and explicit application repeat current account/settings/scope checks transactionally. An admitted result may finish after a funding-window change; free application and authorized cached receipts remain usable under Production Stop. Applying requires a current creator plan but makes no generated attempt.

`station_setup_suggestions` is one additive private receipt table. It freezes the request and configuration separately from its result state. SQLite opening performs schema setup only. The service explicitly changes uncertain `running` receipts to terminal `generation_interrupted` on startup; it never re-dispatches them. Publications, media, exact completions and story identities are unaffected.

Complete SQLite recovery snapshots retain this table. A previous binary can ignore it, but cannot expose or recover the new setup operation. Preserve receipts across rollback or forward repair; do not drop the table or restore older database data to erase uncertain paid work. There is no deployment or hosted rollback claim from local fixtures.

## Verification

Local transport/SQLite fixtures cover exact successful and failed retries, immutable request input, original owner charges, original-only isolation, authorized catalog scope, stale settings/source versions, account epoch fences, changed funding windows, explicit edited application under Stop and startup interruption. Desktop dark and phone light browser fixtures cover private creation, catalog choice, editable suggestions, explicit application, cancellation, declined suggestions, uncertain exact retries and funding blocks with internal page scrolling. Screenshots are fictional local fixtures, not live model-quality evidence.

References: [Creator generation](creator-generation.md), [Production controls](production-controls.md), [Creator publication](creator-publication.md), [Station settings](curation/stations.md), [Deployment and recovery](deployment.md).
