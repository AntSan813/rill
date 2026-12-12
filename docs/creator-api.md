# Creator API

The `/v1` creator API accepts reviewed Markdown story documents and supplied host transcripts for an owned station. It uses the existing immutable publication and finite listening path. Uploading, saving, publishing, reading references and changing the running order make no model or speech request. A supplied transcript retains its wording and the `creator-authored-unreviewed` review status.

The foundation and explicit generation API are deployed as `5bc6ec59`. Production Stop remains set, and no live requested draft/model call has been verified.

The initial integration supports manual creator stations. Raw session logs, arbitrary code execution, raw audio upload, automatic transcript extraction and automatic multi-story writing are outside this contract.

## Owner workspace

Open an owned manual station, select **Studio**, then **Pipeline** to issue or revoke credentials and manage its running order. Credentials require an invited account. A newly issued secret is visible once; copy it explicitly before hiding or leaving the panel. The browser does not persist it in local storage or place it in a URL.

The draft editor's **Choose stories** control selects exact revisions from the owner's library. **Generate segment** opens the story library, including a title/Markdown editor, and explicitly requests a new private draft from one saved story. The API supports the same document and generation operations. Later story edits do not silently upgrade a draft's selected revision. Published reference cards show the saved Markdown, and transcript citations open the corresponding card. Raw HTML and automatic image loading are disabled; external links require HTTP(S).

Requested generation uses the saved cast and shared evidence/safety word ceiling, then returns an editable draft for review. Publication and queue changes remain separate actions. [Creator generation](creator-generation.md) defines the bounded job, exact retries, review provenance and admission checks.

Running-order changes preserve the current segment. A lost response retains the same operation ID for **Retry change**; a revision conflict requires reloading the latest order. A read-only reload can inspect state without discarding an uncertain retry. These controls request no dialogue or speech.

## Access and credentials

Invited mode requires the application's configured exact HTTPS origin. A station owner uses their browser session to issue a credential. Session mutations retain the existing origin check. Machine requests use one `Authorization: Bearer …` header; tokens in query parameters are rejected. Credentials are stored as hashes and returned in plaintext once during issuance.

| Session-only operation | Request | Response |
| --- | --- | --- |
| `GET /v1/channels/{station}/creator-tokens` | No body | Up to 100 credential metadata records |
| `POST /v1/channels/{station}/creator-tokens` | `name`, optional `expires_in_days`, optional `allow_generation` (default `false`) | `201`, with `credential` metadata and one-time `token` |
| `POST /v1/channels/{station}/creator-tokens/{credential}/revoke` | `revision` | Revoked metadata; exact retry is idempotent |

A credential name has 1–80 characters. The default lifetime is 30 days; supported lifetimes are 1–90 days. At most five current active credentials exist per station. Metadata contains `id`, `station_id`, `name`, `revision`, `status`, `created_at`, `expires_at`, `allow_generation` and optional `revoked_at`; it contains no secret, hash or account identity. Status is `active`, `expired`, `revoked` or `invalidated`, computed against current account credentials and server time. Credentials invalidated by account recovery no longer consume an active slot.

Generation permission requires explicit opt-in during issuance. Existing credentials and omitted values remain provider-free. An opted-in credential can request a draft only while the owner's current plan and usage limit permit it; the permission grants no speech or automatic publication capability.

Issuance has no recoverable secret receipt. If the issuance response is lost, reload the metadata, revoke the orphan credential and issue a replacement deliberately. Do not automatically repeat issuance. The browser's credential display should be temporary and clear when the owner changes account or station.

Each machine request rechecks the credential, current account state, station ownership and applicable plan capability. An administrator-owned credential receives the same narrow creator permissions. Administrators cannot issue credentials for another owner's station. Account suspension, token revocation or token expiry blocks every machine request. Account credential recovery also invalidates prior machine credentials. Grant expiry leaves saved work readable but blocks new document/draft writes, publication and running-order changes when the effective plan lacks Creator capability.

The finite machine allowlist is:

| Resource | Permitted operations |
| --- | --- |
| `/v1/channels/{station}` | `GET` saved cast, station mode and settings revision |
| `/v1/channels/{station}/story-documents` | `GET`, `POST` |
| `/v1/channels/{station}/story-documents/{document}` | `GET`, `PATCH` |
| `/v1/channels/{station}/story-documents/{document}/revisions/{revision}` | `GET` |
| `/v1/channels/{station}/drafts` | `GET`, `POST` |
| `/v1/channels/{station}/drafts/{draft}` | `GET`, `PATCH` |
| `/v1/channels/{station}/drafts/{draft}/publish` | `POST` |
| `/v1/channels/{station}/draft-generations` | `GET`; `POST` only with `allow_generation` |
| `/v1/channels/{station}/draft-generations/{generation}` | `GET` |
| `/v1/channels/{station}/publications` | `GET` |
| `/v1/channels/{station}/publications/{publication}` | `GET` |
| `/v1/channels/{station}/programming` | `GET`, `PATCH` |

`HEAD` has the corresponding read scope. An Authorization header on another route is rejected even if the request also carries a valid browser session. A creator credential has no account administration, source-ingestion, station-editing, listener-history, completion or audition capability. Requested draft generation is its only optional paid-production action. The separate agent-session pilot retains its own ingestion credential.

## Story documents

Documents remain account-owned. The server fixes `origin_station_id` at creation. A station credential can create, list, read, update and attach only documents whose origin is that station. A signed-in owner can deliberately reuse a document across their owned stations; that does not broaden either station's machine credential. Private work from another account remains inaccessible.

Create a document with `POST /v1/channels/{station}/story-documents`:

```json
{
  "external_id": "feature-a",
  "request_id": "feature-a-create-1",
  "content": {
    "title": "Feature A",
    "markdown": "# Feature A\n\nA reviewed explanation of the feature.",
    "references": [],
    "categories": ["Technology"],
    "audience": "private"
  }
}
```

The response supplies a stable document `id` and `revision: 1`. A second independent document uses a different `external_id` and `request_id`. External identities are unique within the owner library. Client identities and request IDs are bounded to 128 characters without surrounding whitespace or control characters.

The document title is bounded to 500 characters, Markdown to 24,000 characters, public supporting references to 16 and categories to 16. An optional `source_identifier` describes the creator's upstream reference without sharing internal pipeline metadata with listeners. The default audience is `private`; `community` permits deliberate sharing in an eligible publication. A public reference requires a title and an absolute HTTP(S) URL without embedded credentials or known credential query fields. URL validation makes no network request and does not establish factual support or public reachability.

Update with `PATCH /v1/channels/{station}/story-documents/{document}`:

```json
{
  "revision": 1,
  "request_id": "feature-a-save-2",
  "content": {
    "title": "Feature A",
    "markdown": "# Feature A\n\nA later reviewed explanation.",
    "references": [],
    "categories": ["Technology"],
    "audience": "private"
  }
}
```

The expected revision prevents overwriting another edit. Updates create immutable revisions; `/revisions/1` still returns the first revision. An exact operation retry returns its original revision rather than the newest document. A duplicate external identity or stale revision is a conflict, not an implicit upsert.

## Supplied transcript and immutable publication

Read the station first to obtain its current `settings_version` and host IDs. Create a transcript draft with `POST /v1/channels/{station}/drafts`:

```json
{
  "external_id": "weekly-discussion",
  "request_id": "weekly-discussion-create-1",
  "content": {
    "title": "This week's feature discussion",
    "context": "The creator's reviewed context for this conversation.",
    "references": [],
    "story_references": [
      {"document_id": "DOCUMENT_A_ID", "revision": 1},
      {"document_id": "DOCUMENT_B_ID", "revision": 1}
    ],
    "turns": [
      {"host_id": "mara", "kind": "commentary", "text": "Here are the choices behind these two features.", "source_ids": []},
      {"host_id": "jules", "kind": "question", "text": "What should listeners understand about their tradeoffs?", "source_ids": []}
    ]
  }
}
```

Use the actual saved cast's IDs. `external_id` and `request_id` are required for machine draft creation. Machine draft saves use `PATCH /drafts/{draft}` with `revision`, `request_id` and the complete `content`. Session authoring remains compatible with the ordinary draft editor. References pin document IDs and positive revision numbers; the combined selected/copied story reference list is limited to 16.

Publishing uses `POST /v1/channels/{station}/drafts/{draft}/publish`:

```json
{
  "revision": 1,
  "settings_version": 1,
  "request_id": "weekly-discussion-publish-1",
  "change_kind": "style",
  "audience": "private"
}
```

Use the returned draft revision and the saved station settings revision. Publication validates the station's cast, transcript structure, exact references, audience and shared script safety ceiling. It atomically freezes script, cast, story-reference snapshots and actual review status. A style revision retains equivalent coverage and editorial age. Declared corrections follow the existing pending-correction contract. See [Creator publication](creator-publication.md).

Private references cannot widen to a community publication. Intentionally shared historical snapshots remain available under their publication's access rules even if the latest document becomes private. Copying an authorized transcript retains its frozen reference evidence and audience; it does not grant access to the mutable source library. Machine reads, edits and retries still enforce their station's origin scope on copied references.

`GET /publications/{publication}` returns the exact publication and segment. `story_references` contains the pinned document ID/revision, title, Markdown, public supporting references, categories and revision dates. Listener-facing snapshots omit owner identity, origin station, external identity and upstream source identifier. Editing either source document after publication changes neither spoken wording nor the published reference snapshots and does not automatically rewrite the supplied transcript.

## Running order and listening

`GET /v1/channels/{station}/programming` returns `{station_id, revision, entries}`. A new station has revision zero. Each entry records a stable `id`, exact `publication_id`, `position` and `included` membership flag.

Enqueue with `PATCH /programming`:

```json
{
  "request_id": "weekly-enqueue-1",
  "expected_revision": 0,
  "action": "enqueue",
  "publication_id": "PUBLICATION_ID"
}
```

`remove` uses the same exact-publication field. `reorder` supplies every included `entry_id` exactly once in `entry_ids`, with no `publication_id`. Preserve one request ID and payload across a lost-response retry. Entries affect future membership and ordering within the established listening priority classes. They do not withdraw a publication, renew freshness, interrupt active audio, mark a segment completed or invoke voices. Unprogrammed eligible publications retain ordinary station behavior; an exact removed publication has a membership tombstone.

Ordinary authorized listeners request audio through finite listening. Voice preparation remains bounded to the active segment and at most one speculative successor per occurrence. Completing a segment records only that exact segment/publication coverage. Linking the same document from another independently published segment does not suppress that segment. Opening documents and partial playback do not create a completion. See [Finite listening](finite-listening.md).

## Retries and errors

JSON requests accept one object and known fields within the existing 2 MiB body ceiling; content-specific limits also apply. Request identity is bound to the normalized operation, resource and payload. Never reuse a request ID for a different operation. Retrying a successful older operation returns its exact original receipt and does not roll the latest revision backward.

| HTTP | Error | Client action |
| --- | --- | --- |
| `400` | `query_credential_rejected`, `creator_request_id_required`, `invalid_json`, `invalid_station_programming` | Correct authentication transport, identity or payload |
| `401` | `creator_credential_required` | Issue a current credential through the owner session |
| `403` | `creator_credential_scope` | Use the credential's exact station and origin documents |
| `403` | `generation_permission_required` | Deliberately issue a credential with generation permission |
| `403` | `plan_required` | Saved work remains readable; current capability is required for the mutation |
| `404` | `not_found` | Resource is missing or unavailable to this owner |
| `409` | `story_document_changed`, `draft_changed`, `settings_changed`, `station_programming_changed`, `creator_token_changed` | Keep local changes and reload the current revision deliberately |
| `409` | `story_document_request_changed`, `draft_request_changed`, `publication_request_changed`, `station_programming_request_changed` | Retry the exact original operation or use a new request ID |
| `409` | `creator_token_limit` | Revoke a current credential before issuing another |
| `422` | `invalid_creator_content`, `invalid_creator_token` | Correct bounded content, audience, cast or credential metadata |

Errors use the existing `{error, message}` envelope with a diagnostic `request_id` when available. Diagnostic logs retain route/status metadata, never credentials, supplied content, prompts or response bodies. These operations establish deterministic storage, access and publication behavior; they do not establish transcript accuracy, semantic matching or generated voice quality.
