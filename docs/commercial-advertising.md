# Sponsor spots and commercial advertising

Rill plays administrator-approved sponsor scripts in its own voices between station stories. Sponsor bytes are buffered during the story and played on the same native audio element, including with the screen off. Google Ad Manager audio remains an optional foreground-first source; AdSense display is unchanged. Studio, ad-free and tierless listeners receive no sponsor inventory. No advertising or production setting is enabled by this implementation.

The beta house card is retired. Fictional local fixtures establish playback and access behavior, not real sponsor speech quality, publisher approval, live fill, revenue or physical-device reliability.

## Configuration

Admin → Advertising accepts a static Ad Manager VAST tag and AdSense publisher/slot identifiers. The existing revision check and audit retain the configuration; reading and saving it never contact Google. Recurring audio also requires an explicitly enabled recurrence basis with positive Free/Creator intervals. Creator's interval exceeds Free's. Display enablement is independent of recurrence. There are no implicit 15/30-minute defaults.

### Administration screen

The page presents the saved policy in the order an administrator configures it:

1. **Status.** A summary states whether audio breaks and the display banner can serve under the saved policy. Audio breaks are on when recurrence is enabled with a valid basis and intervals. The summary counts currently active sponsor spots; with none active it explains that sponsor breaks are skipped. The display banner is on only when it is enabled with both AdSense identifiers. Each off state names its missing requirement. The status reflects saved values, not unsaved edits, and never asserts approval or fill: Google approval and fill are confirmed in Google.
2. **Google placements.** **Audio ad tag** (the Ad Manager VAST tag, validated as above), then **AdSense publisher ID** and **Display slot ID**.
3. **Break schedule.** **Count by** selects the recurrence basis: **Listening time** (audible editorial minutes) or **Stories heard** (naturally completed segments). **Free** and **Creator** take the interval in that unit; Studio is fixed at **No ads**. Changing the basis clears both intervals. The Creator-longer-than-Free rule and other interval errors appear only while violated.
4. **Break content.** Breaks play a sponsor spot. With Google audio on, Google is tried first while the screen is on. The Google audio switch still requires an audio tag.
5. **Turn on.** **Audio breaks** requires a basis and valid intervals. **Display banner while a station plays** requires both AdSense identifiers. A switch that cannot be enabled states its requirement.
6. **Sponsor spots.** Create or edit the sponsor, approved script, catalog voice, start/end window and daily limit. The script shows a live word count. **Record** explicitly renders one read; **Preview recording** plays only its cached bytes. Turning On requires a current recording. Script or voice edits retain the prior recording and state “Record again to use these changes.” Stale saves retain edits and require a reload. The list shows Active, Scheduled, Ended, Off or Needs recording, dates, duration, total plays/completions/listeners and seven-day plays/completions. Turning Off retains the spot and receipts; there is no delete.

**Save changes**, an **Unsaved changes** marker and **Discard** sit in the schedule header. A stale schedule save retains the edits and requires an explicit reload.

A sponsor read is at most 30 measured seconds. Scripts allow 1–80 words and at most 1,000 characters; measured duration is the final gate. Daily limits range from 1 to 10, defaulting to 3. A spot is active only while enabled, within its UTC window, and carrying a recording whose script/voice fingerprint is current. Start is inclusive and end is exclusive. At most 20 active spots enter policy, ordered by ID.

Record uses the configured speech provider and normal speech text normalization, a single “Sponsor read” host and a clear, warm delivery. It creates no editorial story or publication. Administrator recording uses the existing platform-funded admission path without a station: Production Stop, platform allowances, concurrency and per-attempt reservations still apply. Weekly budgets attribute these reads to Shared. Insights → Cost labels the operation and stationless reporting category **Sponsor spots**, with unknown costs retained separately. A failed or overlong render does not change the spot. An unchanged saved voice remains valid for editing or turning Off after its provider catalog changes; creating a spot, changing its voice or recording a new read requires a current catalog voice. Audio uploads and sponsor-facing accounts are unavailable.

Old binaries do not count sponsor recordings in the Shared weekly pool, so record sponsor spots only after the release has fully rolled out; a rollback undercounts at most that week's sponsor recording spend.

The supported audio tag uses HTTPS `pubads.g.doubleclick.net/gampad/ads`, one ad unit (`iu`), `ad_type=audio`, `env=instream`, `vpmute=0`, `gdfp_req=1` and VAST output (`output=vast` or a VAST version). Tags containing arbitrary targeting, private description URLs, duplicate parameters, alternate servers or video inventory are rejected. Rill passes its origin's listening page as `url`; it adds no transcript, station/story identity, account identifier, email or history targeting. Publisher parameters must describe the placement accurately.

AdSense identifiers use `ca-pub-` followed by 16 digits and a numeric slot ID. The supported display format is a horizontal responsive unit with a 90-pixel slot. It does not cover transport controls. Empty/unfilled slots are hidden when the SDK reports no fill.

Before enabling real serving, the operator must establish the publisher/site approval, current Ad Manager audio demand access, generated placements, required ads.txt entries and applicable Google privacy/consent setup. AdSense activation alone does not prove audio demand eligibility. Login-protected inventory requires an approved, narrowly scoped crawler arrangement; administrator/private-draft/listener records cannot be exposed. No publisher signup, acceptance of terms or account provisioning occurs in Rill. AdSense for Video was discontinued May 31, 2026 and is not a supported setup route.

### Connect a publisher account

1. Create the publisher account in [Google AdSense](https://www.google.com/adsense/start/) and add `your-domain.example`. The account holder completes Google's identity, country, payment and terms steps directly in Google.
2. In Rill's **Admin → Advertising**, save the assigned **AdSense publisher ID** (`ca-pub-` and 16 digits). Both placements can remain disabled, with no display slot or break schedule selected.
3. Read `https://your-domain.example/ads.txt` without signing in. Rill returns the saved publisher's Google DIRECT authorization as plain text. With no saved publisher ID it returns 404; replacing or clearing the ID changes or removes the authorization. This read makes no ad or production request and exposes no other advertising settings.
4. Select Google's **Ads.txt code snippet** verification method and verify the site. This avoids putting an advertising script on the public sign-in page. The route authorizes the configured AdSense publisher only; additional sellers or a separate Ad Manager publisher need their exact provider-issued entries before use.
5. Resolve content review and privacy requirements before requesting approval or enabling serving. Google's initial review needs accessible publisher content; its crawler-login setup is available after account activation. Rill's [public pages and recorded listening](public-listening.md) expose deliberately public content while retaining private account boundaries. Public content does not establish approval. Rill does not yet supply an account-specific consent management integration.
6. After approval, create a responsive horizontal AdSense display unit, save its **Display slot ID**, and enable the display banner for eligible station listeners. Confirm actual fill and reporting in Google. Set up Ad Manager audio inventory and confirm demand eligibility separately before saving the audio tag and selecting an explicit Free/Creator schedule.

Publisher verification is not site approval, demand or earnings. Normal visits to one's own site are permitted, while clicking one's own ads and artificially generating repeated impressions are prohibited. Cost recovery must be measured from legitimate audience traffic and provider-reported receipts; personal listening alone is not a dependable revenue assumption. Use provider-supported test tools for setup checks.

## Playback

IMA code preloads only for configured, eligible accounts on ordinary station discovery/detail and listening views. Preloading makes no inventory request and allows the existing Start control to initialize the container. Administration, private creator drafting and standalone listening do not preload it. Ordinary Play/Start listening initializes the audio display container synchronously on its user gesture. If the SDK is not ready during that gesture, audio advertising is bypassed until a later regular gesture can initialize it. No listener setup flow or ad request is added to first play.

A break is considered only at a due natural story completion with a ready successor. There is no first-play, manual-jump, standalone, single-recording public-station or caught-up break. The existing Admin schedule counts audible editorial time or naturally completed stories. A completed sponsor read, or completed/skipped Google ad, resets recurrence; missing bytes, no fill and media errors retain progress.

While station listening is active, a one-slot sponsor buffer downloads cached bytes through the existing recording helpers. Rotation selects the fewest plays today, then the least recently played, then ID. Local calendar-day counts and last-play clocks persist under `rill.sponsorSpotPlays`, with an in-memory fallback when storage is unavailable. A new local day clears counts. These are per-browser caps, not cross-device quotas.

When Google audio is configured and initialized, a visible due boundary tries it first. No fill, error or timeout falls back to a buffered sponsor only if the document is still visible when Google resolves. Google audio is foreground-only. Locking the phone during a Google break may stop playback through its existing asynchronous continuation path; this is a pre-existing limitation, and Google audio is not enabled in production. A hidden result continues through that existing path without starting a sponsor fallback. No fill, error and timeout retain cadence progress; completed/skipped Google ads retain their normal reset behavior.

Without ready Google, a confirmed successor permits the sponsor to start synchronously inside the story’s native `ended` handler, whether the document is visible or hidden. The sponsor owns that confirmed successor and its recording/host buffers until handoff. Late preparation results cannot replace or revoke them. The sponsor’s `ended` handler synchronously starts the held successor cue/story through the existing continuation path; selection preparation resumes after the successor starts, so a newer story can win the next boundary. These handoffs must not await network, timers or cleanup before native `play()`. Replaced object URLs are revoked after detaching them from the main element. Without a ready spot, editorial playback continues immediately and recurrence stays due.

Sponsor reads cannot be skipped or sought. In-app and system Next/seek commands are fenced. Pause retains the spot and its position; Play resumes it. Stop, account replacement, station replacement and leaving the route abandon the spot and report its heard time. Sign-out stops playback and gives the departing account’s final receipt a bounded one-second best-effort keepalive window before revoking authority; delayed receipts cannot cross into another account. Media errors continue to the held successor without resetting recurrence. Volume applies; sponsor speed remains 1× and the editorial speed is restored afterward. Media Session shows “Advertisement” with the sponsor name and album “Rill”. Listen and guest breaks show a small “Advertisement” label, the sponsor name as the main title and the spot’s own progress. The single-line Up next row shows “Advertisement · {sponsor}”.

Google uses its existing separate native audio transport, SDK skip rules, three-second loading deadline and 90-second started-break deadline. Pause/Stop still abort a Google break. Callback/run identity fences prevent stale SDK callbacks from restarting playback.

Display loads only when eligible station audio is actually playing, including a started audio advertisement. Pause/buffering hide its slot; Stop, standalone playback and leaving the listening view remove it. Rill does not refresh the display placement in a loop. Once Google code has executed it remains in the browser document until navigation/reload, while Rill stops initiating placements outside the supported routes.

### Signed-out public pages

Guests receive the Free policy from `GET /v1/public/ad-policy`, re-read every minute like signed-in listening, so the same Admin → Advertising switches and Free interval govern them. A signed-in visitor keeps their own tier, and Studio stays ad-free.

The landing page continues to the next recording on the same station, so it is the one public surface with audio breaks. It preloads IMA only while Google audio is enabled, initializes the container on the guest's own Start, card or Resume gesture, and requests at most one ad at a due natural completion that has a following recording. Recurrence counts naturally completed stories or audible listening time on that page; a seek or jump is not listening. Completed sponsor reads and completed/skipped Google ads reset it; no fill, errors and abandonment retain it. Guests share sponsor buffering, local-day rotation, same-element synchronous continuation, pause/resume and receipt behavior with signed-in listeners. Google Pause retains its existing abort behavior. The public station page plays one recording and stops, so it has no audio breaks.

Display uses the same slot on both pages and loads only while a recording, or a started audio ad, is actually playing; pause hides it. On the public station page it sits under the recording. On the landing it docks at the bottom of the screen without resizing the scroll stage, over the cards that already run off the bottom edge; the page footer gains room while it shows.

Sponsor start and final receipts use a stable per-play ID, monotonically increasing heard time and irreversible completion. Server reports exclude account test traffic. These receipts are separate from `listener_plays` and are not billable impressions. IMA owns its VAST playback/tracking events; Rill does not settle revenue or copy ad events into editorial history. Ad durations are never editorial listening time, publication completion or heard coverage. Existing server usage limits and Production Stop remain unchanged.

## Verification and limitations

Regression tests intercept both SDKs with explicitly fictional local implementations. They check hidden-document synchronous sponsor handoffs, pause/resume, rotation/caps, media-error cadence, Google fallback, control fences, Studio exclusion, configuration saves and separate completion/listening behavior. They make no real ad request and establish no advertiser demand or voice quality.

API fixtures also check public GET/HEAD publisher verification while both placements are disabled, replacement/removal of the authorization, protected administrative settings and read-only behavior when settings are absent.

Real account serving, publisher reporting, approved privacy integration and background/vehicle/physical-device audio still require deployment verification. The publisher has enrolled in AdSense and supplied a public publisher ID; site approval, eligible inventory and actual fill remain unverified. Audience size does not imply account acceptance or useful fill.

## Primary references

- [IMA audio and custom controls](https://developers.google.com/interactive-media-ads/docs/sdks/html5/client-side/audio)
- [IMA initialization and ordinary user gestures](https://developers.google.com/interactive-media-ads/docs/sdks/html5/client-side/get-started)
- [Current Ad Manager audio tag parameters](https://support.google.com/admanager/answer/15789157)
- [AdSense responsive tag parameters](https://support.google.com/adsense/answer/9183460?hl=en)
- [AdSense for Video retirement](https://support.google.com/adsense/answer/16966307)
- [Login-protected AdSense inventory](https://support.google.com/adsense/answer/161351?hl=en)
- [AdSense site verification and initial content review](https://support.google.com/adsense/answer/7584263?hl=en)
- [Normal publisher visits and invalid traffic](https://support.google.com/adsense/answer/1348754?hl=en)
- [System settings and recurrence](system-settings.md)
