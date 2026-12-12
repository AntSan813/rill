# Bluesky account acquisition

Bluesky is a source kind behind the existing acquisition registry, guarded feed client and post-fetch article enricher. It requires no credentials. `Source.URL` is exactly `https://bsky.app/profile/<did>`; the DID fixes account identity across handle changes. Optional `bluesky:{handle}` is private display configuration. A public Bluesky source without that optional object remains valid for the previous browser release.

Account discovery accepts handles, DIDs and bsky.app profile/post links. A pasted profile link routes to the Bluesky inspector before any request to bsky.app. Search returns at most eight accounts with canonical source addresses, handles, cleaned descriptions, verified status and a bot flag. Only accounts with no labels or only `bot` labels are available; logged-out opt-outs and moderation labels are refused. Fetch also stops when the owning author's `!no-unauthenticated` label appears.

Each poll reads one page of the account's own posts. Reposts, pins, foreign authors, replies, labelled posts and unavailable quoted records are skipped. Both record and record-with-media quotes reject quoted authors carrying `!no-unauthenticated` and quoted records with any labels; rejection skips the entire containing post. Quote posts retain quoted text as labelled context. Links prefer the post's link card, then its text facets, then the quoted record's card/facets. bsky.app and unsafe article addresses are ignored. UTF-8 byte facet ranges remove shortened link text without corrupting surrounding text. Posts without links need at least three words. Cardless link-only posts use a deterministic title of at most 120 runes from the linked host and cleaned path, excluding query and fragment.

Reports use `type:"post"`, their own DID-based permalink and optional canonical `linked_url`. Source JSON accepts an optional `publisher` string of at most 120 bytes, trimmed on save. `Publisher = Source.Publisher` when nonempty, otherwise `Publisher = Source.Name`. Configuration names remain unique per acquisition owner; publisher identity can be shared across connectors. For example, an RSS source named "The Verge" and a Bluesky source named "The Verge (Bluesky)" with `publisher:"The Verge"` produce one outlet when their reports join. RSS and Website use the same optional override and retain their existing publisher behavior when it is absent. Excerpts distinguish post text, quoted text and linked-article card text; mutable counts/display names are excluded. Publication time is the earlier of record creation and AppView indexing. Repeated polls preserve evidence apart from the observation clock, so unchanged reports do not create revisions. Existing RSS/Website source and article JSON remains byte-identical when the optional fields are absent.

Source responses retain an explicitly configured `publisher`. Updates that omit the field preserve the saved value for compatibility with older clients; an explicit empty string resets publisher identity to the configuration name. No browser changes are required for this server contract.

A new same-scope report with the same nonempty capture URL as existing story evidence joins without AI matching and is evidence-only, in either arrival order. Corrections to an existing report retain their normal development rules. [Full article](fuller-evidence.md) remains disabled by default and limited to four allowed sites; post requests and retry cooldowns use the linked article, while report identity and text-reuse permissions stay separate.

| Bound | Value and purpose |
| --- | --- |
| Public API | `https://public.api.bsky.app`, cached unauthenticated reads |
| Poll | One request for 50 posts; newest 20 usable reports emitted |
| Preview | Two requests; up to ten items, no persistence or provider calls |
| Search | At most two requests; up to eight candidates |
| Response | 1 MiB, bounding decoded and wire input |
| Text-only minimum | Three words, removing brief reactions |
| Headline | 120 runes; card titles/descriptions are bounded separately |
| 429 pause | Process-wide; Retry-After or Unix ratelimit-reset, otherwise five minutes, capped at one hour |
| Creator admission | Search and preview share one active request and 20 starts per ten minutes; administrators exempt |
| Owned sources | Existing ten-enabled-source limit across all kinds; fifteen-minute connection floor |

All requests use `fetchDocument`, checked public DNS/addresses, ports 80/443 and no environment proxy. Fixed AppView search, profile/handle-resolution and feed endpoints reject all redirects, including same-host redirects, so each call sends one HTTP request. Article capture retains its validated redirect bounds, stripped referrers and publisher pacing. AppView reads use the existing source fetch concurrency rather than scraped-page host pacing. Fetch failures expose bounded error codes, never raw bodies or account addresses.

The server release adds search routes, preview metadata and source/report JSON before the later browser release sends those fields. It introduces no schema objects, startup data rewrite, UI changes, deletion sweep, authenticated timeline or shared per-DID fetch cache. Older binaries ignore optional fields, retain existing RSS/Website behavior and record the missing Bluesky connector on refresh; leave sources and reports in place on rollback. During overlap an older binary can omit post metadata from a rewritten embedded story snapshot while the report row remains intact.

PR 2 supplies the Bluesky tab, candidate selection, handle/card labels, error copy and browser tests. Its rollout requires the server artifact to be live first. Live account checks, LAN database integrity/schema checks and production observation remain deployment validation, separate from local synthetic fixture tests. Deletion requests can be handled by pausing the source; per-report removal remains a follow-up.
