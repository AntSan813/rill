# Administrator guide

Open [Rill](https://your-domain.example) and sign in with an administrator account. An operator-provisioned account without email/password uses **Use an operator code**, then **Sign in**; obtain its one-use code privately from the operator.

## How Rill works

1. **Sources** are RSS (Really Simple Syndication) or Atom feeds. Each check imports new articles, called reports. **Topics** are keyword rules that sort reports, such as AI or Policy. Related reports are grouped into a **story**.
2. A **station** is two hosts plus a choice of topics and sources. For each story, the station writes and voices a short two-host conversation, called a segment. **Listen** plays new segments first, then older unheard ones, and shows **We'll be back** when everything has been heard.
3. **The AI Signal** is automatic: the feed worker checks reporting on its schedules; explicit listening requests missing writing, review and speech in listener order. A station you create publishes manually: you write or generate drafts in its **Studio** and publish them.
4. **Admin → Overview** shows the feed worker, funding and production switch. The worker controls automatic reporting updates. Explicit listening can prepare existing eligible reporting when production is resumed and its funding/restrictions permit; the worker is not an admission requirement for that request. Saved authorized recordings remain available when new production is blocked.

## Where things are

The header has **Listen**, **Stories** and **Stations**, plus **Sources** for Creator and Studio accounts. The account menu (your name, top right) holds **Your listening**, **Preferences**, **Admin**, the light/dark choice and **Sign out**. Every page has its own address, so the back button, bookmarks and shared links work.

| Page | Address | What it is for |
| --- | --- | --- |
| Listen | `/` | The player, a station switcher and the lineup of what plays next. |
| Stories | `/stories` | Search the current station's reporting and play any story on its own. |
| Stations | `/stations` | Browse, favorite and create stations. |
| Sources | `/sources` | Your own RSS feeds and their topic connections, and the shared catalog (Creator and Studio plans). |
| Station | `/stations/{id}` | Hosts, sources and **Listen now**; **Stories** for stations that publish manually. |
| Studio | `/stations/{id}/studio` | Everything you can change about one station. |
| Your listening | `/you` | Listening time, finished stories and favorite stations. |
| Preferences | `/you/preferences` | Speed, the sound between stories and default volume. |
| Admin | `/admin` | Production, sources, accounts, reports and insights. |

## Start listening

Open **Listen**, choose a station with the switcher at the top of the page, then press **Play**. **Transcript & sources** opens the saved script and reporting behind the playing story. Administrators also have **Details**, unless disabled in developer settings. It opens the same segment details as the map: selection and length reasons, format, models, recorded cost, publications, listener counts and script. Historical length and missing listening records remain explicitly unavailable. While a story plays, the browser targets the next two server-selected stories for writing, review and speech. An eligible successor still being prepared is shown under **Up next** with its Written → Recording → Plays steps; temporary delays retry automatically, while exhausted budgets require explicit recovery. **Pause** keeps your place; **Stop listening** cancels browser preparation waits and automatic continuation. Already requested shared work may finish within its original limits. Stories you finish stay heard for that station; skipped stories remain unheard. **You're caught up** means healthy exhaustion, separately from reporting failures and production blocks.

## Set up a station in Studio

Open a station and choose **Studio**. Administrators see Studio for every station they can see, including The AI Signal. Other listeners' private content and Studio stay private, even to administrators. Their usage-limit metadata and administrator controls are available separately under **Admin → Usage limits**. Its sections depend on the station:

- **Drafts** (stations you own that publish manually): **Write a segment** creates a private draft. **Generate segment → Write a story** saves context, then requests a model-reviewed draft and uses text attempts. Review the host turns and references, then **Publish transcript** with the chosen audience. Saving and publishing never make audio. **Pipeline** manages scoped API credentials and the running order.
- **Hosts & voices:** names, personalities, voices and delivery. The AI Signal pairs Mara (Sulafat) with Jules (Puck). An explicit voice preview may use a speech attempt.
- **Sources:** which topics and feeds the station uses, plus your own RSS feeds. Administrators can also edit the shared topic and feed catalog here.
- **Selection rules:** eligible topics, **Queue depth**, **Story age window (hours)**, **Segment cap (minutes)**, **Lineup selection** and publisher priorities. **Preview next lineup** shows what would air next and why without producing anything. Depth is a batch size; the cap limits script words, not exact recording length. Saved rules apply to upcoming production; current playback keeps its version.
- **Details** (stations you own): name, description and whether the community can find it.
- **Usage limit** (stations you can edit): weekly spend, the effective station limit and time until reset. Owners can lower their limit, up to the administrator maximum.
- **Audience** (stations you own): listeners, minutes and publications for a period.

## Admin

Every admin page opens with its title, an optional status line and its actions on the right. **Overview** shows the three switches for new audio and links to everything else.

- **Usage limits:** spent this week, the derived total and time to reset. Edit administrator station limits inline; an owner’s lower limit remains effective. Shared has its own weekly limit for matching, judging and grouping stories. **Pause all AI work** and **Resume** preserve charged requests. Set the default for future stations and one IANA timezone in Settings. The reset is Monday at midnight in that timezone. Existing explicit-window policies keep working until **Set weekly limits** is saved.
- **AI:** model/provider choices, operation retries, prompts and prices, plus a compact weekly usage summary linking to Usage limits. Provider/model saves make no generation request. Keys are set through `sops deployment/runtime.sops.env` and deployment; the page shows their status and required variable names. Explicit model-list refresh can contact providers.
- **Production:** usage details and costs, including failed attempts and unknown charges. Costs include settled estimates and retained reservations; they are not invoices. Missing model prices block new attempts.
- **Sources & topics:** the shared feed catalog and keyword topics. Each topic–feed connection has its own interval (**Every (minutes)**); these schedules run only while the feed worker is on. Fuller article capture needs explicit publisher permission and is off for the current catalog.
- **Pipeline:** the status under the title states whether production is working, paused or needs attention. **Pipeline** retains health, the last 24 hours, story traces and the activity log. **Map** connects Sources → Articles → Stories → Segments → Stations, with ignored stories below Stories. Filter by date range, station, source and status. Hover or focus an item to follow its lineage; select it to read the saved evidence or decisions. Groups open a narrower map, and **Back to overview** restores the previous view. Pan, zoom or use **Fit view**; the desktop overview helps navigate larger maps. **Queues** retains saved lineups and selection reasons. All these reads are provider-free. Station connections mean a saved publication, not proof of listening.
- **Accounts:** email invitations, complimentary access, suspension, session revocation and recovery links. Administrator role and plan access are separate.
- **Problem reports:** issues listeners flagged against an exact segment, with open/resolved triage.
- **Insights:** Overview, Listening, Pipeline, Cost and Feedback, with shared date, station, listener-cohort and previous-period controls. Select a card or chart point to read its definition and paged records, then follow the saved evidence into Pipeline. Audience days use UTC; the production time zone is shown separately where applicable. Raw counts accompany rates; small samples, unknown measurements and incomplete periods remain explicit. Pipeline throughput and publication follow-through use different populations. Cost is a known subtotal; preparation without measured listening does not establish wasted spend. Feedback links to Admin Reports.
- **Advertising:** a status summary of whether audio breaks and the display banner can serve under the saved settings, then **Google placements**, **Break schedule**, **In each break** (Google audio ad or House message) and **Turn on**. **Save changes** and **Discard** are in the page header. See [Commercial advertising](commercial-advertising.md).

To read weekly use, open **Admin → Usage limits**. The total adds effective station limits plus Shared; there is no separate global amount to synchronize. Station and Shared bars show charged estimates including requests in progress. Unknown older charges remain visible and block new attempts during that week. Each retry reserves its estimate before dispatch. Every station appears with its name, public owner handle and editable administrator limit, including private stations. This budget access does not open private content or Studio.

## Daily operation

Review **Admin → Usage limits**, then resume AI work when provider settings, recovery and the existing activation checks permit. Saving a limit never resumes paused work or clears consumed costs. An owner may set a lower station limit under **Studio → Usage limit**; zero stops new station requests and blank uses the administrator maximum. Existing recordings remain readable. Weekly resets are automatic; changing only a limit or pause state does not reset the week. Source refresh is controlled separately by the operator, following the daily-listening initiative activation/recovery decision.

## References

- [Administration details](curation/admin.md)
- [Production controls](production-controls.md)
- [Accounts and access](invited-access.md)
- [Creator pipeline](creator-api.md)
