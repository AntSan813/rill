import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import {
  ArrowSquareOut,
  CaretRight,
  Check,
  SkipBack,
  SkipForward,
  SpeakerHigh,
  SpeakerSlash,
  Square,
} from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { PlayPauseIcon } from "@/components/play-pause-icon";
import { Badge } from "@/components/ui/badge";
import { transcriptDisclosure } from "@/lib/provenance";
import { storyHueStyle } from "@/lib/story-hues";
import { hostSlot } from "@/lib/voice-levels";
import { readMotion, reducedMotion, useReducedMotion } from "@/lib/motion";
import { useStoryArrivals } from "@/hooks/use-story-arrivals";
import { CreatorReview } from "@/components/creator-review";
import { StoryReferences } from "@/components/story-references";
import { FullerEvidenceReadback } from "@/components/fuller-evidence";
import { revealStoryReference, storyReferenceAnchor } from "@/lib/story-reference-links";
import { Slider } from "@/components/ui/slider";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { SelectionDetails } from "@/components/selection-details";
import { StoryCover } from "@/components/story-cover";
import { olderStoryLabel, upNextLabel, upNextState, type UpNextState } from "@/lib/up-next";
import {
  clock,
  published,
  type Entry,
  type Article,
  type Segment,
  type Story,
  type Selection,
} from "@/lib/api";
import type { Player } from "@/hooks/use-player";
import type { StationCandidate } from "@/lib/finite-api";

/** Three bars that move while the story is audible and rest while it is paused. */
export function AirIndicator({ playing }: { playing: boolean }) {
  return <span className={`queue-air-indicator ${playing ? "is-playing" : ""}`} aria-hidden="true"><i/><i/><i/></span>;
}

export function Coverage({
  mode,
  breaking = false,
}: {
  mode: string;
  breaking?: boolean;
}) {
  return breaking ? (
    <Badge className="coverage breaking">Breaking update</Badge>
  ) : (
    <Badge variant="outline" className={`coverage ${mode}`}>
      {mode === "recap"
        ? "Replay"
        : mode === "update"
          ? "Updated story"
          : "Story"}
    </Badge>
  );
}
export function Controls({
  player,
  compact = false,
}: {
  player: Player;
  compact?: boolean;
}) {
  const playing = player.phase === "playing",
    preparing = player.phase === "preparing", waiting = player.phase === "waiting";
  const label = player.adBreak ? player.phase === "paused" ? "Play advertisement" : "Pause advertisement" : waiting ? "Pause waiting" : player.phase === "blocked" ? "Retry recording" : preparing
    ? "Cancel audio preparation"
    : playing
      ? "Pause"
      : player.recorded
        ? "Play"
        : "Play preview";
  const rates = [1, 1.25, 1.5, 1.75, 2];
  return (
    <div className={`playback-controls ${compact ? "compact-controls" : ""}`}>
      <Button
        variant="ghost"
        size="icon"
        className="transport-skip"
        aria-label="Previous story"
        disabled={!!player.adBreak || !player.entry || player.index === 0}
        onClick={() => player.jump(player.index - 1)}
      >
        <SkipBack weight="fill" />
      </Button>
      <Button
        variant="outline"
        className="transport-play"
        aria-label={label}
        data-audible={playing && player.audible && !player.adBreak}
        data-preparing={preparing && !player.adBreak}
        disabled={!player.entry && !waiting && !preparing && !player.nextEdition}
        onClick={player.toggle}
      >
        <PlayPauseIcon playing={playing || preparing || waiting} />
      </Button>
      <Button
        variant="ghost"
        size="icon"
        className="transport-skip"
        aria-label="Next story"
        disabled={!!player.adBreak || !player.entry || player.nextEdition || !player.station && player.index + 1 >= player.queue.length}
        onClick={player.skip}
      >
        <SkipForward weight="fill" />
      </Button>
      {player.station && <Button variant="ghost" size="icon" className="transport-stop" aria-label="Stop listening" disabled={player.phase==="idle"} onClick={player.stop}><Square weight="fill"/></Button>}
      {player.adBreak?.kind === "network" && player.adBreak.skippable && <Button variant="outline" onClick={player.continueAd}>Skip ad</Button>}
      {!compact && (
        <Button
          variant="outline"
          className="speed-button"
          aria-label={`Playback speed ${player.rate}x`}
          onClick={() =>
            player.setRate(
              rates[(rates.indexOf(player.rate) + 1) % rates.length],
            )
          }
        >
          {player.rate}×
        </Button>
      )}
    </div>
  );
}
export function Progress({
  player,
  compact = false,
}: {
  player: Player;
  compact?: boolean;
}) {
  return (
    <div className={`progress-control ${compact ? "progress-compact" : ""}`}>
      <Slider
        aria-label="Playback position"
        min={0}
        max={Math.max(player.duration, 1)}
        step={0.1}
        value={[Math.min(player.elapsed, Math.max(player.duration, 1))]}
        onValueChange={(value) => player.seek(value[0])}
        disabled={
          !!player.adBreak || !player.recorded || !player.entry || player.phase === "preparing" || player.nextEdition || player.transition
        }
      />
      <span className="time-display">
        {clock(player.elapsed)}{" "}
        <span>
          / {player.recorded ? "" : "~"}
          {clock(player.duration)}
        </span>
      </span>
    </div>
  );
}
export function Volume({ player }: { player: Player }) {
  return (
    <div className="volume-control">
      <Button
        variant="ghost"
        size="icon"
        aria-label={player.volume === 0 ? "Unmute" : "Mute"}
        onClick={() => player.setVolume(player.volume === 0 ? 0.8 : 0)}
      >
        {player.volume === 0 ? <SpeakerSlash /> : <SpeakerHigh />}
      </Button>
      <Slider
        aria-label="Volume"
        value={[player.volume]}
        min={0}
        max={1}
        step={0.05}
        onValueChange={(value) => player.setVolume(value[0])}
      />
    </div>
  );
}
type QueueRow = { key: string; storyID: string; arrivalID: string; title: string; status: "played" | "current" | "queued"; meta: string; ageLabel?: string | null; description?: string; state?: UpNextState; playable: boolean; play: () => void; sources: () => void; sourcesAvailable: boolean };

/** The stories in the order they will play: the one on air, then the station's
 * selection for this listener. Completed stories fold into Already heard. */
export function Queue({
  stationID,
  arrivalsLoaded = true,
  entries,
  played,
  startIndex,
  activeIndex,
  playing,
  onPlay,
  onReplay,
  onSources,
  onLibrary,
  upcoming = [], onUpcomingPlay, onUpcomingRead,
  recordingsRequired = true,
  advertisement,
}: {
  stationID?: string;
  arrivalsLoaded?: boolean;
  entries: Entry[];
  played: Player["played"];
  startIndex: number;
  activeIndex: number | undefined;
  playing: boolean;
  onPlay: (index: number) => void;
  onReplay: (entry: Entry) => void;
  onSources: (segment: Segment, station?: string) => void;
  onLibrary: () => void;
  upcoming?: StationCandidate[];
  onUpcomingPlay?: (candidate: StationCandidate) => void;
  onUpcomingRead?: (candidate: StationCandidate) => void;
  /** Whether a story needs its recording before it can play (false with device voices). */
  recordingsRequired?: boolean;
  advertisement?: { sponsor: string; elapsed: number; duration: number };
}) {
  const list = useRef<HTMLDivElement>(null);
  const marker = useRef<{ stationID?: string; id: string; bounds: DOMRect } | null>(null);
  const markerSlide = useRef<Animation | null>(null);
  const queueID = useId();
  const [heardOpen, setHeardOpen] = useState(false);
  const arrivalID = (entry: Entry) => (entry.coverage || entry.item?.coverage)?.coverage_id || entry.segment.story_id;
  const entryRow = (entry: Entry, key: string, status: QueueRow["status"], play: () => void): QueueRow => {
    const sourceCount = (entry.segment.reporting_sources ?? entry.segment.sources).length;
    return { key, storyID: entry.segment.story_id, arrivalID: arrivalID(entry), title: entry.segment.title, status, playable: true, play, sourcesAvailable: true,
      ageLabel: olderStoryLabel({ older: entry.older, first_eligible_at: (entry.coverage || entry.item?.coverage)?.first_eligible_at }),
      meta: `~${clock(entry.segment.estimated_seconds)} · ${sourceCount} ${sourceCount === 1 ? "source" : "sources"}`,
      sources: () => onSources(entry.segment, (entry.coverage || entry.item?.coverage)?.station_id) };
  };
  const heard = played.map(item => entryRow(item.entry, `played-${item.key}`, "played", () => onReplay(item.entry)));
  const lineup: QueueRow[] = [
    ...entries.slice(startIndex).map((entry, offset) => entryRow(entry, `queued-${offset + startIndex}-${entry.segment.id}`, offset + startIndex === activeIndex ? "current" : "queued", () => onPlay(offset + startIndex))),
    ...upcoming.map(candidate => {
      const state = upNextState(candidate, recordingsRequired);
      return { key: `upcoming-${candidate.coverage_id}`, storyID: candidate.story_id, arrivalID: candidate.coverage_id, title: candidate.title, status: "queued" as const,
        meta: state === "waiting" ? candidate.preparation?.message || "Preparation will resume automatically." : state === "unavailable" ? candidate.preparation?.message || "This story could not finish preparation." : (candidate.selection?.publishers || []).join(", "), description: candidate.preparation?.message,
        state, ageLabel: olderStoryLabel(candidate), playable: state !== "unavailable" && candidate.script_ready && !!candidate.segment_id,
        play: () => onUpcomingPlay?.(candidate), sources: () => onUpcomingRead?.(candidate), sourcesAvailable: !!candidate.segment_id };
    }),
  ];
  useLayoutEffect(() => {
    const current = list.current?.querySelector<HTMLElement>('[data-story-status="current"] .queue-air-indicator');
    const id = entries[activeIndex ?? -1]?.segment.id;
    if (reducedMotion()) markerSlide.current?.cancel();
    if (!current || !id) return;
    const before = marker.current, bounds = current.getBoundingClientRect();
    marker.current = { stationID, id, bounds };
    if (!before || before.stationID !== stationID || before.id === id || reducedMotion()) return;
    const motion = readMotion(current);
    markerSlide.current?.cancel();
    markerSlide.current = current.animate([{ transform: `translate(${before.bounds.left - bounds.left}px, ${before.bounds.top - bounds.top}px)` }, { transform: "none" }], { duration: motion.standard, easing: motion.easeMove });
    markerSlide.current.id = "current-story-marker";
  });
  useStoryArrivals(list, stationID, [...heard, ...lineup].map(row => row.arrivalID), markerSlide, undefined, arrivalsLoaded);
  useLayoutEffect(() => () => markerSlide.current?.cancel(), []);
  useEffect(()=>{
    const container = list.current;
    const current = container?.querySelector<HTMLElement>('[data-story-status="current"]');
    if (!container || !current || container.scrollHeight <= container.clientHeight || getComputedStyle(container).overflowY !== "auto") return;
    const bounds = container.getBoundingClientRect(), item = current.getBoundingClientRect();
    if (item.top < bounds.top || item.bottom > bounds.bottom) container.scrollTo({top:container.scrollTop + item.top - bounds.top - 64,behavior:window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth"});
  },[activeIndex,entries,played.length]);
  let position = 0;
  const row = (value: QueueRow) => {
    const describedBy = `${queueID}-${value.key}-status`;
    const place = value.status === "queued" ? ++position : 0;
    return (
      <li
        key={value.key}
        className={value.status === "current" ? "queue-active" : value.status === "played" ? "queue-played" : ""}
        data-story-status={value.status}
        data-arrival-id={value.arrivalID}
      >
        <button
          className="queue-story"
          disabled={!!advertisement || !value.playable}
          onClick={value.play}
          aria-label={`${value.status === "played" ? "Replay" : "Play"} story: ${value.title}`}
          aria-current={value.status === "current" ? "true" : undefined}
          aria-describedby={describedBy}
        >
          <span className="queue-position" aria-hidden="true">{value.status === "current" ? <AirIndicator playing={playing} /> : place || null}</span>
          <StoryCover identity={value.storyID} />
          <span className="queue-copy">
            <span className="sr-only" id={describedBy}>{value.status === "played" ? "Played" : value.status === "current" ? "Current story" : "Queued"}.{value.state && ` ${upNextLabel[value.state]}.`}{value.ageLabel && ` ${value.ageLabel}.`}{value.description && ` ${value.description}`}</span>
            <strong>{value.title}</strong>
            <span className="queue-meta">
              {value.state && <span className="queue-state" data-state={value.state} aria-hidden="true">{value.state === "ready" ? <Check weight="bold" /> : value.state !== "unavailable" ? <i /> : null}{upNextLabel[value.state]}</span>}
              {value.ageLabel && <span>{value.ageLabel}</span>}
              {value.meta && <span>{value.meta}</span>}
            </span>
          </span>
        </button>
        <Button variant="ghost" size="icon" className="queue-source" disabled={!value.sourcesAvailable} aria-label={`Sources for ${value.title}`} onClick={value.sources}>
          <ArrowSquareOut />
        </Button>
      </li>
    );
  };
  return (
    <aside className="show-queue" aria-label="Up next">
      <div className="queue-heading">
        <h2>Up next</h2>
      </div>
      <div className="queue-scroll" ref={list}>
        {advertisement && <div className="queue-empty"><strong>Advertisement · {advertisement.sponsor}</strong><progress aria-label="Sponsor spot progress" max={advertisement.duration || 1} value={advertisement.elapsed} /></div>}
        {lineup.length ? <ol className="queue-list">{lineup.map(row)}</ol> : <p className="queue-empty">Nothing new yet.</p>}
        {heard.length > 0 && <div className="queue-heard">
          <button className="heard-toggle" aria-expanded={heardOpen} aria-controls={`${queueID}-heard`} onClick={() => setHeardOpen(open => !open)}>
            <CaretRight />Already heard<span className="heard-count" aria-label={`${heard.length} ${heard.length === 1 ? "story" : "stories"}`}>{heard.length}</span>
          </button>
          <ol className="queue-heard-list" id={`${queueID}-heard`} hidden={!heardOpen}>{heard.map(row)}</ol>
        </div>}
      </div>
      <button className="library-shortcut" onClick={onLibrary}>
        All stories <CaretRight />
      </button>
    </aside>
  );
}
function SourceList({ sources, citedIDs, host }: { sources: Article[]; citedIDs: Set<string>; host: 0 | 1 | null }) {
  return <ul className="source-list">{sources.map(source => <li key={source.id} className={citedIDs.has(source.id) ? "source-cited" : undefined} data-host={host ?? undefined}>
    <span className="publisher-line"><strong>{source.publisher}</strong><time dateTime={source.published_at}>{published(source.published_at)}</time></span>
    <a href={source.url} target="_blank" rel="noopener noreferrer">{source.title}<ArrowSquareOut /></a>
    {source.excerpt && <p>{source.excerpt}</p>}
    <FullerEvidenceReadback value={source.fuller_evidence} />
  </li>)}</ul>;
}

function Transcript({ activeTurn, host, readerScrolled, children }: { activeTurn: number; host: 0 | 1 | null; readerScrolled: RefObject<number>; children: ReactNode }) {
  const transcript = useRef<HTMLDivElement>(null);
  const highlight = useRef<HTMLDivElement>(null);
  const noMotion = useReducedMotion();
  useLayoutEffect(() => {
    const container = transcript.current, marker = highlight.current;
    const turn = container?.querySelector<HTMLElement>(".turn-active");
    if (!container || !marker || !turn) return;
    // Center first so scrolling and the highlight never move independently.
    if (performance.now() - readerScrolled.current >= 4000) turn.scrollIntoView({ block: "center", behavior: "instant" });
    const place = (glide: boolean) => {
      const transform = `translateY(${turn.offsetTop}px)`, height = `${turn.offsetHeight}px`;
      const moved = marker.style.transform !== transform || marker.style.height !== height;
      if (!moved && !noMotion) return;
      const before = getComputedStyle(marker);
      const from = { transform: before.transform, height: before.height };
      marker.getAnimations().forEach(animation => animation.cancel());
      marker.style.transform = transform;
      marker.style.height = height;
      if (!moved || !glide || noMotion || !parseFloat(from.height)) return;
      const motion = readMotion(marker);
      marker.animate([from, { transform, height }], { duration: motion.standard, easing: motion.easeMove });
    };
    place(true);
    const resized = new ResizeObserver(() => place(false));
    resized.observe(container);
    resized.observe(turn);
    return () => resized.disconnect();
  }, [activeTurn, noMotion]);
  const noteReaderScroll = () => { readerScrolled.current = performance.now(); };
  useEffect(() => {
    const scrollKeys = new Set(["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "]);
    const keyed = (event: KeyboardEvent) => { if (scrollKeys.has(event.key)) noteReaderScroll(); };
    document.addEventListener("keydown", keyed);
    return () => document.removeEventListener("keydown", keyed);
  }, []);
  return <div className="transcript" ref={transcript} onWheel={noteReaderScroll} onTouchMove={noteReaderScroll}>
    {activeTurn >= 0 && <div className="transcript-highlight" ref={highlight} data-host={host ?? undefined} aria-hidden="true" />}
    {children}
  </div>;
}

export function Evidence({
  segment,
  story,
  activeTurn = -1,
  selection,
  administrator = false,
}: {
  segment?: Segment;
  story?: Story;
  activeTurn?: number;
  selection?: Selection;
  administrator?: boolean;
}) {
  const sources = segment?.reporting_sources ?? segment?.sources ?? story?.sources ?? [];
  const memories = segment?.memories || [];
  const citations = [...(segment?.sources || []), ...sources, ...memories.flatMap(memory => memory.sources)];
  const spoken = segment?.turns[activeTurn];
  const citedIDs = new Set(spoken?.source_ids);
  const speakingHost = hostSlot(segment?.hosts.map(host => host.id) || [], spoken?.host_id);
  const reportingIDs = new Set(sources.map(source => source.id));
  const memoryIDs = new Set(memories.flatMap(memory => memory.sources.map(source => source.id)));
  const backgroundSources = segment?.sources.filter(source => !reportingIDs.has(source.id) && !memoryIDs.has(source.id)) || [];
  const hasBackground = !!(memories.length || backgroundSources.length);
  const storyReferences = segment?.story_references || [];
  const referenceScope = useId();
  const readerScrolled = useRef(-Infinity);
  const [tab, setTab] = useState("sources");
  useEffect(() => { setTab("sources"); }, [segment?.id, story?.id]);
  const hasContext = !!segment?.context || !!segment?.references?.length || !!storyReferences.length;
  const hostNames = new Map(
    segment?.hosts?.map((host) => [host.id, host.name]) || [],
  );
  return (
    <Tabs value={tab} onValueChange={setTab} className="evidence-tabs" style={storyHueStyle(segment?.story_id || story?.id)}>
      <TabsList variant="line" aria-label="Story details">
        <TabsTrigger value="sources">
          Sources <span className="tab-count">{sources.length}</span>
        </TabsTrigger>
        {segment && <TabsTrigger value="transcript">
          Transcript
        </TabsTrigger>}
        {hasBackground && <TabsTrigger value="background">Related coverage</TabsTrigger>}
        {hasContext && <TabsTrigger value="context">Author notes</TabsTrigger>}
        {administrator && selection && <TabsTrigger value="selection">Why this story</TabsTrigger>}
      </TabsList>
      <TabsContent value="sources">
        {!sources.length && <p className="evidence-note">This story has no linked reporting.</p>}
        <SourceList sources={sources} citedIDs={citedIDs} host={speakingHost} />
      </TabsContent>
      <TabsContent value="transcript">
        <p className="evidence-note">
          {transcriptDisclosure(segment?.review)}
        </p>
        {segment?.source_review && <CreatorReview review={segment.review} sourceReview={segment.source_review} />}
        <Transcript activeTurn={spoken ? activeTurn : -1} host={speakingHost} readerScrolled={readerScrolled}>
          {segment?.turns.map((turn, index) => {
            const links = [...new Set(turn.source_ids)].map(id => ({ id, reference: storyReferences.find(value => value.id === id), source: citations.find(source => source.id === id) })).filter(link => link.reference || link.source);
            return (
              <div
                className={`transcript-turn ${index === activeTurn ? "turn-active" : ""}`}
                data-host={hostSlot(segment.hosts.map(host => host.id), turn.host_id) ?? undefined}
                key={index}
              >
                <span className="speaker-monogram" aria-hidden="true">
                  {(hostNames.get(turn.host_id) || turn.host_id)
                    .slice(0, 1)
                    .toUpperCase()}
                </span>
                <div>
                  <strong>{hostNames.get(turn.host_id) || turn.host_id}</strong>
                  <p>{turn.text}</p>
                  {links.length > 0 && (
                    <span className="turn-citations">
                      {links.map(({ id, reference, source }) => {
                        if (reference) return <a key={id} href={`#${encodeURIComponent(storyReferenceAnchor(referenceScope, id))}`} onClick={event => { event.preventDefault(); setTab("context"); requestAnimationFrame(() => revealStoryReference(referenceScope, id)); }}>{reference.title}</a>;
                        return source ? (
                          <a
                            href={source.url}
                            key={id}
                            target="_blank"
                            rel="noopener noreferrer"
                          >
                            {source.publisher}
                            <ArrowSquareOut />
                          </a>
                        ) : null;
                      })}
                    </span>
                  )}
                </div>
              </div>
            );
          })}
        </Transcript>
      </TabsContent>
      {hasBackground && <TabsContent value="background">

        {memories.map(memory => <section className="related-coverage" key={memory.story_id}>
          <h3>{memory.title}</h3><time dateTime={memory.as_of}>{published(memory.as_of)}</time>
          {memory.summary && <p className="evidence-note">{memory.summary}</p>}
          <SourceList sources={memory.sources} citedIDs={citedIDs} host={speakingHost} />
        </section>)}
        {!!backgroundSources.length && <section className="related-coverage"><h3>Other reporting</h3><SourceList sources={backgroundSources} citedIDs={citedIDs} host={speakingHost} /></section>}
      </TabsContent>}
      {hasContext && <TabsContent value="context"><h3>Author notes</h3>{segment?.context && <p className="evidence-note publication-context-text">{segment.context}</p>}<ul className="source-list">{segment?.references?.map((reference,index)=><li key={reference.id||index}><a href={reference.url} target="_blank" rel="noopener noreferrer">{reference.title}<ArrowSquareOut/></a></li>)}</ul><StoryReferences values={storyReferences} scope={referenceScope} /></TabsContent>}
      {administrator && selection && <TabsContent value="selection"><SelectionDetails selection={selection}/></TabsContent>}
    </Tabs>
  );
}
