# Listening critique — October 2–3, 2026

The current [boundary playback contract](../finite-listening.md) offers a station default, account override and explicit previews for Bright chime, Station ident, Classic chime and Host segue. The local durations are 1.0, 1.1 and 0.46 seconds with matched active-window levels. The observations below concern the earlier cue and host-segue implementation; they do not establish real-device audibility or a listening review of the new sounds.

**Usable as a local listening prototype; the editorial experience still needs work.** This review exercised native browser playback on the LAN app and compared saved transcripts with their evidence. It measures flow and content; subjective voice personality still needs human listening feedback.

## Short transitions — October 3

Saved **Audio cue / Host segue** preferences now add a quick boundary between stories. The local cue lasts 0.46 seconds. The contextual alternative uses the actual upcoming cast and published story pair; it is cached for other listeners. Missing, late or rejected lines use the cue, or an already cached alternate host line, without delaying the next conversation. Initial playback and manual story changes have no transition.

A real Jules/Puck line lasted **5.76 seconds**: “Let's look at how startups are navigating OpenAI's practical guide for the GPT-6 family of models.” This introduces the guide described in the next published segment. The native LAN check had approximately 5 ms before the line and 14 ms after it, using existing recordings and seeking the first story near its end. Further preparation was blocked in the audit browser to bound cost. These timings verify playback mechanics; they do not establish subjective delivery quality.

Two trial lines were rejected before speech. The valid writing/voice pair cost $0.0019036 estimated; all trial attempts totaled $0.0023378, and cached playback added no attempts. Those costs use saved model rates rather than an invoice. More story pairs are needed to assess acceptance rate and conversational variety. Obsidian's `personal/projects/finalfm/Transitions.md` contains edited versions of the same boundary with a cue and a host line, plus the isolated line. Detailed verification.

## Observed before and after

| Check | Earlier station, 17:46 UTC | Updated station, 18:28 UTC |
| --- | --- | --- |
| Real recordings | 30.16-second update; 22.24-second recap | 68.48-second story; 62.12-second story |
| Boundary | Separate 3.92-second recap announcement | Direct next-story playback, approximately 8 ms gap |
| Preparation | Upcoming stories waited until reached | Next recording ready about 54 seconds before the boundary |
| Transcript | Update said the core reporting was unchanged; recap mostly restated a headline | Standalone explanations, 6–7 turns; no recap/status announcements in the five reviewed scripts |
| New scripts | Mostly 40–91-word coverage | 145–176 words, estimated 58–71 seconds |

There was **no existing 30-second hard cap**. Thin source excerpts and recap-specific writing instructions were producing short scripts. The new default three-minute cap gives the writer room but does not force it to fill missing evidence. It is enforced as a word ceiling; actual voice timing varies.

The live check generated only two story recordings, each with one successful speech attempt. The ledger estimated **$0.0378235 total for those speech requests**, excluding background writing/review and server costs. A third preparation was blocked in this audit browser to bound cost, then playback was paused; fixtures cover normal continued preparation. Cached listeners reuse these recordings. Initial audio preparation still took roughly 15 seconds; one successful boundary does not guarantee gapless playback during upstream delays.

## Changes made

- Continuous queue batches visit remaining eligible stories before repeating; incoming conversations join at a story boundary.
- Replays reuse the full conversation instead of generating an empty recap. New snapshots have no spoken handoffs.
- One successor is generated/preloaded only during active listening; pause/cancel cannot permit late autoplay.
- Per-station cap defaults to three minutes, configurable from one to ten under Edit curation.
- Fuller RSS/Atom embedded content is retained when supplied, instead of discarding it for a description.
- Structured output now constrains speaker IDs to the saved cast after a real invalid-host response was rejected. Citation/review guards remain enforced.

## What still needs improvement

1. **Evidence depth.** Current default feeds often supply only short descriptions. The reviewed Google roundup had nine words of primary evidence; its conversation discussed the existence of an index rather than the underlying announcements. Retrieve article details and build attributable multi-source fact briefs before expecting consistently useful longer segments.
2. **Story identity and updates.** Near-identical excerpts under different headlines can remain separate stories and reappear through related context. Text novelty is not a reliable measure of a meaningful factual change. Inspect report/story revisions, then improve semantic matching and explicit change summaries.
3. **Context quality.** Topic overlap can pull in adjacent reporting that distracts from the main story. The displayed source list includes related context; those sources are not necessarily independent corroboration of the main event.
4. **Conversation quality.** Some replies still agree or discuss what the excerpt lacks. Model review approved these scripts; that does not prove they are informative or independently verified. Evaluate against concrete sourced facts, follow-up quality and human listening feedback.
5. **Public radio semantics.** Each browser still has its own playhead. Shared recordings are implemented; synchronized public playout, joining mid-broadcast and listener-specific elaborations remain future work.

Next priority: richer story evidence and fact briefs, with a meaningful-change summary for updates. Use [Admin](admin.md) to trace a fetch → exact report version → story revision → transcript → saved queue, alongside Admin → System settings costs.

[Queue diagram](queue.md) · [Production](production.md) · Roadmap.
