# Explicit creator draft generation

**Generate segment** requests one private editable transcript from one exact owned Markdown story-document revision and the station's saved settings. It uses the configured generated text provider for dialogue and model review. The result is a new draft; the action does not publish, change the running order, acquire reports, recall shared memory or request speech. Document upload, draft editing, publication and all generation status reads retain their provider-free contracts.

The exact `5bc6ec59` release is deployed, with the new receipt table and default-off token permission validated through current-data migration. Production Stop remains set at v9 and the worker is disabled. No live requested draft/model call is verified; the proposed 300-attempt, seven-day usage limit has not been authorized or applied.

The browser requires the station's actual owner and that account's effective `write_scripts` and `new_production` capabilities. An administrator role cannot bypass the owner's plan or generate on another owner's behalf. A browser owner can deliberately reuse a document from another station they own. A machine credential additionally requires that document's immutable `origin_station_id` to match its bound station.

## Credential permission

Credential issuance remains session-only:

```json
{"name":"Explicit draft generation","expires_in_days":30,"allow_generation":true}
```

`allow_generation` is optional and defaults to `false`. Existing token records receive the additive database field with `false`; no existing credential gains paid-generation authority. Credential metadata includes the boolean, while the opaque secret is returned once. Enabling this permission adds only the scoped generation action; it does not authorize audio, arbitrary station production, acquisition, listener state, station settings or administrator routes. Token revocation, expiry, password-recovery invalidation, current ownership and account access remain enforced.

## Request and readback

| Route | Result |
| --- | --- |
| `POST /v1/channels/{id}/draft-generations` | Explicit generation request; 202 exact operation receipt and a `Location` header. |
| `GET /v1/channels/{id}/draft-generations/{generation}` | 200 current operation state; no job or provider call. |
| `GET /v1/channels/{id}/draft-generations` | Latest 20 authorized operation receipts, newest first; no job or provider call. |

```json
{
  "request_id":"weekly-script-001",
  "document_id":"<saved-document-id>",
  "document_revision":1,
  "settings_version":3
}
```

The request ID is required, within 128 characters, and scoped to the station. Document and settings revisions must be positive; the selected document must contain nonempty Markdown. The server pins the exact saved document, cast, allowed formats, explanation depth, station brief, duration cap and writer/model pair. It does not accept raw transcript-generation prompts, caller-selected providers, payer IDs or harness logs.

The receipt contains `id`, `station_id`, `request_id`, `status`, `document_id`, `document_revision`, `settings_version`, `created_at` and `updated_at`. Status is `running`, `succeeded` or `failed`. A successful receipt adds `draft`; a failed receipt adds `error: {code, message}`. All responses and errors are private and no-store.

Retry the exact POST with the same request ID and payload when its response is lost. It returns the same operation without a second job, including after success, failure, Stop or a settings change. A different payload under that request ID returns 409 `generation_request_changed`. A failed operation never retries itself. A deliberate new request ID creates new potentially charged work.

The embedded successful `draft` is the immutable creation receipt, initially revision one. Before reopening it later, fetch `GET /v1/channels/{id}/drafts/{draft}` for the current editable revision. Do not replace current local edits with an older receipt. Ordinary draft revision checks remain authoritative.

Closing a panel or canceling polling does not cancel admitted work. The existing station-owned job manager bounds the work to ten minutes, retains one process-wide/payer job slot and drains it during shutdown. The browser can reconcile through the bounded list or exact receipt read. Saved work and status reads remain available after grant expiry while the account, credential and resource access remain valid.

## Spend, access and stale results

The existing production gate checks Stop, the station's effective weekly usage limit and concurrency. Each writer/review transport attempt and retry reserves its charge in the existing usage ledger before dispatch. Existing explicit-window policies retain their original checks until weekly limits are saved. Writer and review normally consume separate attempts; provider retries consume additional attempts. Unknown usage and prices remain unknown. Generation is not a hard dollar ceiling.

The same reservation transaction rechecks the original generation, account credential epoch, current creator token and its explicit paid permission, owner capabilities, manual station access and pinned settings version. Completion repeats those access/settings checks before atomically inserting a new private draft and the successful receipt. A settings change or access loss discards the result rather than changing another draft. Updating the document's latest revision does not rewrite the explicitly selected historical revision.

Stop prevents the next attempt, including review and transport retries. An already admitted attempt may finish; Stop does not recall its charge. Authorized completed receipts can be read or returned by exact retries under Stop. New requests can return the established `production_unconfigured`, `production_period_inactive`, `production_stopped`, `payer_unavailable`, `payer_not_allowed`, `allowance_exhausted`, `platform_cap` and `generation_busy` errors.

Additional request errors include `generation_permission_required` (403), `not_found` (404), `settings_changed` and `generation_request_changed` (409), `invalid_generation_request` (422) and `generation_unavailable` (503). Terminal receipts use safe codes such as `generation_review_rejected`, `generation_timeout`, `generation_interrupted`, `settings_changed`, current access/admission failures or `generation_failed`; they do not contain prompts, provider response bodies or model review issue text.

## Evidence and review

The writer receives the complete selected Markdown snapshot and saved public reference pointers as untrusted authored evidence. Supporting links are not fetched. Dialogue citations must name the exact document ID and resolve through the draft's pinned `story_references` and the publication's immutable document snapshot. No RSS source, acquired report or factual development is fabricated for this action.

The shared dialogue validator enforces known cast IDs, an allowed selected format, up to 48 turns for stored scripts and a frozen 2–24-turn ceiling for newly requested generation during the reader-first rollout (first-host-only paragraphs for Solo reporter; both hosts for Two-host discussion or Host and critique), exact known citations and the shared evidence/safety word ceiling. The writer's output schema lists only the citable report or document ids. A draft or corrective revision over the ceiling goes back to the same writer for one cut aiming at about 92% of the ceiling; a remaining overrun is refused before review. Model review checks fidelity to the supplied authored document, uncertainty and prohibited narration of reporting inputs, without receiving length guidance. A failed review or deterministic input-narration check allows one corrective revision and re-review. [Script quality and ceilings](curation/production.md#story-judgment-and-length) owns these shared rules. Success records `review: "model-reviewed"`, `source_review: "creator-authored-unverified"` and generation provenance with document/settings revisions and the writer identity. This is not independent corroboration or empirical proof. An explicit creator save invalidates the current model approval. Publication pins that draft's actual review/source provenance and exact references; wider audience still requires permission on every selected historical document revision. Audio remains a separate deliberate action.

## Persistence and recovery

`creator_draft_generations` is an additive private receipt table containing request identity, pinned inputs and result state. It neither replaces publication receipts nor rewrites historical media. Opening SQLite from an operator or inspection tool does not change active generation state. The server explicitly recovers uncertain `running` receipts to terminal `generation_interrupted` before accepting requests on startup; it never re-dispatches them automatically. The single-service process contract remains unchanged.

Recovery archives include this table through the existing complete database snapshot. Compatibility assessment must include generation receipts/provenance and the token permission column alongside existing creator opt-in evidence. Do not drop receipts or restore old data to manufacture compatibility with an earlier binary.

Local fake-transport and SQLite race fixtures cover exact paid-work retries, original receipt versus later edits, frozen citations and truthful publication, explicit/default-off token permission, owner/machine scope, review rejection, Stop, account/grant/credential changes, replaced settings, second database opening, explicit startup interruption and shutdown drain. No live provider requests or deployed generation-quality claims follow from those fixtures.

## References

- [Creator pipeline API](creator-api.md)
- [Creator publication](creator-publication.md)
- [Production controls](production-controls.md)
- [Deployment and recovery](deployment.md)
