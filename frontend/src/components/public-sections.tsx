import { lazy, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState, type ComponentType, type CSSProperties, type ReactNode, type RefObject } from "react";
import { ArrowUpRight, type Icon } from "@phosphor-icons/react";
import { RillMark } from "@/components/brand";
import type { ShaderColors, ShaderElement, ShaderLayerProps } from "@/components/signature-shaders";
import { useVoiceMap } from "@/hooks/use-voice-map";
import { publicLanding } from "@/lib/public-content";
import { useReducedMotion } from "@/lib/motion";
import type { PublicRecording, PublicStation } from "@/lib/public-listening";
import { storyCover } from "@/lib/story-cover";
import { mappedVoices, speakerLevel } from "@/lib/voice-levels";
import "@/components/public-sections.css";

export type FeatureStory = { recording: PublicRecording; station: PublicStation };

const clamp01 = (value: number) => Math.min(1, Math.max(0, value));
const span = (t: number, from: number, to: number) => clamp01((t - from) / (to - from));

/** A shader layer, loaded on demand. Until it arrives, or if it can't load (say, a page left open across a deploy),
 * the tile shows its content on its plain background. */
const shaderLayer = (name: "VoiceRingLayer" | "NewsprintLayer" | "SettlingBorderLayer") => lazy<ComponentType<ShaderLayerProps>>(() => import("@/components/signature-shaders")
  .then(module => ({ default: module[name] }), () => ({ default: () => null })));
const VoiceRingLayer = shaderLayer("VoiceRingLayer"), NewsprintLayer = shaderLayer("NewsprintLayer"), SettlingBorderLayer = shaderLayer("SettlingBorderLayer");

/** A shader layer's handle for a tile's loop. A stopped shader redraws on every uniform change, so values
 * are sent only when they change; a settled picture then costs nothing. */
function useShader() {
  const ref = useRef<ShaderElement>(null);
  const sent = useRef<{ mount?: object; speed?: number; uniforms: Record<string, number> }>({ uniforms: {} });
  const drive = (speed: number, uniforms: Record<string, number> = {}) => {
    const mount = ref.current?.paperShaderMount;
    if (!mount) return;
    // A new mount (the layer remounted) has none of the values sent to the old one.
    if (sent.current.mount !== mount) sent.current = { mount, uniforms: {} };
    const last = sent.current, changed = Object.entries(uniforms).filter(([name, value]) => !(name in last.uniforms) || Math.abs(last.uniforms[name] - value) > .002);
    if (changed.length) { const update = Object.fromEntries(changed); mount.setUniforms(update); Object.assign(last.uniforms, update); }
    if (last.speed !== speed) { mount.setSpeed(speed); last.speed = speed; }
  };
  return { ref, drive };
}

/** The theme's colors for the shader layers, which take concrete colors rather than CSS variables; follows theme changes. */
function useShaderColors() {
  const root = document.documentElement;
  const [dark, setDark] = useState(() => !root.classList.contains("light"));
  useEffect(() => {
    const observer = new MutationObserver(() => setDark(!root.classList.contains("light")));
    observer.observe(root, { attributes: true, attributeFilter: ["class"] });
    return () => observer.disconnect();
  }, [root]);
  return useMemo(() => {
    const style = getComputedStyle(root), token = (name: string) => style.getPropertyValue(name).trim();
    const accents = [token("--primary"), token("--host-first"), token("--host-second")];
    // On a light page a glow of rose and lilac turns magenta, so the border keeps to plum and marigold there.
    const border = dark ? accents : [token("--primary"), "#f7c04a"];
    return {
      ring: { back: token("--card"), ink: token("--newsprint"), accents, glow: 0 } satisfies ShaderColors,
      newsprint: { back: token("--card"), ink: token("--newsprint"), accents, glow: 0 } satisfies ShaderColors,
      border: { back: token("--card"), ink: token("--newsprint"), accents: border, glow: dark ? .3 : 0 } satisfies ShaderColors,
    };
  }, [root, dark]);
}

/** Plays draw on a looping 0–1 clock while the element is on screen, starting over each time it comes into view.
 * Inside the landing's pinned stage the tiles are on screen before their pictures are in, so a panel marked data-held holds the clock at 0.
 * Drawing writes to the DOM directly, so the loop never re-renders React. Reduced motion draws the finished frame once.
 * `held` tells a drawing to pause anything that runs on its own clock, such as a shader. */
export function useLoop<T extends HTMLElement>(ref: RefObject<T | null>, period: number, still: boolean, revision: string, draw: (t: number, element: T, held: boolean) => void) {
  useLayoutEffect(() => {
    const element = ref.current;
    if (!element) return;
    if (still) { draw(1, element, false); return; }
    const panel = element.closest<HTMLElement>("[data-panel]");
    let frame = 0, start = 0;
    const tick = (now: number) => {
      const held = !!panel?.hasAttribute("data-held");
      if (held) start = 0;
      else start ||= now;
      draw(start ? (now - start) % period / period : 0, element, held);
      frame = requestAnimationFrame(tick);
    };
    const observer = new IntersectionObserver(([entry]) => {
      cancelAnimationFrame(frame);
      if (entry.isIntersecting) { start = 0; frame = requestAnimationFrame(tick); }
    }, { threshold: .35 });
    draw(0, element, true);
    observer.observe(element);
    return () => { observer.disconnect(); cancelAnimationFrame(frame); };
    // draw closes over the data that `revision` identifies, so a new closure each render needn't restart the loop.
  }, [ref, period, still, revision]);
}

type Turn = { voice: number; words: string[] };
/** Lowercase words padded with spaces, so a name only matches as whole words. */
const wordsOf = (text: string) => ` ${text.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, " ").trim()} `;
/** The opening turns of a transcript, each cut to a readable length. The landing never names a host,
 * so turns that mention one by name are left out. */
function excerpt(recording: PublicRecording, turns: number, words: number): Turn[] {
  const voices = [...new Set(recording.transcript.map(turn => turn.host_id))];
  const names = recording.hosts.map(host => wordsOf(host.name)).filter(name => name.trim());
  const unnamed = recording.transcript.filter(turn => !names.some(name => wordsOf(turn.text).includes(name)));
  return unnamed.slice(0, turns).map(turn => {
    const all = turn.text.split(/\s+/).filter(Boolean);
    return { voice: Math.max(0, voices.indexOf(turn.host_id)) % 2, words: all.length > words ? [...all.slice(0, words - 1), `${all[words - 1]}…`] : all };
  });
}

export const sourceHost = (url: string) => { try { return new URL(url).hostname.replace(/^www\./, ""); } catch { return ""; } };

/** The story the read-along shows: the newest one with the most sources and a real exchange. */
function featuredStory(stories: FeatureStory[]) {
  return [...stories].filter(story => story.recording.transcript.length >= 2).sort((a, b) => b.recording.sources.length - a.recording.sources.length)[0] ?? stories[0];
}

export function Tile({ title, text, children, className }: { title: string; text: string; children: ReactNode; className: string }) {
  return <li className={`feature-tile ${className}`}>
    <div className="feature-visual" aria-hidden="true">{children}</div>
    <h3>{title}</h3>
    <p>{text}</p>
  </li>;
}

/** Why Rill is for you: one tile per reason, in the order the shared copy lists them, each shown with real stories. */
export function ListenerFeatures({ stories }: { stories: FeatureStory[] }) {
  const still = useReducedMotion();
  const [missed, listen, busy] = publicLanding.features;
  // The ring plays the newest story; the read-along shows another station's when there is one, so the two tiles differ.
  const ringStory = stories[0];
  const story = featuredStory(stories.filter(item => item.station.id !== ringStory?.station.id)) ?? featuredStory(stories);
  if (!story || !ringStory) return null;
  return <section className="features" aria-labelledby="features-heading">
    <h2 id="features-heading" className="sr-only">Who Rill is for</h2>
    <ul className="feature-tiles">
      <Tile className="tile-missed" title={missed.title} text={missed.text}><ReadAlong story={story} still={still} /></Tile>
      <Tile className="tile-listen" title={listen.title} text={listen.text}><VoiceRing story={ringStory} still={still} /></Tile>
      <Tile className="tile-busy" title={busy.title} text={busy.text}><CaughtUp stories={stories} still={still} /></Tile>
    </ul>
  </section>;
}

/** Where the ring listens in the newest story, and for how long before it starts over. */
const RING_FROM = 8, RING_SPAN = 14;
/** How fast the ring's smoke drifts on its own. */
const RING_DRIFT = .6;
/** The mark inside a smoke ring that swells and thins with the real loudness of the newest story's voices. */
function VoiceRing({ story, still }: { story: FeatureStory; still: boolean }) {
  const ref = useRef<HTMLDivElement>(null), shader = useShader();
  const colors = useShaderColors();
  const map = useVoiceMap(story.recording.audio_url);
  const hosts = story.recording.hosts.map(host => host.id);
  useLoop(ref, RING_SPAN * 1000, still, `${story.recording.id}:${map ? "measured" : ""}`, (t, element, held) => {
    const level = map ? speakerLevel(mappedVoices(map, hosts, RING_FROM + (still ? .4 : t) * RING_SPAN)) : .4;
    shader.drive(held || still ? 0 : RING_DRIFT, { u_thickness: .1 + level * .4 });
    element.style.setProperty("--progress", String(still ? .4 : t));
  });
  return <div ref={ref} className="voice-ring">
    <Suspense fallback={null}><VoiceRingLayer ref={shader.ref} colors={colors.ring} /></Suspense>
    <RillMark size={88} />
    <div className="hands-free-now"><strong>{story.recording.title}</strong><i /></div>
  </div>;
}

const NEWSPRINT_DRIFT = .25;
/** Newsprint clears to the transcript, which lights word by word, then the sources appear under it. */
function ReadAlong({ story, still }: { story: FeatureStory; still: boolean }) {
  const ref = useRef<HTMLDivElement>(null), shader = useShader();
  const colors = useShaderColors();
  const turns = useMemo(() => excerpt(story.recording, 2, 14), [story]);
  const sources = story.recording.sources.filter(source => sourceHost(source.url)).slice(0, 3);
  const cover = storyCover(story.recording.story_id ?? "");
  useLoop(ref, 9000, still, story.recording.id, (t, element, held) => {
    const reveal = span(t, .02, .2);
    element.style.setProperty("--reveal", String(reveal));
    // Once swept away, the newsprint has nothing left to animate.
    shader.drive(held || still || reveal >= 1 ? 0 : NEWSPRINT_DRIFT);
    const words = element.querySelectorAll<HTMLElement>(".read-word");
    const lit = Math.round(span(t, .2, .66) * words.length);
    words.forEach((word, index) => { word.toggleAttribute("data-lit", index < lit); word.toggleAttribute("data-current", index === lit - 1 && lit < words.length); });
    element.querySelectorAll<HTMLElement>(".read-source").forEach((chip, index) => chip.toggleAttribute("data-shown", t >= .7 + index * .06));
  });
  return <div ref={ref} className="read-along">
    <div className="read-head"><span style={{ "--card-deep": cover.deep, "--card-mid": cover.mid } as CSSProperties}><RillMark size={16} /></span><strong>{story.recording.title}</strong></div>
    <ol>{turns.map((turn, index) => <li key={index} data-voice={turn.voice}><i />{turn.words.map((word, at) => <span key={at} className="read-word">{word} </span>)}</li>)}</ol>
    {sources.length > 0 && <ul>{sources.map(source => <li key={source.url} className="read-source">{sourceHost(source.url)}<ArrowUpRight size={12} /></li>)}</ul>}
    <Suspense fallback={null}><NewsprintLayer ref={shader.ref} colors={colors.newsprint} /></Suspense>
  </div>;
}

/** Stories play under a glowing border; when the last one ends, the border settles for good and Rill says so. */
function CaughtUp({ stories, still }: { stories: FeatureStory[]; still: boolean }) {
  const ref = useRef<HTMLDivElement>(null), shader = useShader();
  const colors = useShaderColors();
  const count = stories.length;
  useLoop(ref, 9000, still, stories.map(story => story.recording.id).join(), (t, element, held) => {
    const settle = still ? 1 : span(t, .1, .62), playing = held ? 0 : 1 - settle;
    shader.drive(playing, { u_intensity: .12 + .4 * playing, u_pulse: .6 * playing, u_smoke: .3 * playing });
    const heard = Math.min(count - 1, Math.floor(span(t, 0, .62) * count));
    element.querySelectorAll<HTMLElement>(".settle-story").forEach((title, index) => title.toggleAttribute("data-current", index === heard && settle < 1));
    element.toggleAttribute("data-done", settle >= 1);
  });
  return <div ref={ref} className="settle">
    <Suspense fallback={null}><SettlingBorderLayer ref={shader.ref} colors={colors.border} /></Suspense>
    <RillMark size={44} />
    <div className="settle-stories">{stories.map(story => <strong key={story.recording.id} className="settle-story">{story.recording.title}</strong>)}</div>
    <div className="settle-done"><strong>You’re caught up.</strong><span>That’s everything new.</span></div>
  </div>;
}

export type Step = { icon: Icon; title: string; text: string };

/** Three short steps on one line; the landing's describe listening, the create page's describe making a station. */
export function HowItWorks({ title = "How it works", steps }: { title?: string; steps: Step[] }) {
  return <section className="how" aria-labelledby="how-heading">
    <h2 id="how-heading">{title}</h2>
    <ol>{steps.map(step => <li key={step.title}><span><step.icon size={22} /></span><strong>{step.title}</strong><p>{step.text}</p></li>)}</ol>
  </section>;
}

/** The page's last word: one marigold card with the mark pressed into its corner. */
export function ClosingCard({ id, title, text, children }: { id: string; title: string; text: string; children: ReactNode }) {
  return <section className="closing" aria-labelledby={id}>
    <div className="closing-card">
      <RillMark size={420} />
      <div className="closing-copy">
        <h2 id={id}>{title}</h2>
        <p>{text}</p>
      </div>
      <div className="closing-actions">{children}</div>
    </div>
  </section>;
}
