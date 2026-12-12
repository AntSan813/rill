# Source ownership and evidence isolation

Creator-owned RSS/Atom, Website and Bluesky sources coexist with the shared operator catalog. Configuration, acquired evidence and published conversations have separate access boundaries.

Private agent-session stations use an additional explicit push boundary: one project and station, a revocable ingestion credential, immutable reviewed reports and station-specific story identity. Their evidence is excluded from shared acquisition and memory. Their automatic publications remain private; the RSS selection rules below do not broaden that scope.

| Resource | Boundary |
| --- | --- |
| Catalog source | Operator-managed configuration; authenticated creators can select a safe template. |
| Owned source | Configuration, feed URL, fetches and acquired reports belong to its owner alone. Operators manage the catalog and do not see other listeners' own feeds; inspect one in the database if you must. |
| Acquired report and story | Catalog evidence uses an empty acquisition scope; owned evidence uses the source owner's account ID. |
| Station production | Uses enabled catalog sources and that station owner's selected sources/topics. |
| Published conversation | Exact frozen evidence, script and cast follow the publication's authorized station audience. |

Publishing a conversation can deliberately expose its cited report text, publisher names and article links to the station's audience. It does not expose the reusable connector's feed URL, schedule or private configuration. A public station's listener cannot inspect the owner's unpublished acquired reports through that station.

## Configuration and acquisition

Ownership is assigned by the server and cannot be transferred by changing a request body. Catalog writes and shared topic definitions require operator access. Creators can find, search, preview, create and edit their own source configurations and connect them to existing topics. RSS/Atom, Website and Bluesky are the installed connectors; a saved source’s kind is immutable. Search and preview require `create_sources` and share one active request and 20 attempts per rolling ten minutes per account; administrators are exempt. Source addresses, Website settings and Bluesky handles are projected only to the owner or the catalog operator. Foreign and unknown source IDs receive the same unavailable response.

Custom acquisition uses anonymous public HTTP(S) RSS/Atom feeds, Website listings or Bluesky account reads through the public AppView. Website acquisition supports feed discovery followed by repeated article-link extraction; sitemaps and JavaScript rendering are excluded. Credentials, paid-source integration and creator-published catalog templates remain separate work. All requests use the existing public-network guard: ports 80/443, no credentials/proxy, checked public DNS dialing and validated redirects. Website item redirects additionally stay on the final listing site.

The beta working limit remains ten enabled owned sources per account across all kinds. Owned RSS and Bluesky connections retain a fifteen-minute minimum interval; Website connections, including catalog connections, require at least sixty minutes. Website scheduling also observes the latest attempt across its topic connections so offset schedules and configuration edits cannot bypass the hourly source floor. A slower connection is consumed only when due. These are acquisition controls rather than commercial quotas or provider-spend limits.

Saving settings does not call text or speech providers or begin playback. It can wake scheduled acquisition. Creator stations retain manual publication; adding a source does not enable automatic AI drafting or publishing.

## Website acquisition

Only Website requests consult robots.txt, including listing/item redirects. RSS and Full article capture retain their existing behavior. Robots selects the longest case-insensitive product-token match for Rill, otherwise `*`, combines matching groups and applies the longest Allow/Disallow path match with Allow winning ties. Successful and 4xx responses are cached for 24 hours; network failures and 5xx responses fail closed with `robots_unavailable` for one hour. Caller cancellation, caller deadlines and local request-budget failures are never cached; waiting callers retry under their own context. Policy bodies are bounded to 500 KiB and three redirects. The cache retains at most 128 origins, including in-flight fetches, removing expired policies before evicting the oldest completed entry. Selected policies retain at most 1,024 distinct rules and 64 KiB of normalized pattern bytes; a policy exceeding either bound fails closed. Parsing still considers the full bounded body and more specific groups can replace an oversized fallback group.

Listings require HTML/XHTML and at most 2 MiB of decoded input. Extraction considers at most 5,000 anchors, excludes navigation/hidden markup, requires same-site public URLs without queries and at least two path segments and three title letters. The largest repeated ancestor/path-depth group wins, with DOM order breaking ties; fewer than three distinct links returns `no_items_found`. At most thirty links enter a poll. The optional stored path pattern constrains each new grouping; CSS class names are never saved.

Listing, robots and item requests share the existing article host gate and refresh request budget; every redirect hop consumes one request. The separate item allowance admits at most three metadata requests per poll, oldest first-seen first. Cache lookups and pending work are restricted to the current bounded listing; absent historical links are retained but neither loaded nor retried. Pages require HTML/XHTML, at most 1 MiB and public same-site redirects. Metadata prefers JSON-LD, then Open Graph, with title hints before the HTML title. Dated items can enter the first import; dateless links present at the first successful poll are withheld as baseline and counted in `DroppedDates`. Later dateless links use their original first-seen time. Metadata freezes after a successful page read. Only cached items still in the current listing are emitted; normalization drops invalid/future-dated reports before the atomic import. Transient failures back off, respecting Retry-After up to a 24-hour ceiling; permanent failures are skipped.

The new `website_links(source_id,listing_url,url,data)` table is an item cache, not acquisition evidence. A listing-address edit creates a new baseline. Opening the application creates only this empty table, without changing pre-existing schema or rows. Reports continue through `ImportSource` with the normal owner scope. A previous binary ignores the optional Website JSON and cache table, rejects Website saves through its RSS-only validation and records `connector "website" is not installed` for due refreshes; RSS and existing reports remain readable. Rollback must leave the table in place.

## Report and story identity

The current report key is `(acquisition_scope, canonical_url)`. Catalog report IDs retain their legacy canonical-URL hash; owned report IDs include the owner scope. Multiple connectors belonging to the same owner may contribute to that owner's current report. Different owners cannot overwrite one another's report bodies, publisher names or revision histories.

Event matching and development detection compare reports only within the same acquisition scope. Before title matching or an optional model, a new report joins a story with the same nonempty capture URL as existing evidence. That addition is corroboration, not a development, in either arrival order. Corrections to an existing report retain their development rules. An owned update cannot advance a catalog story's development version or age, even when the reports have identical URLs or nearly identical headlines.

Bluesky sources use `https://bsky.app/profile/<did>` as permanent identity; optional `bluesky.handle` is display metadata. Each post has its own DID-based permalink and optional `type:"post"` and `linked_url` fields. Its linked article supplies capture/matching identity without replacing attribution or sharing mutable reports with RSS. Existing article JSON omits both fields. See [Bluesky acquisition](bluesky.md) for filtering, bounds and server-first rollout.

Scope is assigned from the live source during the atomic import, after its version and enabled state are checked. A connector payload cannot nominate another owner. Direct operator imports remain catalog evidence. Fetch records continue to retain exact report versions and configuration snapshots.

## Station eligibility and context

One source eligibility rule applies to station settings, production and inspection: the source is enabled and is either catalog-owned or belongs to the station owner. Topic associations still determine whether its reports match the station.

| Source selection | Meaning |
| --- | --- |
| Explicit source IDs | Only eligible selected sources and matching topic associations. |
| Legacy `null` | Eligible catalog and station-owner sources; never every account's evidence. |
| Empty array or original-only mode | No acquired evidence. |

Related context is ranked from the already eligible corpus. Private stories cannot occupy the recall shortlist or supply titles, summaries, dates or reasons before a later filter removes their citations. Reusable dialogue and prior context are checked against current eligibility for new production. Existing historical publications remain exact snapshots.

Source health describes the selected station's acquisition state using fetches for the current source and connection versions. A changed feed remains unverified until that configuration is checked; a previous URL's success cannot establish its health. An unrelated owner's outage cannot change its caught-up message. Listeners receive aggregate health, while the station owner and operators can inspect individual connections. An outage does not remove already available authorized conversations from listening.

Creator source cards expose the coarse state and last success of shared catalog sources, never their feed address or error text; recent items remain restricted to the source's acquisition scope.

## Published history and recordings

Source ownership does not replace publication authorization. A listener with access to an explicitly shared publication can read its frozen references and play its cached recording. Renaming, disabling or deselecting a source affects future production, while historical evidence, transcript, cast and recording identity remain unchanged.

Conversely, access to a station or a source template grants no general access to mutable reports, private drafts or another station's recordings. Existing publication and account checks continue to apply to metadata, audio, byte ranges and cached responses.

## Migration and limits

The startup migration replaces URL-global uniqueness with scoped uniqueness and makes source-name uniqueness owner-specific. Existing catalog IDs, report bodies, revisions, associations and publication snapshots are retained. Migration validation covers foreign keys, byte-preserved history and reopening the database.

This migration cannot reconstruct ownership for content previously imported into the unscoped catalog. Legacy evidence remains catalog evidence; the historical private-source boundary must be understood before moving an existing database into a wider audience.

Catalog and owned reports about the same event can currently form separate stories. A station selecting both scopes may receive duplicate event coverage. Cross-scope semantic merging is deferred because it requires an explicit evidence and coverage identity design; it is not approximated by sharing mutable private story state.

The implementation establishes access and history invariants. It does not validate grouping accuracy, extraction quality, editorial usefulness or the adaptive acquisition hypotheses in WP04.

## References

- [Private agent-session stations](agent-stations.md)
- [Source schedules and network boundary](curation/scheduling.md)
- [Database schema](curation/schema.md)
- [Account access](invited-access.md)
- [Creator publication](creator-publication.md)
- [Finite listening](finite-listening.md)
- [API](api.md)
