# Listening and creator onboarding

Listening and station creation have independent page-based setup. Progress belongs to the account, survives sign-out and can be resumed on another device. Setup helps people reach an explicit first listen or a saved private draft.

## Experience

| Flow | Entry and steps | Completion |
| --- | --- | --- |
| Listening | First Listen visit: interests, starter stations, explicit Listen. | The browser reports completion after the selected station starts audible story playback. |
| Creation | First Create station: purpose/name/visibility, source selection, hosts, existing station editor and draft workspace. | An owned station and its first saved draft exist. Publication remains a separate action. |

Either flow can come first. Skipping one leaves the other available. Dismissed and completed guidance does not automatically reopen; the relevant page provides resume or edit controls. Empty catalogs and unavailable playback retain navigation and skip controls.

Listening interests select real enabled topic IDs. Starter suggestions include system-owned public stations, ordered by topic overlap, then name and ID. This is a deterministic setup aid; saving interests does not change station scheduling or implement a personalized feed. A source-free manual station is the creator default. Source-backed creation uses the existing eligible-source catalog, and host choices use the active provider's voice catalog.

Free accounts can use listening setup. Creation checks the account's current creation capability, including grant expiry. Progress and saved work remain readable after expiry, and dismissal remains available. Administrator authority does not give a Free account personal creation access through onboarding.

## API

| Route | Contract |
| --- | --- |
| `GET /v1/listeners/{id}/onboarding` | Read-only `{listening, creation, topics, stations, can_create}`. Does not create a progress row. |
| `POST /v1/listeners/{id}/onboarding/{flow}` | `{revision, action, step?, listening?, creation?}`; `flow` is `listening` or `creation`. Returns both current flows and available choices. |

Each flow has its own revision, status, step, choices and first-start/first-completion timestamps. Status is `not_started`, `in_progress`, `dismissed` or `completed`; an untouched flow has revision zero. Actions are `start`, `save`, `dismiss`, `resume` and `complete`. Dismissal sends no choices or step and preserves saved selections. A completed flow can save edited choices without resetting its completion or opening guidance again.

Listening choices contain `topic_ids` and `station_id`. Creation choices contain `purpose`, `name`, `visibility`, `source_mode`, `source_ids`, `topic_ids`, `hosts`, `station_id` and `draft_id`. Step numbers are zero-based: listening uses 0–2; creation uses 0–4. A stale revision returns `409 onboarding_changed`; malformed choices return `400 invalid_onboarding`. Completion retries that would not change already-completed progress are harmless.

The server verifies the authenticated listener mapping, current capability, available topics/sources, host catalog and ownership of saved station/draft references. Completion accepts existing resources; it does not create a station or draft. Reads and progress writes never request dialogue, speech or playback. Invited mutations retain the normal exact-Origin checks, and responses are private/no-store.

## Storage and measurement

The additive `onboarding_progress` table stores one row per listener and flow. Invited rows pin the server-assigned account ID. First start and completion record their own server-assigned QA classification; later flag changes do not rewrite those events. Legacy activity does not manufacture historical onboarding dates. Listening completion is a client observation, not proof of human attention or a payout measure.

The browser merges each flow by revision and cancels stale work across account changes. Saving one flow cannot replace newer progress in the other. Onboarding data is separate from listening history, favorites, station configuration and publication history.

## References

- [Accounts and access](invited-access.md)
- [Creator publication](creator-publication.md)
- [Feedback and insights](feedback-and-insights.md)
- [API](api.md)
