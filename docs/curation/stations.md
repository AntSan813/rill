# Stations and listening

[Open Rill](http://127.0.0.1:8768) · [Curation overview](README.md).

**Stations** is a searchable directory with topic filters and three collections:

| Collection | Who creates it | Who can discover it |
| --- | --- | --- |
| Public | The system | Everyone |
| My stations | This listener | The owner; everyone if shared |
| Community | Other listeners | Everyone when shared |

An owned shared station stays under **My stations** for its owner and appears under **Community** for other listeners. Community starts empty until someone else shares a station. The system's existing AI Signal is public.

Create a station with a name, description and optional community sharing. Source-backed stations select enabled topics and eligible catalog or owned sources; original-only creator stations retain explicit empty selections. Creation and browsing make no provider request. **Listen now** starts a listener-specific run and prepares its selected conversation when needed. Browsing another station leaves current audio playing.

The owner workspace provides private drafts, authored story context, transcript editing, publication review and exact publication links. Publishing saves an immutable script/story/cast snapshot without generating speech. An owned station’s pencil opens its settings. The editor separates **Overview**, **Hosts**, **Topics & sources**, and **Curation**. Hosts retain stable IDs while names, roles, personalities, voices and delivery are editable. The default pair remains Mara/Sulafat and Jules/Puck. Saved changes affect future conversations, preserving current recordings and historical casts. Station settings share one optimistic version; a conflicting save requires reloading. **Selection rules** also sets one or more allowed generation formats: **Two-host discussion**, **Solo reporter** (the first host), and **Host and critique** (the second host examines supported reasoning and limits). Generation chooses a suitable allowed format. **Explanation depth** offers Auto, Brief, Standard and Deep; the shared evidence/safety word ceiling bounds a complete explanation without a duration target. Sparse evidence remains concise at every depth. Authored transcripts retain the speakers and wording the owner writes.

**Studio → Brief & writing** saves two optional private settings: **Station brief** describes what the station covers and excludes; **Writing instructions** guides length, depth and tone for new scripts. Each accepts up to 1000 Unicode characters. They use the existing channel JSON, shared settings version and metadata save. Omission preserves a field; an empty string clears it. Identical saves retain the version, and stale saves require a reload. The station assistant can propose an editable brief, applied only by the owner. Saves make no provider request and preserve current playback and immutable publications. Ordinary invited listeners do not receive these editorial settings.

A configured story judge uses the brief, or the name, description and topics when the brief is absent. **Admin → Production → AI story judge** defaults on. Turning it off restores existing eligibility and importance rules. Judgments are station-scoped and become available during explicit missing-publication preparation; browsing and selection reads use cached judgments only. [Judgment and writing targets](production.md#story-judgment-and-length).

Topic definitions and catalog sources are operator-managed. Station owners can add their own anonymous public RSS sources, connect them to existing topics and select them alongside catalog sources. Feed URLs, configuration and connections remain private to the owner and operators. Changes to a shared catalog record apply to all stations using it. Credentialed and paid-source integrations remain future work.

A station may save a default `player_style` through its existing metadata save: `cover` (Cover ring), `neon` (Neon faces), `disc` (Disc ring) or `lines` (Lines). The owner or an administrator with existing station access may edit it under the existing plan rules. The style shares the voice/curation settings version and update timestamp; conflicting saves require reloading, and identical saves retain the version. An omitted PATCH field preserves a supported choice, while explicit `null` clears it. New, legacy unchosen and retired stored defaults resolve to Disc ring. Retired or unknown defaults read as unset without changing stored rows or settings versions; normal metadata saves remain valid, and explicit saves of retired IDs are rejected. Authorized listener station responses include a chosen default without exposing owner acquisition settings. A visual-only save does not change production identity, regenerate dialogue, replace playback or rewrite publications and recordings.

A station may also save an optional `transition_sound`: `chime` (Bright chime), `ident` (Station ident), `classic` (Classic chime) or `host` (Host segue). Absence or `null` resolves to Bright chime. It uses the existing JSON settings, metadata PATCH, ownership and plan checks, settings version and update timestamp. Omission preserves the choice; explicit `null` clears it. Identical saves retain the version and stale saves require a reload. Authorized owner and listener station responses include the chosen sound. Saves make no provider request, change no production identity and preserve playback, publications and recordings. A host default uses existing station-owner/platform funding and per-attempt admission; distinct uncached pairs or variants can consume that funding faster.

## How a station gets its stories

One acquisition worker fetches due source–topic connections. A station selects stable source and topic IDs; its producer uses only eligible associated reports, including for related context. Catalog and different owners' reports and story developments remain isolated. Legacy null selections admit eligible catalog and station-owner sources, never another owner's evidence.

Each station has independent settings, producer state, coverage, queues and cost attribution. Every automatic station, including the public primary station, becomes active through explicit listening/preparation and accepted audible listening heartbeats. Worker dialogue requires activity within the preceding 15 minutes; browsing and settings saves do not renew that window. Manual creator stations require explicit publication; source setup does not enable AI drafting or publication. Eligible source acquisition continues while stations are idle; script preparation never voices an entire queue.

The player prepares the active recording plus at most one speculative successor per occurrence. Fresh arrivals take the next boundary, followed by older unheard coverage. A healthy station with no unheard stories shows **We’ll be back** and waits for new coverage while the run remains active. Pause or Stop prevents automatic restart. Cached recordings are shared; standalone history/library playback stops at the selected recording. Late responses from a replaced station cannot install its selection.

The right panel is **Stories**: completed conversations in muted color, the current story, then the upcoming queue. Replay and source access remain available. Playback preferences follow each station's transition default or select Bright chime, Station ident, Classic chime or Host segue. Host mode prepares one brief connecting line with the upcoming cast, shared across listeners; late/unavailable lines fall back to the station's local sound, then Bright chime. [Station listening](queue.md).

## User settings and administration

**Your listening** shows measured listening time, sessions, finished stories, daily activity, time by station, recent completed recordings and favorites; **Preferences** holds saved speed, transitions, player style and volume, and the per-device Lighter visuals switch. **Admin → Pipeline** inspects the pipeline. Each station's **Studio** configures its hosts, sources, selection rules, default player style and transition sound. **Admin → Production** holds production Stop, provider attempts, tokens, cost estimates and model rates. Invited mode requires the server-authenticated administrator role; trusted-local mode gives every visitor administrator access. Owners can inspect their station audience totals. Listeners can report a content, audio or playback problem against an exact publication, and administrators can triage it.

Playback preferences include `player_style`: `station` follows each station's default, or one supported ID selects a specific style. The default is `station`; the resolved style is the listener's explicit choice, then the station default, then Disc ring. The override persists in `listener_player_styles`, keyed by the authenticated account's listener identity in invited mode and the local listener in trusted-local mode. Partial saves preserve other preferences and make no provider request. Listeners without an override follow `station` without rewriting their existing preferences or version. Lighter visuals remains a separate per-device browser preference. Reduced motion changes the chosen style's motion state rather than its identity.

Playback preferences include `transition_style`: `station` follows the station default, or `chime`, `ident`, `classic` or `host` overrides it. Stored and submitted legacy `cue` values resolve to `station`; stored `host` remains explicit. Read-time interpretation preserves the existing schema, rows and preference versions at startup. Only ordinary user saves write preferences. Specific local sounds have click-only previews at the current volume; Host segue previews explain the short spoken line without generating audio. The Each station’s default option has no preview in either the sound or player-style picker.

Listening time uses browser wall time while story audio is actually playing. Pauses, preparation, transitions, seeking, buffering and auditions add no time. Speed changes do not turn skipped media time into listening time. Five-second cumulative heartbeats and final session snapshots are idempotent; retries cannot count the same time twice. A bounded start timestamp preserves measured time when registration arrives late. Daily attribution uses UTC. Sessions span consecutive stories and stop on pause, stop or station change. Extremely long sessions rotate at 47 hours or 190 distinct recordings to bound protocol size.

Only a story reaching its end creates a completion. Exact occurrences retain the station, publication, segment and canonical coverage key independently of measured time. Retrying the same occurrence cannot duplicate it. Deliberate replay adds another occurrence and measured time; the legacy per-segment history remains a compact display. Older completions show **Time not tracked**, and historical minutes are never inferred from a segment’s estimated length. Standalone listening uses an explicit authorized station association; unreliable older mappings remain unknown.

Exact completions persist in a per-account browser outbox before delivery and survive reload. Each occurrence has its own storage record so simultaneous tabs cannot overwrite unrelated completions. Heartbeats retry with bounded backoff, but a browser closing offline can still lose its unsent final audible time; durable offline time tracking remains future work.

## Data map

![Stations and listener records](Stations%20and%20listeners.svg)

Station configuration lives in channel JSON and `channel_topics`. Invited identities use accounts, revocable sessions and account-pinned listening sessions; trusted local identities remain available in local mode. Preferences, measured segment time, daily activity and exact completion facts have separate records. Neither page views nor favorites are listening sessions.

Native audio reads use authenticated cookies in invited mode. Only trusted local mode accepts the prototype listener query/header and administrator header. Cross-device synchronized playout remains future work.

## References

- [Account access](../invited-access.md)
- [Creator publication](../creator-publication.md)
- [Source ownership and isolation](../source-isolation.md)
- [Finite listening](../finite-listening.md)
- [Feedback and owner insights](../feedback-and-insights.md)
