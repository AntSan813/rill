# Story updates and host production

**Evidence revision** records what changed in the sources or topic classification. **Development version** determines whether the station can call it a story update. Identical corroboration advances evidence only and cannot reset freshness or breaking status.

![Story update decisions](Story%20updates.svg)

[SVG](Story%20updates.svg).

## Grouping and changes

Canonical URLs identify reports. The same report stays with its story through corrections. A new report joins a same-scope story without a model when headline-token Jaccard similarity is at least **0.78**, with **four meaningful headline tokens** and publication times within **seven days**. Otherwise, optional [AI matching](matching.md) can choose one of at most eight plausible same-scope candidates at confidence **0.85 or higher**. The model must identify the same concrete event or announcement; company/topic overlap alone never merges events. Each attempted decision is retained once per report. Accepted matches add “Matched by AI: same announcement as …” and the model's reason to the existing story revision and pipeline event.

Changed text on an existing report qualifies conservatively. A new report qualifies when at least **three novel tokens** account for **20%** of its title/excerpt tokens. Identical reported text is corroboration. Every affected story snapshot records the decision and reason. This text heuristic can overvalue paraphrases or miss subtle developments; it is a target for refinement, not semantic fact checking. Current summaries are selected excerpts rather than synthesized consensus.

## The producer and hosts

The producer filters by any selected enabled topic, permitted source scope and the station's age window. It compares scoped reporting with the last published segment: **new** means first station coverage; **update** means a qualifying scoped development; **replay** means the development is unchanged (`recap` in the legacy API). Corroboration and evidence enrichment do not create update coverage. These labels describe station coverage, not what an individual listener has heard. Fresh flagged breaking coverage leads, then new/updated reporting, then saved conversations. A replay cannot regain breaking status in edition ranking.

Within those tiers, scores combine relevance, importance, freshness, distinct publishers and publisher preferences. Balanced selection adds a bounded penalty for repeated specific topics/publishers; Priority omits that penalty. The preview and actual production share this path. Published reasons and numeric scores are immutable decisions.

The brief includes current evidence, saved host personalities and up to **two dated source-backed related-news memories**. A genuine update also includes prior coverage. New/replayed stories do not assume the listener heard an earlier segment. These memories are local story retrieval, separate from generated commentary and coding-agent memory; a product Hindsight adapter is future work.

The Writer model writes both host roles; the Reviewer can use an independently selected model. Instructions ask for concrete reported details, practical significance and useful questions, avoiding repeated recap announcements, generic introductions/outros and empty "nothing new" updates. The automatic writer and reviewer share an explanation brief: the substantive statement or action, the reported response and its reasoning when supplied, useful supporting details, practical consequence and material uncertainty. A tight cap prioritizes the statement and response over banter. Missing responses or consequences must not be invented.

The writer decides length from the current bounded reporting and the station's saved depth. It stops when the supported explanation is complete, without padding to a target. Exact repeated normalized sentences count once across RSS excerpts and successful frozen captures; headlines, related-news memories and acquisition dates do not buy room. Evidence volume is a deterministic guardrail, not measured complexity or quality. Structural checks validate cast and citations; model review checks grounding and supported coverage. Preview excerpts receive no model review. Fixtures establish request and publication behavior, not real-provider explanation or listening quality.

Automatic writer and reviewer requests share a bounded evidence projection of at most 64,000 Unicode characters of feed excerpts and article bodies. Ordinary briefs reserve 32,000 characters for up to eight current reports, 16,000 for up to two prior-publication reports and 8,000 for one report in each of two related memories. Prior sources already include that publication's related reporting; its nested memory/projection copies are omitted from the prompt. Grouped briefs reserve 32,000 characters for up to eight current reports and divide the remaining 32,000 across the existing maximum of six historical targets, retaining their target identities and chronological order. Both paths use the same deduplication, excerpt retention and fair body allocation as the judge. Long excerpts reduce report count rather than displacing all acquired detail. Citations must name evidence actually submitted, and the enforced word ceiling uses that current submitted evidence. Complete saved reports, approved targets and published snapshots remain immutable; the input-budget version participates in new script-cache identity.

## Story judgment and length

The named prompt `station-story-judge-v5` judges one station-scoped candidate in one bounded `story_judge` text request. Its inputs are the station brief (or fallback name, description and topics), story title/summary, up to four deduplicated scoped report excerpts and permitted article bodies sharing a 16,000-character input budget, latest development text, publication time, distinct outlet names/count and first-party/press hints. Missing permitted article text is acquired under the [bounded preparation contract](../fuller-evidence.md#capture-before-writing) before judging and writing; new storyline targets acquire before their evidence is frozen. Known vendor and press domains provide hints; unfamiliar outlets remain unknown. Repeated posts from one publisher count once within submitted evidence. Reports are ordered newest first, then by available text volume for equal publication times. Complete selected excerpts are retained, with remaining space shared fairly across bodies and up to 400 characters reserved for each available body; long excerpts can reduce the selected report count. These are distinct submitted outlets, not verified independence or syndication detection.

The result contains `fit`, `weight` (`skip`, `mention`, `segment`, `deep`), `kind` and a single-line reason. Kinds are `news`, `launch`, `research`, `funding`, `customer_story`, `tips`, `event_promotion`, `event_coverage`, `opinion` and `other`. The prompt skips ticket/pass sales and register-now promotions, distinguishes reporting about what happened at an event, caps customer stories/tips at mention unless requested by the brief, and favors substantive funding, notable launches, consequential safety/policy disputes and multi-outlet reporting. A headline that cannot explain the development warrants at least a segment. These instructions are a model policy, not measured accuracy or independent verification.

Explicit preparation of a missing publication judges the requested occurrence plus at most the configured selection batch, serially within a 12-second auxiliary deadline. Non-requested candidates whose permitted article text is still missing remain unjudged until their own preparation; their existing selection scores remain in force. Disabled or unpermitted acquisition and recorded failures retain excerpt-based judging. Only the requested preparation consumes its single ten-second acquisition allowance, including waits for a shared in-flight capture. Already reusable requested publications bypass the entire batch. No judgment runs from acquisition, preview, station browsing or selection polling. Missing/preview providers, disabled judgment, admission denial, malformed output and provider failure retain existing selection and length behavior for unjudged stories; judgments never become a playback or acquisition prerequisite. Normal generated transports retain the existing per-job and per-attempt admission, retries, Stop, funding windows, estimated-dollar limits and usage settlement under activity `story_judge`.

The additive, initially empty `story_judgments` table stores a claim/result per cache key and indexes `(station_id, story_id)`. The key hashes station ID, story ID, the normalized distinct outlet set, latest development title/summary and the exact normalized bounded reporting projection submitted, station remit/source/topic scope, prompt version, optional injected editable-instruction identity and provider/model/endpoint identity. It excludes evidence/development version counters and publication/acquisition observation clocks. When no brief exists, name/description/topics form the remit. A new submitted outlet, changed submitted reporting text (including acquired fuller evidence), brief/scope or judge identity permits another judgment. Reports and body tails omitted from the bounded input cannot invalidate that judgment. Case, whitespace, repeated text and nonnumeric punctuation normalization avoid mechanical churn. A scoped display lead changed by publication-clock edits reuses the persisted substantive lead only when its complete title/summary remains backed by the currently permitted reports. Full semantic copy-edit detection is not claimed. Failed/interrupted claimed attempts retain an attempted receipt and do not automatically repurchase that exact judgment. Failures before job admission make no claim. An uncharged transport admission refusal releases its attempted receipt only when the usage ledger contains no later station/story/story_judge attempt; refusals after a dispatched retry retain the receipt. Successful cache reads make no provider request.

`fit=false` or `weight=skip` excludes future finite selection while the story remains inspectable with its reason under Studio's lineup preview. Mention remains one short standalone segment until a roundup exists. Importance becomes 0.25 for mention, 0.65 for segment and 1.0 for deep, before the existing factor of four. Existing breaking/fresh/update/replay tiers and diversity rules remain in force. Explicit administrator editorial overrides retain eligibility and their saved importance; legacy non-default importance is treated as an override. Model judgments never manufacture development, arrival or heard coverage. Freeform model reasons are private diagnostics in the authorized preview, omitted from listener selections and immutable show responses. Published score explanations remain immutable.

One pure plan is shared by automatic stories, grouped explanations and requested creator generation. Its hard word ceiling is `min(1,500, max(120, 2 × unique current reporting words))`, with the developer **Short only** control applying an additional 180-word ceiling and Brief guidance. The constants live in `internal/editorial/limits/limits.go`. Station `max_segment_seconds` and `long_form_seconds` remain stored for compatibility and rollback; new writer inputs omit them and the settings UI no longer edits them.

Evidence is **thin** without captured full text and below 1,500 unique Unicode characters; **rich** with at least two distinct captured reports or 6,000 characters; otherwise **normal**. Only nonempty `acquired` or `in_feed` captures count. Delimiters, case and whitespace do not inflate repeated sentences. The real judge weight is preserved, including for thin evidence. Station depth is always included in the guidance: Auto follows the story, Brief covers essentials, Standard provides a complete explanation of a few minutes, and Deep develops supported mechanisms, examples, trade-offs and uncertainties.

| Station depth | Rich reporting, Deep weight | Rich reporting, Segment or unjudged | Otherwise |
| --- | --- | --- | --- |
| Auto | Preferred | Permitted | Not permitted |
| Deep | Preferred | Preferred | Not permitted |
| Standard / Brief | Not permitted | Not permitted | Not permitted |

Long-form permission affects guidance, never the hard ceiling. The writer may finish sooner in every case. A `length` record freezes station depth (including Auto), judge weight, evidence class/characters, long-form state, actual words, word ceiling and its binding `evidence`, `safety` or `developer` reason.

The rollback-compatible release accepts stored `quick_take` formats and a `narrator_host_id` belonging to the station's cast. New writing still offers the station's existing formats minus `quick_take`, falling back to `two_host`. Narrator settings are stored without affecting generation. Story-specific format shortlists and narrator activation remain a separate release.

The writer and reviewer use one explanation builder and the same evidence checklist. Only the writer receives the length policy and JSON-quoted **Station instructions**; they cannot override grounding, exact citations or the hard word ceiling. The reviewer receives the frozen evidence with writing-only metadata removed, including `max_words`, curation, judgment and prior length records. Its instructions state: “Length is enforced separately; never reject or comment on length or word count.” Review still checks supported details, exact citations, uncertainty, disputes and substantive omissions. Creator drafting has no automatic story judgment; grouped explanations retain their promised-point and listener-history contracts.

Hosts must never narrate how reporting was gathered, whether articles or excerpts were available, or the limits of their inputs. Thin evidence warrants saying less. The reviewer flags input narration. A small case-insensitive deterministic check supplements model review for `full article`, `the excerpt`, `only had the`, `couldn't retrieve`, `wasn't available to us`, `episode description` and `our sources don't include`; whitespace and curly apostrophes are normalized. A match adds a review issue and uses the existing single corrective revision, rather than immediately rejecting the script. A remaining substantive issue after re-review rejects the result. Uncertainty and disputes about the news must still be stated.

Both initial drafts and corrective revisions that exceed the ceiling receive at most one cut before review. The same writer targets about 92% of the ceiling (414 words for a 450-word ceiling), and the result must fit the hard ceiling. In Temporal production, a revision cut runs inside the existing revision Activity; workflow command order is unchanged. Each actual transport attempt retains production admission and accounting.

The writing policy remains `reporting-input-v2`. Existing current-policy publications stay reusable; the length change does not rescript already-prepared stories. New scripts use the new plan and a dialogue identity independent of deprecated duration settings. Frozen operations replay their original ceiling, instructions, output budget and request builders, including older cut/revision/review rules. Historical transcript/audio pairs and listening history remain immutable. Creator publications and literal previews retain their existing reuse rules.

Writer evaluation supports per-variant `frozen` (default) and `current` policies. Current reconstruction accepts automatic story briefs and calls the production spec builder; frame and authored-document inputs are reported as skipped. Reports include evidence/weight length distributions, format mix and known/unknown costs per passed story and minute. Private transcript export remains explicit.

`story-judge-eval` runs this same prompt in an isolated fixture or explicit-budget ledger against frozen rating stories. It reports per-story results, a four-level confusion matrix, exact agreement, false skips and known/unknown costs. Synthetic fixture results establish plumbing only. [Production controls](../production-controls.md#story-judge-evaluation) owns command usage.

Listening preparation saves each approved conversation in a private
reviewed-script cache before exact publication. Failed writing or review leaves
that story unscripted. Publication failure retains approved work under its exact
evidence/cast/writer/cap/context identity. Private scripts never appear in the
library or advance heard coverage. Publication atomically promotes the script
with its immutable manifest, membership and coverage. Preparation leaves the
shared queue pointer and pipeline checkpoint unchanged.

**Station → What airs** exposes depth with a read-only reporting-led length note. One recording has a 1,500-word safety ceiling (ten minutes at 150 words/minute); actual voice pacing varies. New recording stages freeze a chunked rendering policy alongside their attempt allowance. Dialogue speech above 600 words is split at complete turn boundaries and cached per chunk, cast and provider identity. Existing stages retain single-request rendering and their original allowance. Measured chunk sample offsets and turn ranges are retained for speaker mapping. Successful earlier chunks survive later failures. Readers and validators accept up to 48 turns; new generation specs remain capped at 24 during the first rollout release. The generation ceiling is frozen for drafts, cuts and corrections. A later release can raise the single named generation limit after the compatible reader release is the rollback target. Compatible prepared storyline variants retain their immutable script across prompt and length-policy changes, subject to target, explanation, evidence and context validation. Shorter scripts retain the existing single dialogue request. A single oversized turn remains one chunk; mixed PCM sample rates or channel counts are rejected.

Administrator additions to Writer and Reviewer instructions participate in approved-script cache identity; an independently selected Reviewer model also participates. Story grouping owns both relationship assessment and its review, with additions in the exact assessment key. Segues use their own role model and instruction fingerprint in the immutable pair cache; a changed unpinned plan falls back to the cue. Already pinned work retains its original instructions. These edits never mutate published scripts, recordings, heard coverage or approved group snapshots. Optional grouping falls back to separate stories when admission is stopped, outside the funding window, out of budget or the provider fails. Existing cached listening remains available. See [AI models and instructions](../system-settings.md).

Publication freezes segment evidence, development, transcript, context and cast in an immutable queue snapshot. New snapshots contain no spoken handoffs. The scoped script cache uses the story's evidence identity, the v3 cast/writer/prompt fingerprint, cap and context; replay mode does not create a different script. Selection-only changes can reuse conversations. Existing recordings/history remain untouched. A production checkpoint acknowledges only changes present when the run began, leaving later changes pending; a partial edition does not advance that checkpoint.

The feed worker fetches and classifies reporting, including when no listeners
are present. Optional same-event matching can make a bounded admitted model
request during import; any block or failure keeps deterministic matching and
does not fail acquisition. Acquisition never writes edition scripts. Optional [developer preparation](../developer-settings.md) runs separately through the same explicit preparation services for only the top story of stations played in the last seven days.
Automatic editions assemble only already prepared, still-eligible conversations;
a subset cannot acknowledge unwritten reporting. Lineup inspection and admin
pipeline views remain read-only. Creator stations retain explicit publication
and manual running orders.

Active station listening chooses the highest-ranked eligible ready unheard
recording. It prepares zero to two separately ranked pending targets for the
current playback occurrence, including writing, review and speech. The server reads the
saved developer preparation depth (default two) and returns it in selection
responses; depth zero requests missing work at the boundary. Ordinary readiness
polls and pause/resume retain the same requested slots. Cached reads consume no
production slot. Listener ranking omits the producer's coverage-mode score. Requested
order remains stable through ordinary freshness/score drift; an arrival or fresh
breaking story can replace a production target, then take a boundary when ready.
Pending coverage retains its age, unheard state and incoming count while another
ready story plays. Current playback remains pinned.
Cached scripts and recordings are retained. Each boundary names its expected
coverage; the server rejects a stale assertion when current eligibility or
readiness changed the selected candidate. The browser then rereads selection.
Manual owner programming continues to lead within the existing priority classes.
A caught-up station waits without filler, and standalone playback stops after
one story.

## Provider retry policy

Gemini text/review and speech permit at most three transport attempts, including the original request. HTTP 503 and 429 use exponential equal jitter: 10–20 seconds before the second attempt and 20–40 seconds before the third, unless `Retry-After` or Gemini `RetryInfo.retryDelay` requires a longer wait.
Google body advice is bounded to five minutes; malformed or negative advice is
ignored. Only quota metric and limit identifiers are logged, without subjects,
dimensions, descriptions, request/response content or credentials. Both delta-seconds and HTTP dates are honored. Total scheduled waits per request cannot exceed one minute; a wait must also leave at least five seconds before the existing job deadline. A longer `Retry-After` ends the transport retry sequence rather than being shortened. Explicit preparation retains its ten-minute deadline. Recoverable transport or
recording failures retain the between-stories hold and retry in the browser;
operational blocks keep their existing recovery screens. Other transient HTTP statuses retain their shorter exponential jitter. Cancellation interrupts waits. Every dispatched retry retains its existing separate admission reservation and usage accounting; waiting does not reserve an attempt slot. Gemini voicing also shares per-model
request pacing before attempt admission, described in [Providers](../providers.md).

## References

- [Station listening](queue.md)
- [Shared recordings](playback.md)
- [Finite coverage and selection](../finite-listening.md)
