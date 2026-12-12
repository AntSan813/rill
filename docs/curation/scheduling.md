# Source fetch schedules

A connection belongs to one source and one topic. It stores **enabled**, **interval**, **last attempt**, **last success**, **next due** and an error, independently of every other connection. Catalog intervals span 1–10080 minutes; owned sources require at least 15 minutes and have a working limit of ten enabled sources per account.

![Independent source schedules](Source%20schedules.svg)

[SVG](Source%20schedules.svg).

The worker selects due connections whose source and topic are enabled, then groups them by source ID. Each source is fetched once and delivered to its due connections. Up to four sources fetch in parallel; imports serialize transactionally. Fetch slots are admitted in oldest-due order, with source ID breaking ties. An attempted connection reserves its next due time, so an unattempted source keeps priority in the next cycle. Article capture releases the feed slot before waiting on publisher pacing. New reports are matched against those topics' current keyword rules.

**Admin → Developer → Catalog refresh time limit** sets the total catalog refresh deadline, including acquisition, article capture and story matching. Its default is 120 seconds, with integer bounds of 30–600 seconds. This allows several batches of four feeds to complete within their independent 20-second fetch deadlines, rather than imposing one 30-second deadline on the whole catalog. It is a ceiling, not a polling interval or a promise that every source will complete. Parent cancellation still wins. Article capture and story matching retain their existing, separate budgets; increasing the refresh limit does not increase those allowances. Settings are pinned at the start of a refresh and apply to subsequent refreshes.

For Research at **2 minutes** and Business at **10 minutes**, both get the initial shared fetch. At minutes 2, 4, 6 and 8 only Research is due. At minute 10 both share another fetch. Faster checks do not change Business's attempt/success/due times.

Stories share evidence within their acquisition scope: a development on a story already shared by both topics becomes visible to both. Catalog and different owners' stories remain isolated. A slower schedule controls acquisition opportunities, not an isolated copy of a story within the same scope.

Attempts reserve their next due time before network work. Errors keep the previous success, retain evidence and wait that connection's interval before retrying. An empty valid feed is a successful check. A source configuration changed in flight makes the result superseded; an edited connection cannot have its new schedule overwritten by the old run.

Saving configuration wakes the worker; changing topic rules or connections also reclassifies cached reports immediately. The worker normally waits for the earlier of a connection's due time or the server's check interval (`2m` by default). Cadence is a minimum interval: long fetch/producer work can delay it. `-refresh-interval=0` disables automatic work.

Fetch detail retains its source configuration, connection snapshots and exact report versions. Its duration includes linked article capture and story matching, rather than measuring only the feed HTTP request. RSS checks also retain `dropped_dates`: the number of entries rejected for a missing or unparseable publication date, counted before the result limit. A check with no usable reports retains that count alongside its failure. Older checks without this field have no recorded count. Admin polls stored state every five seconds. It does not force a fetch, produce an edition or render speech. The administrative refresh API remains available for development; the UI has no Refresh news button.

## Network acquisition

The runtime RSS client accepts anonymous HTTP(S) requests on ports 80 and 443. It validates literal addresses and redirect URLs, resolves hostnames at connection time and dials only the exact checked public addresses. A mixed public/private DNS answer is rejected before dialing. Private, loopback, link-local, documentation, reserved and address-translation ranges are excluded; this policy is separate from the server's bind policy.

Requests have a 20-second total deadline, at most three redirects and bounded connection/header waits. Feeds have an 8 MiB hard body limit before and after decompression: this accommodates the observed 3.8 MiB Vercel feed with growth room while bounding downloads and expansion. Gzip is detected by its body signature, including responses without `Content-Encoding`. Feed and article requests identify the reader as `Rill/1.0 (+https://your-domain.example)`. Environment proxies, cookies and redirect Referer headers are disabled. Explicit injected HTTP clients support local test fixtures; the application uses the guarded transport.

Persisted errors identify the failure without copying URLs, response bodies or network diagnostics. A feed with entries but no usable dated reports fails with `no_usable_items`; a valid feed containing no entries remains a successful empty check. RSS accepts `pubDate` and Dublin Core `dc:date`; Atom uses `updated` when `published` is absent. US date abbreviations EDT/EST/CDT/CST/MDT/MST/PDT/PST use their explicit UTC offsets. Missing publication dates never become the fetch time.

The network boundary is separate from evidence ownership and publication permission. Neither a successful fetch nor source ownership establishes content licensing.

## References

- [IANA IPv4 special-purpose registry](https://www.iana.org/assignments/iana-ipv4-special-registry/)
- [IANA IPv6 special-purpose registry](https://www.iana.org/assignments/iana-ipv6-special-registry/)
- [Source model](model.md)
- [Source ownership and isolation](../source-isolation.md)
