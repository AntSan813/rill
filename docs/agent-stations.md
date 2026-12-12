# Private agent-session stations

The pilot turns reviewed local Codex observations into evolving stories for one private project station. It reuses immutable publications, finite listening, provider admission and cached speech. The collector has permission to submit reports; script and speech production remain separate account-authorized operations.

This is an explicit-identity baseline. A producer supplies work-item and development identities after reviewing the excerpts. It does not infer semantic novelty, independently verify a command result or establish that a feature is complete.

## Setup and authority

An owner opts an empty private, original-only station into `source_mode: agent_session`. Initial opt-in rejects existing creator drafts or publications; a fresh private station preserves authored work elsewhere. Its publication mode becomes automatic. Project identity and harness are fixed; RSS/topic selections stay empty, and the station cannot become public or community-shared. Other creator stations retain manual publication.

| Operation | Authentication | Behavior |
| --- | --- | --- |
| `GET /v1/channels/{id}/agent-source` | Account session with station-management access | Read configuration and collection times. |
| `PUT /v1/channels/{id}/agent-source` | Account session and exact Origin | Opt in or enable/disable using `revision`, `settings_version`, `project_id`, `harness: codex` and `enabled`. Initial source revision is zero. |
| `POST /v1/channels/{id}/agent-source/credential` | Account session and exact Origin | Supply the current source `revision`; return one new token and updated source revision. Replaces the previous token. |
| `POST /v1/channels/{id}/agent-source/revoke` | Account session and exact Origin | Supply the current source `revision`; revoke the credential. |
| `POST /v1/channels/{id}/agent-reports` | Dedicated station Bearer credential only | Atomically ingest one reviewed batch and return its exact receipt. |
| `GET /v1/channels/{id}/agent-reports` | Account session with station-management access | Inspect the latest bounded report list. |
| `GET /v1/channels/{id}/agent-reports/{event}` | Account session with station-management access | Inspect one exact private source report. |

Only the ingestion POST accepts the machine credential. It cannot sign in, read evidence, change settings, invoke other APIs or admit provider work. Only its hash is persisted. Account suspension, capability expiry, source disablement and credential revocation stop unsupported new ingestion or production. Saved authorized publications and cached recordings remain available.

## Reports and receipts

A batch contains `request_id`, `project_id`, `harness`, `collected_at` and an explicit `reports` array. Empty arrays represent completed quiet scans. Limits are 32 reports and 256 KiB per request. Each report identifies its session/event, work item, event time, actor, summary, selected excerpt and evidence references. The `material` boolean is explicit; material reports also require a reviewed `development_id`.

| Evidence | Interpretation |
| --- | --- |
| `agent_claim` | An agent's account of a proposal, change, blocker or completion. “Tests passed” in prose remains a claim. |
| `observed_check` | A collector-supplied command/result receipt, including the check label, integer exit code and scope. It supports only that supplied check. |

Opaque session/event/record locators retain provenance without transmitting local absolute paths. The server never executes a supplied command or resolves a local locator. Host instructions distinguish claims from observed checks and treat excerpts as untrusted source material.

Three hashes serve separate purposes:

| Identity | Compared representation | Guarantee |
| --- | --- | --- |
| Request | SHA-256 of exact HTTP body bytes | Repeating a request ID with identical bytes returns its original receipt; changed bytes conflict. |
| Event | SHA-256 of the normalized full report | An event cannot silently change attribution, text, time or evidence after acceptance. |
| Substantive state | Kind, status, normalized summary and distinct normalized check/exit/scope triples | Receipt locations, formatting, actor labels and scan times alone cannot create a development. |

Receipts pin the station, project, request body hash and exact event set. A collector advances its delivery checkpoint only after verifying that receipt. Timeout retries preserve the same exported bytes. Replaying an accepted request does not renew collection health.

## Story development baseline

Story identity is deterministic from station, project and work-item ID. A nonmaterial report stores evidence but does not create an eligible story. A first material report creates development 1. Later material reports advance the development only when their reviewed development ID is new, their substantive state differs from the current meaningful state and their event time does not precede that state.

Repeated development IDs cannot advance or roll a story back. New identifiers with the same substantive state remain evidence-only. A later reversal can advance coverage with a new development ID and distinct current state. Historical reports and published script/audio pairs remain immutable; the current story retains at most twelve meaningful evidence snapshots for bounded narration.

This baseline catches exact and normalized repetition. Rephrasing may still evade it, and incorrect reviewed identities may merge or split work items. Human labeling and comparison with an hourly recap are required before adding semantic matching or making quality claims.

## Production and listening

Ingestion makes no provider request and does not start the station worker. Only meaningful accepted reports mark reporting as changed. Existing explicit finite-listening preparation or the existing worker for recently active stations can prepare conversations. New work uses the persisted owner payer, live access checks, usage limits and Production Stop. Speech retains the current-plus-one preparation policy.

Selection and related context are restricted to the exact owner and station before ranking. Agent reports do not enter shared RSS acquisition, generic story merging or news memory. A private report link opens the authenticated evidence endpoint.

Fresh developments take the next story boundary; older unheard coverage follows. Quiet scans create no filler. Collection health becomes a visible gap when either the latest receipt or completed scan is more than two hours old, rather than implying no work occurred. Pause, Stop, exact completions and caught-up waiting retain the existing station contract.

## Operation and evaluation

The local collector exposes three deliberate stages: prepare local candidates, export selected/redacted reviewed bytes, and deliver the exact approved digest. No input discovery, live session access or unattended timer is enabled by installing the pilot. The initial adapter recognizes a narrow set of Codex records and rejects ambiguous command/result attribution.

Fixture checks establish deterministic identity, access boundaries and retry behavior. A selected real trace, human claim-support review and measured generation costs establish whether the station is useful. The separate [creator pipeline API foundation](creator-api.md) supports revisioned story documents, supplied transcripts, scoped credentials and manual programming on manual stations without provider calls. Additional harnesses, unattended semantic extraction and broader requested production remain future work.

The pilot's additive tables do not make older application versions compatible with configured stations. After the first agent-source opt-in, rollback requires a version that understands the private source mode and its production/publication guards. A pre-pilot binary is eligible for a tested rollback only while all pilot tables are empty and no station uses that mode.

## References

- [Local collector setup](agent-session-collector.md)
- [Finite listening](finite-listening.md)
- [Source isolation](source-isolation.md)
- [Production controls](production-controls.md)
