# Public pages and recorded listening

Visitors can learn about Rill and listen to existing public recordings without creating an account. The public experience includes the landing page, a recorded-station browser, exact recording links, About and Privacy pages. Signed-in listeners retain their existing application and listening flow. Creating stations, production, private content and account history remain authenticated features.

## Audience and recordings

Guest discovery includes only current, non-deleted stations whose visibility is `public`. Existing `community` sharing retains its invited audience; it does not silently become anonymous web publication. Private stations, creator drafts, source configuration and account records are excluded.

Every recording must have a real immutable station publication/show association, an accessible publication and an existing cached audio asset for its frozen script/cast/provider identity. Access uses the existing publication predicate with no listener identity or administrator authority. Withdrawn or privately scoped publications and contextual follow-ups requiring authenticated heard evidence remain unavailable. Supported historical publication replay remains available without applying listener heard suppression or the current production selection window.

Discovery scans at most 64 Public stations and returns at most 24 with recordings. A station scans its 200 most recently first-published segment associations and returns up to 40 accessible recordings. Repeated queue appearances do not renew a recording's publication order. These counts describe the bounded public selection, not the complete retained archive.

Guest playback reads recorded audio only. It does not acquire sources, write scripts, prepare speech, create a listening account or submit server listening/completion records. Native audio controls operate on the selected cached asset and stop at its completion; visitors can select another available recording. Missing inventory does not trigger production. Preview/fixture provenance remains labeled rather than presented as real provider speech.

## Landing page

The landing page shows the five newest accessible recordings across up to three Public stations as a fan of cards, the newest in the middle. Each card draws its recording's title and station with one of the player styles; the middle card uses the default style. The card that is playing follows its recording's measured voice map: who holds each turn and how loud they are, at the audio's current time. The other cards, and a playing card whose map is missing or still loading, follow the shared sample rhythm used by player style previews. Only the playing recording's map is requested. Cards name no hosts and carry no generated-content badge; the station page and transcript keep that provenance.

**Start listening** plays the newest recording, and selecting a card plays that card's recording. When a landing recording ends, the next recording in the same station's public list plays; the station page still stops at the end of each recording. Playback uses the same exact cached audio routes and makes no generation, history or completion request.

Scrolling through the landing page moves the cards through four arrangements, each beside its text: the fan; a stack for listeners short on time; a shelf with a "Your station" card for creators; and four cards turned over into the steps of how Rill makes a story. With reduced motion, the cards stay in the fan and the three sections follow as ordinary page sections.

The page ends with a card for people who want their own station: the request-access form from [invited access](invited-access.md#access-requests) and a Sign in link for invited visitors. The steps land as the scroll scene ends, and the card follows right under them, so the page doesn't end on an empty half-screen. With reduced motion, it follows the sections in normal flow.

## HTTP boundary

| Route | Response |
| --- | --- |
| `GET /v1/public/stations` | `{ stations }`, with public station ID, name, description, host names and bounded recorded count. |
| `GET /v1/public/stations/{station}` | `{ station, segments }`, with immutable `story_id`, frozen transcript turns, source links, recording provenance and exact cached audio URLs. |
| `GET /v1/public/stations/{station}/segments/{segment}` | One exact accessible cached recording, including historical links outside the bounded station list. |
| `GET/HEAD /v1/public/stations/{station}/segments/{segment}/audio?key=…` | Existing exact recording; supports native byte ranges and revalidation. No generation fallback. |
| `GET/HEAD /v1/public/stations/{station}/segments/{segment}/voice-map?key=…` | The same recording's voice map, as the invited `/v1/segments/{id}/voice-map` returns it: `frame_ms`, `levels` (loudness 0–100 per frame) and `turns` (`host_id`, `start`, `end` in seconds). Measured from the cached recording on first read; no generation fallback. |
| `GET /v1/public/ad-policy` | Free policy for guests; a valid signed-in account retains its effective tier and Studio exclusion. Content access stays anonymous. |
| `GET/HEAD /v1/sponsor-spots/{id}/audio?key=…` | Cached active sponsor bytes with ranges and revalidation; no production. |
| `POST /v1/public/sponsor-plays` | Device-scoped sponsor start/final receipt, separate from story history. |

The explicit public reads and dedicated play/error/sponsor receipt routes bypass required invited API authentication. Cookies, bearer tokens, prototype listener/admin headers and query identifiers cannot widen the public content audience. Advertising alone resolves an optional real account session so Studio remains ad-free. Trusted-local mode receives no commercial network configuration. Public mutations are limited to the dedicated telemetry and sponsor receipt routes; existing protected APIs retain their account and ownership checks.

Audio and voice-map reads recheck live station/publication access before responding, including HEAD, Range and conditional requests. Guest media requires revalidation rather than a permanent browser-cache authorization. Already downloaded or buffered bytes cannot be recalled. An unknown recording key never selects another recording or creates speech.

The public projection contains source titles and safe links from the immutable segment, including deliberately published frozen document references. It omits acquisition scopes, owner/account identifiers, mutable connector configuration, raw reports and mutable/private document access. Public page content is also present in escaped server-rendered HTML so a visitor or crawler can read the publisher content without executing the application bundle. React enhances the same public data with the interactive guest experience.

Public artwork and speaker hues use `story_id`, matching signed-in listening for the same story across publications. Adjacent stories may share a hue. Older responses without `story_id` remain playable with the default colors.

## Advertising and review

The configured Google seller authorization is available independently at `/ads.txt`. Publisher verification, accessible content and a working player do not establish AdSense approval, audio demand or earnings. Both ad placements remain disabled until the applicable account/site, inventory and privacy requirements are verified. The public contact address is `contact@example.invalid`.

When enabled in Admin → Advertising, guests get the Free policy: the display banner while a recording plays on the landing and station pages, and Google audio breaks between stories on the landing, which continues through a station. See [commercial advertising](commercial-advertising.md#signed-out-public-pages) for the exact behavior and account setup. Public pages do not add pricing, checkout, public account signup or creator payouts.

## Verification

Local fixtures check anonymous discovery and transcript/media access, private/community exclusions, current access revocation, exact cached GET/HEAD/Range and absence of provider dispatch. Browser checks cover signed-out public pages, recorded playback and source/transcript access, account entry and viewport/theme behavior. Fixtures establish transport and access behavior; live site approval, real advertising fill and physical-device playback remain separate observations.
