# Creator publication

The creator workspace supports **Write a segment** and **Edit a published transcript**. Blank originals and copies of exact authorized transcripts become private drafts. Draft reads, saves and publication request no provider or audio generation.

New invited stations use `publication_mode: "manual"` and an explicit `source_mode: "original_only" | "catalog"`. Existing stations and default local creation retain automatic behavior; local creation can explicitly select an original-only manual station. Original-only creation passes `source_ids: []` and `topic_ids: []`; these arrays stay empty through persistence and eligibility. Catalog stations select operator-managed source templates and topics; owners can also connect their own anonymous public RSS feeds. Connecting a source does not enable automatic drafting or publication.

## HTTP contract

All routes below are under `/v1/channels/{station_id}`. Draft routes require the station owner (or an administrator); listener-readable publication routes enforce both the pinned audience and current station sharing. Account IDs never become public author attribution.

| Method/path | Body or response |
| --- | --- |
| `GET /drafts` | Array of private draft objects. |
| `POST /drafts` | `{ "from_segment_id"?: "...", "content"?: Content }`; creates a blank original or copies an authorized exact immutable transcript/evidence snapshot. Returns draft, HTTP 201. |
| `GET /drafts/{draft_id}` | Private draft. |
| `PATCH /drafts/{draft_id}` | `{ "revision": N, "content": Content }`; returns saved draft with incremented revision. HTTP 409 `draft_changed` preserves server data; client keeps its unsaved local text and offers deliberate reload. |
| `POST /drafts/{draft_id}/publish` | `{ "revision": N, "settings_version": N, "request_id": "client-generated-id", "change_kind": "style" | "treatment" | "correction", "audience"?: "private" | "community" }`; returns `{ "publication": Publication, "segment": Segment }`. Default audience is the current station visibility. |
| `GET /publications` | Array of authorized publication objects. Includes readable superseded history; withdrawn history is owner/admin only. |
| `GET /publications/{publication_id}` | `{ "publication": Publication, "segment": Segment }`, including exact immutable story context and evidence. |
| `POST /publications/{publication_id}/withdraw` | `{}`; removes future listener availability. Returns publication. |

`Content` is `{ "title": "...", "context": "...", "references": [{ "title": "...", "url": "https://..." }], "turns": [{ "host_id": "mara", "text": "...", "kind": "commentary" | "question" | "fact", "source_ids": [] }] }`. Saved references receive server-owned stable `id` values; sent IDs are ignored. Originals may have no references or factual citations. Reference URLs use absolute HTTP(S) syntax without userinfo. Ordinary article-ID queries and fragments are retained intact. A narrow credential-query guard rejects names such as `access_token`, `api_key`, `password`, `signature` and `X-Amz-Credential`; it does not prove public reachability or absence of other embedded secrets. References are never fetched. Copied generated evidence retains its exact authorized URLs and bodies, not connector configuration or the mutable current report body.

A draft has `id`, `station_id`, `revision`, `origin: "creator" | "reported"`, `story_id`, optional `from_segment_id` and server-pinned `source_coverage`, `story_snapshot`, `evidence`, `content`, `source_review`, `review`, `created_at`, `updated_at`. `source_coverage` describes the exact authorized source station/segment association; the request cannot set or edit it. The draft response includes computed read-only `word_ceiling` and `turn_ceiling` values used by the creator workspace. Incomplete text can be saved. Publication requires a title, 2–48 nonempty turns from the configured cast, valid citation IDs and the shared 1,500-word safety ceiling (ten minutes at 150 words/minute; actual speech varies). One configured host may deliver every turn. New publication pins the current cast/settings version; stale settings or draft revisions return 409.

Creator-written/edited text remains `creator-authored-unreviewed` / `creator-edited-unreviewed`. A copied segment's earlier review is retained separately as `source_review`; it is not approval of the edited text. Fixture/preview provenance remains visible. Publication itself produces no speech; listening can therefore show Preparing.

## Revisioned story references

Maintainer drafts can attach `content.story_references: [{ "document_id": "...", "revision": 1 }]`. Each entry pins one exact revision of an account-owned Markdown story document. The server resolves these references during publication and freezes their title, Markdown, external reference links, categories and revision timestamps on both the publication and segment. Internal ownership, pipeline identifiers and routing metadata are excluded from these snapshots.

A published snapshot remains readable with its authorized segment after the editable document changes. Community publication requires community permission on every pinned document revision. Reading or completing a segment does not mark any referenced document heard. References do not change its primary story, coverage identity, eligibility age or automatic repeat suppression. Automatic production retains a single lead story.

Copying an authorized transcript preserves its frozen references in server-owned `copied_story_references`, together with `copied_reference_audience`. The copy grants no access to another owner's editable library. A private reference cannot be widened merely by copying its transcript. An explicitly selected owner-library revision can replace a copied snapshot of the same document; other copied snapshots remain intact. The combined reference list contains at most 16 distinct documents. Host turns can cite a document ID and resolve it to the corresponding frozen reading material.

The creator pipeline API defines document revisions, exact retry receipts and station-bound credentials. Browser owners can deliberately reuse their own documents across stations; a machine credential is restricted to documents originating in its assigned station, including copied references and saved operation responses.

## Publication and coverage

The immutable `Publication` includes `id`, exact `segment_id`, `station_id`, `story_id`, `draft_id`, `script_revision`, `settings_version`, `predecessor_id`, `origin`, `author_kind`, public `author_handle`, `audience`, review state, `change_kind`, pinned `development`, `treatment_epoch`, `correction_epoch`, inherited `first_eligible_at`, `published_at`, exact `story` snapshot and `hosts`. `superseded_at` and `withdrawn_at` are separate availability metadata; they do not rewrite the transcript/story/cast.

Coverage is `(station_id, story_id, development, treatment_epoch, correction_epoch)`. Publication `development` and the story/segment development fields retain the exact global factual provenance. Optional `coverage_development` supplies the station-local heard development when a same-station automatic transcript becomes manual; absent that field, existing publications continue to use their saved `development`. For example, global development 87 can be station coverage 1. A style copy preserves that station coverage and its eligibility time without changing global provenance. A current creator predecessor controls style and treatment inheritance, so copying an older source cannot roll its treatment backwards. A copy into another station starts an independent lineage.

Exact publication and segment IDs remain completion evidence; neither is replaced by the derived coverage key. Initial epoch values are zero. A style/context publication retains both coverage and correction metadata. A distinct authored treatment advances treatment epoch while retaining news age and factual development. An owner-declared correction retains coverage and records `correction_review: "pending"` with `correction_requested_at`; reviewed correction resurfacing is deferred. Creator declarations cannot become verified news or create breaking status.

One current publication per station/story is enforced by a partial unique index. Supersede the predecessor first and insert its replacement in one transaction. `(station_id, request_id)` records the payload hash and completed publication: a retry returns that exact result before checking stale draft/settings/development, including after another publication supersedes it; a different payload with the same key returns 409. Originals create real creator-origin stories without synthetic source/report rows. They are excluded from shared acquisition grouping and automatic station production.

Publication creates a historical one-segment Show association atomically, without changing `channel_playout`. Explicit manual listening builds a batch from current eligible publications without generating dialogue/memory/audio. Preview and production share one eligibility predicate and the existing age horizon; styles and treatments inherit the original eligibility time. Publishing an old reported treatment does not renew its age, so it may remain outside the station's current queue horizon while its authorized story/transcript page remains readable. Originals anchor age at their first publication and later style/treatment changes inherit it. Existing active-plus-one audio preparation stays unchanged. Every show/bridge/segue/assembled audio request checks its members' current publication access, so an accessible station cannot reveal a private or withdrawn member through a manifest or cached recording.

Exact publication coverage supports persistent station-scoped completions through the finite listening API. Historical shows, transcripts and audio remain immutable. Legacy segment-only completions retain unknown station attribution. Subsequent access can be revoked; already downloaded/buffered audio cannot be recalled.

## Frontend workspace

Owners of manual stations have a **Studio** tab with private drafts and published segments. The editor supports a title, authored story context, reference links and host turns using the configured cast. Incomplete drafts can be saved. A **turn track** above the host turns lays out every turn in two lanes, one per host, sized by estimated speaking time at 150 words a minute and labeled as an estimate. For a copy of a published transcript, it hatches turns edited since publication, marks turns whose host changed and outlines the turn being edited. A conflicting save keeps local text and offers a download or deliberate replacement with the saved draft. Original-only stations retain empty source/topic selections and publish creator-authored stories; catalog stations can copy authorized reported transcripts. Owners can select catalog templates and manage their own RSS sources; shared connector edits require administrator authority. Source setup does not enable automatic AI drafting or publishing.

**Review & publish** shows the saved cast, audience and type of change, with the published transcript's turn track above the draft's on one time scale and the number of turns changed. Publishing saves the transcript without requesting speech. The read view preserves that saved version's context, references, evidence and host turns, with creator review and **Original transcript** provenance shown separately. Its turn track uses the measured voice map when that version's recording has already played in the same browser session, and otherwise an estimate from word count; reading it makes no recording or voice-map request. **Play segment** deliberately starts standalone listening and can prepare its missing recording. The inherited age window still controls station eligibility, so publication does not promise the next position in a station queue.

Station links use `?station=<id>`; exact publication links add `&publication=<id>`. Sign-in preserves these links and opens only the requested authorized version. Missing, private or invalid links show an unavailable state. Reading a link never starts playback or prepares a recording. **Copy link** provides a selectable fallback when the clipboard is unavailable; sharing a link does not change its audience.

**Choose stories** attaches exact revisions from the owner's API-managed story library. Copied references retain their published snapshots. The publication reader and player reference panel display saved Markdown and support in-page transcript citations. **Pipeline** provides invited-account credential controls and a manual running order; changes apply to subsequent selections within existing priority classes.

The complete 89-test browser suite passed, followed by a 27-test creator/station regression and the 18-test creator suite with local HTTP request-ID fallback exercised through save and publication. Fixtures cover blank and copied drafts, revision/settings conflicts, retained local text, publication retries, account switching, source/review boundaries, audience enforcement, exact shared links and deliberate recording preparation. Eight captures show desktop light appearance at 1440 × 900 and mobile dark appearance at 390 × 844, with no document overflow or JavaScript page errors, reachable controls above the action footers and a fully visible publication heading after publish. The production build passed.

These checks use fictional text, silent WAV fixtures and local HTTP cookie emulation. They do not establish deployed Secure-cookie behavior over HTTPS, physical iOS/Android playback, lock-screen/background recovery or generated voice quality. No paid provider requests were made.

## Related documents

- [Creator pipeline API](creator-api.md)
- [Invited account access](invited-access.md)
- [Production controls](production-controls.md)
- [Finite listening API](finite-listening.md)
- [Feedback and owner insights](feedback-and-insights.md)
