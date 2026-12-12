import { useLayoutEffect, useMemo, useRef, type CSSProperties, type RefObject } from "react";
import { ArrowRight, Headphones, Newspaper, Pause, PencilSimpleLine, Play, WarningCircle } from "@phosphor-icons/react";
import { PlayerStylePreview } from "@/components/player-style-preview";
import { ClosingCard, HowItWorks, ListenerFeatures, type Step } from "@/components/public-sections";
import { audioAdTitle, StationDisplayAd } from "@/components/station-ads";
import { Button } from "@/components/ui/button";
import { useGuestPlayer, useRecordingFeed, type GuestEntry } from "@/hooks/use-guest-player";
import { usePublicStations } from "@/hooks/use-public-stations";
import type { StageFeed } from "@/hooks/use-stage-loop";
import type { GoogleAdConfig, ListenerAdPolicy } from "@/lib/advertising-api";
import { useReducedMotion } from "@/lib/motion";
import type { PlayerStyle } from "@/lib/models";
import { defaultPlayerStyle } from "@/lib/player-styles";
import { publicLanding } from "@/lib/public-content";
import { publicStationPath } from "@/lib/public-listening";
import { storyCover } from "@/lib/story-cover";
import "@/components/public-landing.css";

/** The crate shows at most five stories; the middle one is the newest. */
const CRATE_SIZE = 5;
/** Player style by position from the middle card, so the newest story wears the default style. */
const CRATE_STYLES: Record<number, PlayerStyle> = { [-2]: "lines", [-1]: "neon", 0: defaultPlayerStyle, 1: "cover", 2: "lines" };
const NO_NAMES = ["", ""] as const;

/** The newest recordings across public stations, newest first, each with its station's play order. */
function useCrateEntries() {
  const { details, state, retry } = usePublicStations(3);
  const entries = useMemo(() => details
    .flatMap(detail => detail.segments.map(recording => ({ recording, station: detail.station, queue: detail.segments })))
    .sort((a, b) => b.recording.published_at.localeCompare(a.recording.published_at))
    .slice(0, CRATE_SIZE), [details]);
  return { entries, state, retry };
}

/** One icon per step, in the order the shared copy lists them. */
const STEP_ICONS = [Newspaper, PencilSimpleLine, Headphones];
const steps: Step[] = publicLanding.steps.map((step, index) => ({ ...step, icon: STEP_ICONS[index] ?? Headphones }));

type Pose = { x: number; y: number; r: number; s: number; o: number };
const ease = (t: number) => t < .5 ? 4 * t * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2;
const window01 = (p: number, from: number, to: number) => Math.min(1, Math.max(0, (p - from) / (to - from)));
/** Scroll progress at which each arrangement is fully in place, and when the next one starts:
 * the crate, the stack beside the listener text, then the front three cards dealt into the feature tiles. */
const ARRANGEMENTS = [[0, .05], [.28, .5], [.76, 1]] as const;
/** The dealt cards land here; from then on a short timed fade, not the scroll, hands each one over to its tile's picture,
 * so stopping mid-scroll never leaves the swap half done. */
const LANDED = ARRANGEMENTS[2][0];

/** A feature tile's picture, as its centre from the stage's centre and its size. */
type Slot = { x: number; y: number; width: number; height: number };
/** Measured stage geometry: card size, where each text block ends from the stage's top, and the tiles' pictures. Phones put cards under the text. */
type Stage = { width: number; height: number; size: number; narrow: boolean; heroEnd: number; busyEnd: number; slots: Slot[] };
/** Which tile each front card is dealt into, by position from the middle. The front card wears the mark in its ring
 * and lands in the middle tile, which shows the mark in its voice ring; no two cards cross. */
const DEALT: Record<number, number> = { [-1]: 0, 0: 1, 1: 2 };

/** Where a card sits in an arrangement: 0 the crate, 1 the stack beside the listener text, 2 dealt into the feature tiles. */
function pose(arrangement: number, index: number, count: number, { width, height, size, narrow, heroEnd, busyEnd, slots }: Stage): Pose {
  const middle = Math.floor((count - 1) / 2), offset = index - middle, distance = Math.abs(offset);
  if (arrangement === 0) {
    // The crate starts just below the headline; on wide screens it runs off the bottom edge.
    const front = narrow ? 1.1 : 1.15, top = heroEnd + (narrow ? 28 : 44);
    return { x: offset * size * (narrow ? .56 : .66), y: top + size * front / 2 - height / 2 + distance * size * (narrow ? .12 : .1), r: offset * (narrow ? 9 : 8), s: distance ? (narrow ? .86 : .92) : front, o: 1 };
  }
  const stack = narrow
    ? { x: offset * 7, y: busyEnd + 40 + size * .53 - height / 2 - offset * 6, r: offset * 2.5, s: distance ? .96 : 1.06, o: 1 }
    : { x: width * .2 + offset * 12, y: 16 - offset * 9, r: offset * 2.5, s: distance ? 1.3 : 1.45, o: 1 };
  if (arrangement === 1) return stack;
  const slot = slots[DEALT[offset] ?? -1];
  // The cards that aren't dealt slip down out of the way as they fade.
  return slot ? { x: slot.x, y: slot.y, r: 0, s: Math.min(slot.width, slot.height) / size, o: 1 } : { ...stack, y: stack.y + size * .5, s: stack.s * .8, o: 0 };
}

function blend(a: Pose, b: Pose, t: number): Pose {
  const mix = (x: number, y: number) => x + (y - x) * t;
  return { x: mix(a.x, b.x), y: mix(a.y, b.y), r: mix(a.r, b.r), s: mix(a.s, b.s), o: mix(a.o, b.o) };
}

/** Drives the crate from the public page's scroll position, writing styles directly so scrolling never re-renders React. */
function useCrateMotion(root: RefObject<HTMLDivElement | null>, count: number, scrolling: boolean, revision: string) {
  useLayoutEffect(() => {
    const element = root.current, scroller = element?.closest<HTMLElement>(".public-scroll");
    if (!element || !scroller) return;
    const stage = element.querySelector<HTMLElement>(".crate-stage")!;
    let frame = 0;
    const draw = () => {
      frame = 0;
      const width = stage.clientWidth, height = scroller.clientHeight, narrow = width < 700;
      const size = narrow ? Math.min(width * .5, height * .32) : Math.min(Math.max(width * .2, 200), height * .36, 320);
      // Layout offsets ignore the panels' fade transforms, so cards don't drift while text fades.
      const bottom = (selector: string) => {
        const node = element.querySelector<HTMLElement>(selector);
        let end = node ? node.offsetHeight : 0;
        for (let at: HTMLElement | null = node; at && at !== stage; at = at.offsetParent as HTMLElement | null) end += at.offsetTop;
        return end;
      };
      // Each tile's picture, from the same layout offsets; a phone's sideways tile scroll moves them.
      const slots = [...element.querySelectorAll<HTMLElement>('[data-panel="features"] .feature-visual')].map(node => {
        let x = node.offsetWidth / 2, y = node.offsetHeight / 2;
        for (let at: HTMLElement | null = node; at && at !== stage; at = at.offsetParent as HTMLElement | null) { x += at.offsetLeft; y += at.offsetTop; }
        x -= node.closest<HTMLElement>(".feature-tiles")?.scrollLeft ?? 0;
        return { x: x - width / 2, y: y - height / 2, width: node.offsetWidth, height: node.offsetHeight };
      });
      const geometry: Stage = { width, height, size, narrow, heroEnd: bottom(".crate-hero"), busyEnd: bottom('[data-panel="busy"]'), slots };
      element.style.setProperty("--stage-h", `${height}px`);
      const dealing = element.hasAttribute("data-dealing");
      // The tiles sit centred in the stage; the next section rises into the empty band below them instead of waiting for the stage to scroll away.
      const tiles = dealing ? bottom('[data-panel="features"] .features') : height;
      element.style.setProperty("--crate-tail", `${Math.max(0, height - tiles)}px`);
      element.style.setProperty("--card-size", `${size}px`);
      const travel = scrolling ? Math.max(1, element.offsetHeight - height) : 1;
      const p = scrolling ? Math.min(1, Math.max(0, (scroller.scrollTop - element.offsetTop) / travel)) : 0;
      let from = 0, to = 0, t = 0;
      for (let index = 0; index < ARRANGEMENTS.length - 1; index++) {
        const [, leave] = ARRANGEMENTS[index], [arrive] = ARRANGEMENTS[index + 1];
        if (p >= leave && p < arrive) { from = index; to = index + 1; t = ease(window01(p, leave, arrive)); break; }
        if (p >= arrive) { from = to = index + 1; }
      }
      const arrangement = t > .5 ? to : from;
      element.dataset.arrangement = String(arrangement);
      // Once dealt, each card fades as its tile's own picture comes in.
      // Reduced motion never deals, so its cards stay in the crate, fully visible.
      const landed = scrolling && p >= LANDED;
      element.toggleAttribute("data-landed", landed);
      element.querySelectorAll<HTMLElement>(".crate-card").forEach((card, index) => {
        const value = blend(pose(from, index, count, geometry), pose(to, index, count, geometry), t);
        card.style.transform = `translate(-50%, -50%) translate(${value.x}px, ${value.y}px) rotate(${value.r}deg) scale(${value.s})`;
        // Cards that aren't dealt are gone before the tiles appear, so their titles never cross the tiles' text.
        const undealt = DEALT[index - Math.floor((count - 1) / 2)] === undefined;
        card.style.opacity = String(from === 1 && to === 2 && undealt ? 1 - window01(t, 0, .35) : value.o);
        // Only the crate's own arrangement plays stories; later arrangements are illustration.
        card.inert = arrangement !== 0;
      });
      const fade = (name: string, inFrom: number, inTo: number, outFrom = 2, outTo = 3) => {
        const panel = element.querySelector<HTMLElement>(`[data-panel="${name}"]`);
        if (!panel) return;
        const visible = Math.min(window01(p, inFrom, inTo), 1 - window01(p, outFrom, outTo));
        panel.style.opacity = String(visible);
        panel.style.transform = `translateY(${(1 - visible) * 24}px)`;
        panel.inert = visible < .5;
      };
      if (scrolling) {
        fade("hero", -1, 0, .02, .16);
        // Without recordings there are no tiles to deal into, so the listener text stays until the stage scrolls away.
        // The listener text is gone before the cards leave the stack, and the tiles appear as the cards approach them.
        if (dealing) fade("busy", .17, .27, .42, .5); else fade("busy", .17, .27);
        fade("features", .6, .74);
        const features = element.querySelector<HTMLElement>('[data-panel="features"]');
        if (features) {
          // The tiles' text is readable as soon as it's shown; their animations start from the beginning once their pictures are in.
          features.toggleAttribute("data-held", !landed);
        }
      } else element.querySelectorAll<HTMLElement>("[data-panel]").forEach(panel => {
        // Turning on reduced motion mid-visit must not leave a section faded out.
        panel.style.opacity = ""; panel.style.transform = ""; panel.inert = false;
      });
    };
    const request = () => { if (!frame) frame = requestAnimationFrame(draw); };
    draw();
    scroller.addEventListener("scroll", request, { passive: true });
    const resize = new ResizeObserver(request);
    resize.observe(scroller);
    return () => { cancelAnimationFrame(frame); scroller.removeEventListener("scroll", request); resize.disconnect(); };
  }, [root, count, scrolling, revision]);
}

function CrateCard({ entry, offset, playing, recording, onPlay, index, disabled }: { entry: GuestEntry; offset: number; playing: boolean; recording?: StageFeed; onPlay: () => void; index: number; disabled?: boolean }) {
  const cover = storyCover(entry.recording.story_id ?? "");
  return <div className="crate-card" data-playing={playing || undefined} style={{ zIndex: 10 - Math.abs(offset), "--card-deep": cover.deep, "--card-mid": cover.mid } as CSSProperties}>
    <div className="crate-card-lift">
      <button className="crate-card-face" onClick={onPlay} disabled={disabled} aria-label={`${playing ? "Pause" : "Play"} ${entry.recording.title}`}>
        <PlayerStylePreview style={CRATE_STYLES[offset] ?? defaultPlayerStyle} phase="playing" hosts={NO_NAMES} cover={entry.recording.story_id ?? ""} offset={index * 23} recording={recording} />
        <span className="crate-card-title"><strong>{entry.recording.title}</strong><small>{entry.station.name}</small></span>
        <span className="crate-card-state" aria-hidden="true">{playing ? <Pause weight="fill" /> : <Play weight="fill" />}</span>
      </button>
    </div>
  </div>;
}

export function PublicLanding({ adPolicy, display }: { adPolicy: ListenerAdPolicy | null; display: GoogleAdConfig | null }) {
  const { entries, state, retry } = useCrateEntries();
  const player = useGuestPlayer(adPolicy, undefined, entry => {
    const slot = order.findIndex(item => item.recording.id === entry.recording.id && item.station.id === entry.station.id);
    return slot < 0 ? defaultPlayerStyle : CRATE_STYLES[slot - middle] ?? defaultPlayerStyle;
  });
  const reduced = useReducedMotion();
  const scrolling = !reduced;
  const root = useRef<HTMLDivElement>(null);
  useCrateMotion(root, state.state === "loading" ? CRATE_SIZE : entries.length, scrolling, entries.map(entry => entry.recording.id).join());
  const middle = Math.floor((entries.length - 1) / 2);
  const newest = entries[0];
  // The newest story sits in the middle of the crate; the rest alternate outward, left first.
  const slots = [middle];
  for (let distance = 1; slots.length < entries.length; distance++) slots.push(...[middle - distance, middle + distance].filter(slot => slot >= 0 && slot < entries.length));
  const order: GuestEntry[] = [];
  entries.forEach((entry, newest) => { order[slots[newest]] = entry; });
  const playingID = player.status === "playing" || player.status === "waiting" ? player.entry?.recording.id : undefined;
  const busy = player.busy;
  const onAir = useRecordingFeed(player.entry?.recording, player.status === "playing", player.position);
  const toggleNewest = () => newest && player.toggle(player.entry ?? newest);
  return <><div ref={root} className="crate" data-motion={scrolling ? "scroll" : "still"} data-dealing={entries.length > 0 || undefined}>
    {player.element}
    <div className="crate-stage">
      <section className="crate-hero" data-panel="hero" aria-labelledby="public-heading">
        <h1 id="public-heading">{publicLanding.title}</h1>
        <p>{publicLanding.text}</p>
        {state.state === "error" ? <div className="crate-alert" role="alert"><WarningCircle size={20} /><span>{state.message}</span><Button variant="outline" size="sm" onClick={retry}>Try again</Button></div>
          : state.state === "ready" && !newest ? <p className="crate-note">A good story is on its way. Check back soon.</p>
          : <>
            <Button size="lg" className="crate-start" disabled={!newest} onClick={toggleNewest}>
              <span className="crate-start-icon">{busy ? <Pause weight="fill" /> : <Play weight="fill" />}</span>{busy ? "Pause" : player.entry ? "Resume" : "Start listening"}
            </Button>
            <div className="crate-status">{player.entry ? <p className="crate-now" role="status"><span>{player.status === "failed" ? "This recording couldn’t play." : player.ad ? "Advertisement" : player.status === "paused" ? "Paused" : player.status === "idle" ? "Finished" : "Now playing"}<strong>{player.ad ? audioAdTitle(player.ad) : player.entry.recording.title}</strong></span><span>{player.ad ? <>{player.ad.kind === "sponsor" && <i role="progressbar" aria-label="Advertisement progress" aria-valuemin={0} aria-valuemax={player.duration} aria-valuenow={player.time} style={{ "--progress": player.progress } as CSSProperties} />}{player.ad.skippable && <Button variant="outline" size="sm" onClick={player.skipAd}>Skip ad</Button>}</> : <><i style={{ "--progress": player.progress } as CSSProperties} /><a href={publicStationPath(player.entry.station.id, player.entry.recording.id)}>Transcript and sources<ArrowRight size={14} /></a></>}</span></p>
              : <p className="crate-note">Plays the latest story. No account needed.</p>}</div>
          </>}
      </section>
      <div className="crate-deck" aria-label="Latest stories">
        {state.state === "loading" ? Array.from({ length: CRATE_SIZE }, (_, slot) => <div key={slot} className="crate-card crate-card-loading" />)
          : order.map((entry, slot) => <CrateCard key={entry.recording.id} entry={entry} offset={slot - middle} index={slot} playing={playingID === entry.recording.id} recording={playingID === entry.recording.id ? onAir : undefined} onPlay={() => player.toggle(entry)} disabled={player.ad?.kind === "sponsor"} />)}
      </div>
      <section className="crate-panel" data-panel="busy" aria-labelledby="crate-busy">
        <h2 id="crate-busy">{publicLanding.intro.title}</h2>
        <p>{publicLanding.intro.text}</p>
      </section>
      {entries.length > 0 && <div className="crate-panel" data-panel="features"><ListenerFeatures stories={entries} /></div>}
    </div>
  </div>
  <HowItWorks title={publicLanding.steps_title} steps={steps} />
  {newest && <ClosingCard id="closing-listen" title="Your next story is ready." text="Press play and Rill takes it from there, one story after another.">
    <Button size="lg" className="crate-start" onClick={toggleNewest}><span className="crate-start-icon">{busy ? <Pause weight="fill" /> : <Play weight="fill" />}</span>{busy ? "Pause listening" : player.entry ? "Resume listening" : "Play the latest story"}</Button>
    <a className="closing-link" href="/listen">Browse stations<ArrowRight size={16} /></a>
  </ClosingCard>}
  {display && <StationDisplayAd key={`${display.display_client}:${display.display_slot}`} config={display} active={player.status === "playing" || player.status === "advertising" && !!player.ad?.started} className="crate-ad" />}</>;
}
