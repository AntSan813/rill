# Architecture

Rill is a Go/SQLite server with a React/TypeScript/shadcn frontend, explicit trusted-local and invited-account modes. The first station covers AI and technology; provider selection is configurable. [Product direction](product.md) · [Code map](development.md).

Station listening is finite and listener-specific: arrivals and fresh coverage precede older unheard stories; an exhausted healthy station waits for new reporting. Exact heard coverage determines eligibility, and listener scores omit the producer's station-coverage mode term so preparation preserves the next story's priority. Immutable publications and recordings remain shared. All automatic stations, including public stations, go idle after 15 minutes without listening; eligible source acquisition continues. The separate design lab contains silent design fixtures and makes no API/provider requests.

Invited access provides invitation-created accounts, email/password sign-in, opaque sessions and server authorization while preserving trusted local mode. Timed grants resolve product capabilities separately from roles and resource permissions. Production attempt controls add pre-dispatch reservations, explicit station payers and a persisted stop switch. They bound attempts and single-process concurrency; commercial quotas, strict dollar admission and deployed beta readiness remain separate work.

## Components

| Component | Responsibility |
| --- | --- |
| Acquisition / feeds | Dispatch due source–topic connections through a kind registry; connectors share fetch results and read-only previews. RSS/Atom, Website and Bluesky are installed, with guarded feed-first discovery, bounded listing/post extraction and a shared post-fetch article enricher. Optional inspector/searcher interfaces keep discovery and account search on the registry. Website alone obeys cached robots.txt and retains immutable page metadata/first-seen state in `website_links`. Bluesky reads one public account by permanent DID, emitting post reports whose linked article can join existing same-scope evidence without a model or development. Fetch each source once per due batch and retain dated reports and optional permitted article-text captures. |
| Curation / store | Isolate catalog/owner evidence, classify reports, group events within acquisition scope, distinguish revisions from developments and preserve history transactionally. |
| Producer / memory | Scope stories and related context by station, select/order developments, write both host roles and review source grounding. |
| Creator publication | Save private optimistic drafts and publish exact script/story/cast snapshots without requesting providers; keep authored material out of shared acquisition and memory. |
| Requested creator generation | Pin one owned story revision and saved cast, share bounded text generation/review, and atomically save a new private draft with an exact operation receipt. |
| Providers | Implement text, speech, catalog and usage interfaces; credentials and vendor envelopes stay server-side. |
| Audio manager | Share bounded server-owned recording jobs and persistent WAV and Opus/MP4 caches across listeners. |
| HTTP API | Expose station, editorial, listener and cache contracts; Go serves the built frontend at the API origin. |
| Account access | Resolve invited principals from opaque server sessions, enforce live owner/listener/admin rules and keep prototype identities limited to local mode. |
| Onboarding | Persist independent listening/creation progress with pure transitions, live capability checks and explicit playback/draft completion. |
| Production admission | Reserve each provider transport attempt in the existing usage ledger, enforce station/Shared weekly usage limits and Stop, and bound jobs/attempts in one service process. Existing explicit-window policies remain active until weekly limits are saved. |
| System settings | Persist administrator model and advertising policies with revisions and audits; capture immutable provider adapters for each new job. |
| Persistent player | Pin the active publication, maintain a finite listener selection, prepare one successor per occurrence and adopt incoming reporting at boundaries. |
| Listener tracking / usage | Keep audible story time and completion separate from provider-attempt accounting. |
| Feedback / analytics | Anchor reports to exact publications; aggregate owner trends and system activity from existing records with explicit UTC periods, QA classification and attribution gaps. |

The curation guides own the detailed [model](curation/model.md), [schema](curation/schema.md), [schedules](curation/scheduling.md), [production](curation/production.md) and [queue](curation/queue.md). Six native diagrams have portable SVG/PNG previews.

## Provider boundaries

- `TextProvider.GenerateJSON` accepts instructions, payload and schema. Gemini, OpenAI Responses and compatible Chat Completions adapters own transport and decoding; editorial code validates the result.
- `SpeechProvider.Synthesize` returns normalized PCM. Optional `DialogueSpeechProvider` voices a complete cast conversation; Gemini uses that path. Provider WAV containers are validated as PCM. Recording readers support legacy WAV and Opus in MP4; new 24/48 kHz recordings use 32 kbps mono VBR Opus when the Release B writer switch is enabled. A single encode slot bounds CPU work. Duration and voice-map timing retain the original PCM sample timeline; MP4 edit lists trim encoder delay and padding. Existing WAVs are immutable. See [recording rollout](deployment.md#opus-recording-rollout).
- Optional `VoiceProvider` supplies the catalog; the UI consumes voice IDs without vendor-specific code.
- Optional `UsageReporter` records each HTTP attempt. Missing tracking/prices stay unknown; domain services provide station/resource/stage attribution.
- `MemoryProvider.Recall` returns bounded dated source-linked context. Current recall uses local stories; product Hindsight integration is future work and separate from coding-agent memory.

The registry selects text and speech independently, resolving defaults after provider choice. Environment defaults seed persisted selections; the runtime publishes immutable adapter pairs after revision-checked administrator saves. An admitted job retains its pair through dialogue/review, speech turns and retries. Exact historical recording identities remain available after switching. `.env` never overrides process variables; `-check-config` validates the environment locally without database access or provider calls. Source documents are prompt data. [Provider setup](providers.md) · [System settings](system-settings.md) · [Cost accounting](curation/usage.md).

Configured transport retries permit at most three attempts. Overload/rate-limit responses (503/429) wait 10–20 then 20–40 seconds with exponential equal jitter, honoring longer `Retry-After` values without exceeding a one-minute total wait budget or the job deadline. A wait that cannot fit is declined rather than shortened. Each dispatched attempt still requires its own admission reservation. [Production and retry policy](curation/production.md).

## Runtime and persistence

Sources are either shared operator catalog records or creator-owned configurations; topic definitions remain shared. Reports and story development are isolated by acquisition scope. Stations retain ownership/sharing, independent casts, topic/source scope, producer state and current queue pointers. Creating/browsing/editing stations never generates audio or activates paid production. One worker refreshes due acquisition; every automatic station requires the same 15-minute listening window to prepare changed scripts. Explicit preparation and accepted audible activity renew it. Unchanged successful cycles and pure corroboration do not regenerate dialogue. Finished reviewed scripts persist privately before publication. Individual write/review failures leave those stories pending while successful conversations publish atomically; interruption or failed publication retains private work and existing published content.

New invited creator stations use manual publication and explicit original-only or source-backed selection. Creator drafts support blank originals and editing authorized published transcripts. Publication is atomic, pins audience and review state, and leaves the active queue unchanged. Later explicit listening assembles eligible immutable publications. Original-only stations keep empty source/topic arrays; authored stories never enter RSS grouping or automatic memory. Adding an owned source does not enable automatic AI drafting or publication.

Creator story documents are account-owned reference material with immutable revisions, separate from the primary stories used for reporting and coverage. Maintainer publications freeze their referenced revisions. Station-scoped machine credentials can maintain those documents and submit scripts through the existing draft/publication service without acquiring generation or administrator permissions. Manual programming stores exact-publication inclusion and order overrides; finite selection applies them within existing priority classes while preserving active playback and heard history.

Imports and publication are atomic. Optimistic settings versions prevent stale saves; a generation run freezes its cast/configuration and rejects obsolete publication. Evidence, story revisions, transcripts, casts, selection decisions and recording times remain immutable. A queue snapshot (`Show` in the legacy API) is an internal record, rather than the end of the listening session. Dialogue reuse excludes replay mode; selection-only changes can retain complete conversations.

Active listening generates the current story plus at most one speculative successor per playback occurrence. Read-only selection shares the producer's eligibility and scoring path; explicit preparation creates an exact publication without replacing shared playout. Concurrent listeners share recording jobs; caller cancellation stops waiting while requested work can finish into cache under bounded deadlines and shutdown cancellation. Optional contextual segues have separate pair/cast/provider caches and two finite variants. Cached recordings survive provider changes through pinned URLs. Missing/late segues use a local cue without delaying the next story.

Go serves the built app and API together; Vite proxies API calls in development. The viewport shell stays fixed and inner panels scroll. The player remains mounted across views; run tokens/abort controllers suppress stale callbacks after pause, station change or replacement. New reporting joins between conversations. Browser reads poll existing data only. Each browser currently has its own playhead.

A pathless page layout forwards the shell's outlet context and catches page render errors inside the shell, preserving navigation and active playback. A separate root error boundary supplies a full-page fallback for shell failures. Failed dynamic imports and Vite stylesheet preloads after a build replacement use one document-reload recovery path: idle pages reload automatically once, while playing audio keeps the update notice visible until an explicit reload. A tab-scoped session-storage timestamp blocks another automatic attempt for 60 seconds; unavailable storage also leaves recovery manual. Other page errors offer Reload and Back to listening without displaying raw error text. React.lazy retains rejected imports, so document reload is required to retry them.

Listener time uses actual audible story wall time, excluding preparation, transitions, seeking, buffering and auditions. Idempotent cumulative snapshots and completion records are independent; old history retains unknown minutes. Exact completion occurrences use a durable per-account browser outbox and immutable station coverage. Legacy segment-only history does not retroactively suppress a guessed station development. Local actor headers and the native audio query remain prototype conventions. Invited mode uses account cookies for API and native audio requests and revalidates authorized publication/station access even on cached reads. Legacy identities/history are unclaimed until an operator explicitly verifies a mapping.

Transient provider failures have bounded retries and production cooldowns while source checks continue. Errors remain visible; fixtures/preview scripts never silently replace failed real dialogue or speech. Usage events snapshot model/endpoint rates and reported tokens, preserving retries and possibly billed cancellations without storing credentials, prompts or response bodies.

Request diagnostics attach a server-generated reference to API responses and retain route templates, status and typed failure codes without request bodies or raw URLs. Production mode writes structured JSON to stderr. Host collection and deployed log access remain part of the Google Cloud rollout.

## Current limits

One server and persistent local audio storage provide job/cache coordination; multiple instances need shared storage and coordination. Source grouping/development detection is heuristic, summaries are excerpts, and the grounding review is a model check. Shared and owned evidence can describe the same event in distinct scoped stories; cross-scope semantic merging is deferred. Richer evidence, credentialed connectors, private guest explanations, strict monetary admission and paid subscriptions remain future work. Deployed HTTPS/recovery and real-device checks remain release gates. Fixture verification does not establish editorial quality or natural generated speech.

## References

- [Source ownership and isolation](source-isolation.md)
- [Fuller source evidence](fuller-evidence.md)
- [Private agent-session stations](agent-stations.md)
- [Accounts and access](invited-access.md)
- [Listening and creator onboarding](onboarding.md)
- [Production controls](production-controls.md)
- [Production models and advertising settings](system-settings.md)
- [Creator publication](creator-publication.md)
- [Creator pipeline API](creator-api.md)
- [Requested creator generation](creator-generation.md)
- [Finite listening](finite-listening.md)
- [Station boundaries](curation/queue.md)
- [Recording lifecycle](curation/playback.md)
- [Stations and listening](curation/stations.md)
- [Feedback and insights](feedback-and-insights.md)
- [API](api.md)
