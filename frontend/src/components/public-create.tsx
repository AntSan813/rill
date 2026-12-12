import { useRef, useState } from "react";
import { ArrowRight, Butterfly, ChatsCircle, Check, Globe, PencilSimpleLine, RocketLaunch } from "@phosphor-icons/react";
import { PlayerStylePreview } from "@/components/player-style-preview";
import { ClosingCard, HowItWorks, sourceHost, Tile, useLoop, type Step } from "@/components/public-sections";
import { RequestAccess } from "@/components/request-access";
import { Button } from "@/components/ui/button";
import { usePublicData } from "@/hooks/use-public-data";
import { formatChoices } from "@/lib/formats";
import type { PlayerStyle } from "@/lib/models";
import { useReducedMotion } from "@/lib/motion";
import { PLAYER_STYLES_ENABLED, defaultPlayerStyle, playerStyles } from "@/lib/player-styles";
import { publicCreators } from "@/lib/public-content";
import type { PublicStation, PublicStationDetail } from "@/lib/public-listening";
import "@/components/public-create.css";

const NO_NAMES = ["", ""] as const;
/** Studio's own section names, so the hero shows the real control surface. */
const STUDIO_SECTIONS = ["Drafts", "Assistant", "Hosts & voices", "Sources", "Selection rules", "Brief & writing", ...(PLAYER_STYLES_ENABLED ? ["Player style"] : []), "Between stories", "Usage limit", "Audience"];
/** One icon per step, in the order the shared copy lists them. */
const STEP_ICONS = [ChatsCircle, PencilSimpleLine, RocketLaunch];
const steps: Step[] = publicCreators.steps.map((step, index) => ({ ...step, icon: STEP_ICONS[index] ?? RocketLaunch }));

/** The newest public station's recordings, for real source names and story titles. */
function usePublicSample() {
  const stations = usePublicData<{ stations: PublicStation[] }>("/v1/public/stations");
  const first = stations.resource.state === "ready" ? stations.resource.value.stations.find(station => station.recorded_count > 0) : undefined;
  const detail = usePublicData<PublicStationDetail>(first ? `/v1/public/stations/${encodeURIComponent(first.id)}` : null);
  return detail.resource.state === "ready" ? detail.resource.value.segments : [];
}

/** The pitch to people who would run a station: what Studio controls, how to start, then a request for an invitation. */
export function PublicCreate() {
  const still = useReducedMotion();
  const segments = usePublicSample();
  const [sources, formats, look, brief, edit, budget] = publicCreators.features;
  const hosts = [...new Set(segments.flatMap(segment => segment.sources.map(source => sourceHost(source.url))).filter(Boolean))].slice(0, 3);
  return <article className="public-create">
    <header className="create-hero">
      <div>
        <h1 id="public-heading">{publicCreators.title}</h1>
        <p>{publicCreators.text}</p>
        <div className="create-hero-actions">
          <Button size="lg" asChild><a href="#closing-create">Request an invitation<ArrowRight /></a></Button>
          <a className="create-hero-link" href="/listen">Hear a station first</a>
        </div>
      </div>
      <StudioSections still={still} />
    </header>
    <section className="features create-features" aria-labelledby="create-features-heading">
      <h2 id="create-features-heading" className="sr-only">What you control</h2>
      <ul className="feature-tiles">
        <Tile className="tile-sources" {...sources}><Sources hosts={hosts} story={segments[0]?.title} still={still} /></Tile>
        <Tile className="tile-formats" {...formats}><Formats still={still} /></Tile>
        {PLAYER_STYLES_ENABLED && <Tile className="tile-look" {...look}><Look still={still} /></Tile>}
        <Tile className="tile-brief" {...brief}><Typed label="Example brief" text="Cover AI research and policy. Skip funding rounds. Explain technical terms in plain language." still={still} /></Tile>
        <Tile className="tile-edit" {...edit}><Edit still={still} /></Tile>
        <Tile className="tile-budget" {...budget}><Budget still={still} /></Tile>
      </ul>
    </section>
    <HowItWorks steps={steps} />
    <ClosingCard id="closing-create" title="Start your own station" text="Rill is invitation-only for now. Leave your email and we’ll send you one.">
      <RequestAccess />
      <p className="closing-sign-in">Already have an invitation? <Button variant="outline" asChild><a href="/sign-in">Sign in</a></Button></p>
    </ClosingCard>
  </article>;
}

/** Studio's sections light up one after another. */
function StudioSections({ still }: { still: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  useLoop(ref, 1300 * STUDIO_SECTIONS.length, still, "studio", (t, element) => {
    const active = still ? -1 : Math.floor(t * STUDIO_SECTIONS.length);
    element.querySelectorAll<HTMLElement>("li").forEach((item, index) => item.toggleAttribute("data-active", index === active));
  });
  return <div ref={ref} className="create-studio" aria-hidden="true">
    <span className="create-studio-title">Studio</span>
    <ul>{STUDIO_SECTIONS.map(name => <li key={name}>{name}</li>)}</ul>
  </div>;
}

/** Real source sites, and a Bluesky account, gather into one story. */
function Sources({ hosts, story, still }: { hosts: string[]; story?: string; still: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  const chips = [...hosts.map(host => ({ label: host, bluesky: false })), { label: "Bluesky accounts", bluesky: true }];
  useLoop(ref, 7000, still, hosts.join(), (t, element) => {
    element.querySelectorAll<HTMLElement>(".sources-chip").forEach((chip, index) => chip.toggleAttribute("data-shown", t >= .04 + index * .1));
    element.toggleAttribute("data-gathered", t >= .5);
  });
  return <div ref={ref} className="create-sources">
    <ul>{chips.map(chip => <li key={chip.label} className="sources-chip">{chip.bluesky ? <Butterfly size={14} /> : <Globe size={14} />}{chip.label}</li>)}</ul>
    <div className="sources-story"><small>One story</small><strong>{story ?? "The day’s top story"}</strong></div>
  </div>;
}

/** The formats a station can use, each in turn, with how many voices it takes. */
function Formats({ still }: { still: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  const [active, setActive] = useState(0);
  const shown = useRef(0);
  useLoop(ref, 2600 * formatChoices.length, still, "formats", t => {
    const at = Math.min(formatChoices.length - 1, Math.floor(t * formatChoices.length));
    if (at !== shown.current) { shown.current = at; setActive(at); }
  });
  const [, current] = formatChoices[active];
  return <div ref={ref} className="create-formats">
    <ul>{formatChoices.map(([id, format], index) => <li key={id} data-active={index === active || undefined}>{format.label}<span aria-hidden="true">{format.oneVoice ? <i /> : <><i /><i /></>}</span></li>)}</ul>
    <p key={active}>{current.help}</p>
  </div>;
}

const LOOKS: PlayerStyle[] = [defaultPlayerStyle, "cover", "neon", "lines"];
/** The player styles a station can choose for its listeners. */
function Look({ still }: { still: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  const [active, setActive] = useState(0);
  const shown = useRef(0);
  useLoop(ref, 3200 * LOOKS.length, still, "looks", t => {
    const at = Math.min(LOOKS.length - 1, Math.floor(t * LOOKS.length));
    if (at !== shown.current) { shown.current = at; setActive(at); }
  });
  return <div ref={ref} className="create-look">
    <PlayerStylePreview style={LOOKS[active]} phase="playing" hosts={NO_NAMES} cover="create-look" />
    <strong key={active}>{playerStyles[LOOKS[active]].name}</strong>
  </div>;
}

/** Text that types itself out, like a creator writing it. */
function Typed({ label, text, still }: { label: string; text: string; still: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  useLoop(ref, 8000, still, text, (t, element) => {
    const typed = element.querySelector<HTMLElement>(".typed-text");
    if (typed) typed.textContent = text.slice(0, Math.round(Math.min(1, t / .7) * text.length));
  });
  return <div ref={ref} className="create-typed">
    <small>{label}</small>
    <p><span className="typed-text">{text}</span><i aria-hidden="true" /></p>
  </div>;
}

/** An overstated phrase in a draft is struck out and replaced with what the reporting supports. */
function Edit({ still }: { still: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  const replacement = "faster on two of three benchmarks, according to the paper.";
  useLoop(ref, 8000, still, "edit", (t, element) => {
    element.toggleAttribute("data-struck", t >= .18);
    const typed = element.querySelector<HTMLElement>(".edit-new");
    if (typed) typed.textContent = replacement.slice(0, Math.round(Math.min(1, Math.max(0, (t - .28) / .34)) * replacement.length));
    element.toggleAttribute("data-published", t >= .72);
  });
  return <div ref={ref} className="create-edit">
    <small>Example draft</small>
    <p>The new model is <del>the most powerful ever made.</del> <ins className="edit-new">{replacement}</ins></p>
    <span className="edit-published"><Check size={14} weight="bold" />Published</span>
  </div>;
}

/** The weekly usage limit is a single setting the creator moves. */
function Budget({ still }: { still: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  useLoop(ref, 7000, still, "budget", (t, element) => {
    const eased = t < .15 ? 0 : t > .55 ? 1 : (t - .15) / .4;
    element.style.setProperty("--limit", String(.25 + .4 * (1 - (1 - eased) ** 3)));
    element.toggleAttribute("data-saved", t >= .62);
  });
  return <div ref={ref} className="create-budget">
    <small>Weekly usage limit</small>
    <div className="budget-track"><i /><b /></div>
    <span className="budget-saved"><Check size={14} weight="bold" />Saved</span>
  </div>;
}
