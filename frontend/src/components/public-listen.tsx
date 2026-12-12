import { useState, type CSSProperties } from "react";
import { ArrowLeft, ArrowRight, ArrowUpRight, BookOpenText, Headphones, Pause, Play, WarningCircle } from "@phosphor-icons/react";
import { RillMark } from "@/components/brand";
import { PlayerStylePreview } from "@/components/player-style-preview";
import { audioAdTitle, StationDisplayAd } from "@/components/station-ads";
import { Button } from "@/components/ui/button";
import { useGuestPlayer, useRecordingFeed, type GuestEntry } from "@/hooks/use-guest-player";
import { usePublicData, type Resource } from "@/hooks/use-public-data";
import { usePublicStations } from "@/hooks/use-public-stations";
import type { GoogleAdConfig, ListenerAdPolicy } from "@/lib/advertising-api";
import { defaultPlayerStyle } from "@/lib/player-styles";
import { isPreviewRecording, publicStationPath, recordingDuration, sourceURL, type PublicRecording, type PublicStation, type PublicStationDetail } from "@/lib/public-listening";
import { storyCover } from "@/lib/story-cover";
import { storyHueStyle } from "@/lib/story-hues";
import "@/components/public-listen.css";

const NO_NAMES = ["", ""] as const;
/** How many more public stations the directory lists at a time; each costs one request for its recordings. */
const DIRECTORY_PAGE = 12;
/** How many of a station's newest stories its directory card names. */
const CARD_STORIES = 3;
/** How many stories a station page lists before "Show all", so the transcript isn't pushed far down. */
const PAGE_STORIES = 8;

const storyDate = (value: string) => value ? new Date(value).toLocaleDateString(undefined, { month: "short", day: "numeric" }) : "";

function PublicState({ resource, retry, empty = false }: { resource: Resource<unknown> | { state: "loading" } | { state: "ready" }; retry: () => void; empty?: boolean }) {
  if (resource.state === "error") return <div className="public-message" role="alert"><WarningCircle size={28} /><h2>Let’s try that again.</h2><p>{resource.message}</p><Button variant="outline" onClick={retry}>Try again</Button></div>;
  if (empty) return <div className="public-message"><Headphones size={34} /><h2>A good story is on its way.</h2><p>There are no public recordings to listen to yet. Come back soon.</p></div>;
  return <div className="public-loading" role="status" aria-label="Loading public recordings"><span /><span /><span /><span className="sr-only">Loading public recordings</span></div>;
}

/** A small cover for a story, the same artwork listeners see in the player. */
function StoryThumb({ id }: { id: string }) {
  const cover = storyCover(id);
  return <span className="listen-thumb" aria-hidden="true" style={{ "--card-deep": cover.deep, "--card-mid": cover.mid } as CSSProperties}><RillMark size={14} /></span>;
}

/** Three bars that move while a story plays, still otherwise. */
function Playing({ on }: { on: boolean }) {
  return <span className="listen-playing" data-on={on || undefined} aria-hidden="true"><i /><i /><i /></span>;
}

/** Every public station, each playable from its card. */
export function StationDirectory({ adPolicy }: { adPolicy: ListenerAdPolicy | null }) {
  const [limit, setLimit] = useState(DIRECTORY_PAGE);
  const { details, state, retry, more } = usePublicStations(limit);
  const player = useGuestPlayer(adPolicy);
  return <section className="listen-directory" aria-labelledby="public-heading">
    {player.element}
    <div className="listen-intro">
      <h1 id="public-heading">Find your next listen.</h1>
      <p>Every station is ready to play. Press play on one, and its stories follow one after another. No account needed.</p>
    </div>
    {state.state !== "ready" || details.length === 0 ? <PublicState resource={state} retry={retry} empty={state.state === "ready"} />
      : <><ul className="listen-cards">{details.map(detail => <StationCard key={detail.station.id} detail={detail} player={player} />)}</ul>
        {more && <Button variant="outline" className="listen-more" onClick={() => setLimit(value => value + DIRECTORY_PAGE)}>Show more stations</Button>}</>}
  </section>;
}

function StationCard({ detail, player }: { detail: PublicStationDetail; player: ReturnType<typeof useGuestPlayer> }) {
  const { station, segments } = detail;
  const entry = (recording: PublicRecording): GuestEntry => ({ recording, station, queue: segments });
  const here = player.entry?.station.id === station.id ? player.entry : null;
  const playing = !!here && player.busy;
  const newest = segments[0];
  const feed = useRecordingFeed(here?.recording, playing && player.status === "playing", player.position);
  return <li className="listen-card" data-playing={playing || undefined}>
    <a className="listen-card-art" href={publicStationPath(station.id)} tabIndex={-1} aria-hidden="true">
      {newest && <PlayerStylePreview style={defaultPlayerStyle} phase="playing" hosts={NO_NAMES} cover={(here?.recording ?? newest).story_id ?? ""} recording={playing ? feed : undefined} />}
    </a>
    <div className="listen-card-body">
      <h2><a href={publicStationPath(station.id)}>{station.name}<ArrowUpRight size={18} /></a></h2>
      <p>{station.description}</p>
      <small>{station.recorded_count} {station.recorded_count === 1 ? "story" : "stories"}{newest ? ` · latest ${storyDate(newest.published_at)}` : ""}</small>
      <ol>{segments.slice(0, CARD_STORIES).map(recording => {
        const current = here?.recording.id === recording.id;
        return <li key={recording.id}><button onClick={() => player.toggle(entry(recording))} disabled={!!here && player.ad?.kind === "sponsor"} aria-label={`${current && playing ? "Pause" : "Play"} ${recording.title}`} aria-current={current || undefined}>
          <StoryThumb id={recording.story_id ?? ""} /><span><strong>{recording.title}</strong><small>{recordingDuration(recording.duration_seconds)}</small></span>{current ? <Playing on={playing} /> : <Play size={14} weight="fill" />}
        </button></li>;
      })}</ol>
      {newest && <div className="listen-card-actions">
        {/* Station names can be long, so the button shows only the action and names the station to assistive technology. */}
        <Button onClick={() => player.toggle(here ?? entry(newest))} aria-label={`${playing ? "Pause" : here ? "Resume" : "Play"} ${station.name}`}>{playing ? <Pause weight="fill" /> : <Play weight="fill" />}{playing ? "Pause" : here ? "Resume" : "Play"}</Button>
        {here && <span className="listen-card-now" role="status">{player.ad ? audioAdTitle(player.ad) : here.recording.title}<i style={{ "--progress": player.progress } as CSSProperties} /></span>}
      </div>}
    </div>
  </li>;
}

function RecordingEvidence({ recording }: { recording: PublicRecording }) {
  return <details className="public-evidence" style={storyHueStyle(recording.story_id)} open>
    <summary><BookOpenText size={18} />Transcript &amp; sources<span aria-hidden="true">+</span></summary>
    <div className="public-evidence-body">
      <h3>Transcript</h3>
      {recording.transcript.length ? <div className="public-transcript">{recording.transcript.map((turn, index) => <p key={index}><strong data-host={recording.hosts.findIndex(host => host.id === turn.host_id) === 1 ? "second" : "first"}>{turn.speaker || recording.hosts.find(host => host.id === turn.host_id)?.name || "Host"}</strong><span>{turn.text}</span></p>)}</div> : <p>The transcript is unavailable for this recording.</p>}
      <h3>Sources</h3>
      {recording.sources.length ? <ul className="public-sources">{recording.sources.map((source, index) => {
        const url = sourceURL(source.url);
        return <li key={`${source.url}:${index}`}>{url ? <a href={url} target="_blank" rel="noopener noreferrer">{source.title || new URL(url).hostname}<ArrowUpRight size={16} /><span className="sr-only"> (opens in a new tab)</span></a> : <span>{source.title || "Source link unavailable"}</span>}</li>;
      })}</ul> : <p>No source links accompany this recording.</p>}
      <p className="public-content-note">{isPreviewRecording(recording) ? "This is a demo recording. Preview dialogue and fixture audio are not reviewed provider speech." : "AI-generated hosts can make mistakes. Explore the original sources and check consequential claims."}</p>
    </div>
  </details>;
}

/** A station's page: the story on air with its transcript and sources, and every story it has, playing one after another.
 * The address follows the story on air, so a copied link opens that story. */
export function StationListening({ stationID, segmentID, adConfig }: { stationID: string; segmentID?: string; adPolicy: ListenerAdPolicy | null; adConfig: GoogleAdConfig | null }) {
  const { resource, retry } = usePublicData<PublicStationDetail>(`/v1/public/stations/${encodeURIComponent(stationID)}`);
  const exact = usePublicData<{ segment: PublicRecording }>(segmentID ? `/v1/public/stations/${encodeURIComponent(stationID)}/segments/${encodeURIComponent(segmentID)}` : null);
  const [selected, setSelected] = useState(segmentID || "");
  const [showAll, setShowAll] = useState(false);
  const follow = (station: PublicStation, id: string) => {
    setSelected(id);
    window.history.replaceState(window.history.state, "", publicStationPath(station.id, id));
  };
  // The recording page keeps its existing cached continuation without inserting ad breaks.
  const player = useGuestPlayer(null, next => follow(next.station, next.recording.id));
  const ready = resource.state === "ready" ? resource.value : null;
  const exactRecording = exact.resource.state === "ready" ? exact.resource.value.segment : undefined;
  // A permalink can name a story older than the station's recent list; it plays first, then the list follows.
  const queue = ready ? exactRecording && !ready.segments.some(item => item.id === exactRecording.id) ? [exactRecording, ...ready.segments] : ready.segments : [];
  const exactSelected = !!segmentID && selected === segmentID;
  const recording = player.entry?.recording ?? (exactSelected ? exactRecording : selected ? queue.find(item => item.id === selected) : queue[0]);
  const loaded = !!recording && player.entry?.recording.id === recording.id;
  const audible = loaded && player.status === "playing";
  const feed = useRecordingFeed(loaded ? recording : undefined, audible, player.position);
  // The audio element mounts with the page, loading or not, so the player's cleanup always has it to stop.
  if (!ready) return <section className="listen-station">{player.element}<a className="public-text-link" href="/listen"><ArrowLeft size={17} />All stations</a><PublicState resource={resource} retry={retry} /></section>;
  const { station, segments } = ready;
  const entry = (item: PublicRecording): GuestEntry => ({ recording: item, station, queue });
  // Following the story even when it's the one already shown gives the address its permalink on first play.
  const play = (item: PublicRecording) => { follow(station, item.id); player.toggle(entry(item)); };
  const busy = loaded && player.busy;
  const finished = loaded && player.status === "idle";
  const status = !loaded ? "Ready to listen" : player.status === "failed" ? "Recording unavailable" : player.status === "advertising" ? "Advertisement" : player.status === "waiting" ? "Buffering recording" : player.status === "playing" ? "Now playing" : player.status === "paused" ? "Paused" : "Recording finished";
  const duration = loaded ? player.duration : recording?.duration_seconds ?? 0;
  // The list always reaches the story on air, even when it's further down than the first few.
  const listed = showAll ? queue : queue.slice(0, Math.max(PAGE_STORIES, queue.findIndex(item => item.id === recording?.id) + 1));
  return <section className="listen-station" aria-labelledby="public-heading">
    {player.element}
    <a className="public-text-link" href="/listen"><ArrowLeft size={17} />All stations</a>
    <header className="listen-station-head">
      <small>{station.recorded_count} {station.recorded_count === 1 ? "story" : "stories"}</small>
      <h1 id="public-heading">{station.name}</h1>
      <p>{station.description}</p>
    </header>
    {segments.length === 0 && !segmentID ? <PublicState resource={resource} retry={retry} empty /> : <div className="listen-station-layout">
      {recording ? <article className="listen-now" aria-label={`Recording: ${recording.title}`}>
        <div className="listen-now-top">
          <div className="listen-now-stage"><PlayerStylePreview style={defaultPlayerStyle} phase="playing" hosts={NO_NAMES} cover={recording.story_id ?? ""} recording={feed} /></div>
          <div className="listen-now-body">
            <span className="listen-now-status" role="status">{status}</span>
            <h2>{player.ad && loaded ? audioAdTitle(player.ad) : recording.title}</h2>
            {recording.summary && <p>{recording.summary}</p>}
            <small>{storyDate(recording.published_at)}{isPreviewRecording(recording) ? " · Demo recording" : ""}</small>
          </div>
        </div>
        <div className="listen-transport">
          <Button className="public-play" size="icon-lg" aria-label={busy ? "Pause recording" : finished ? "Replay recording" : "Play recording"} onClick={() => play(recording)}>{busy ? <Pause weight="fill" /> : <Play weight="fill" />}</Button>
          <input type="range" aria-label="Seek recording" min="0" max={Math.max(duration, 1)} step=".1" value={loaded ? Math.min(player.time, duration) : 0} disabled={!loaded || player.status === "failed" || player.status === "advertising" || duration <= 0} onChange={event => player.seek(Number(event.target.value))} />
          <span className="public-time">{recordingDuration(loaded ? player.time : 0)} <span>/ {recordingDuration(duration)}</span></span>
          {loaded && player.ad?.skippable && <Button variant="outline" size="sm" onClick={player.skipAd}>Skip ad</Button>}
        </div>
        {loaded && player.status === "failed" && <p className="public-audio-error" role="alert">This recording couldn’t play. <button onClick={() => player.toggle(entry(recording))}>Reload recording</button></p>}
        {adConfig && <StationDisplayAd key={`${adConfig.display_client}:${adConfig.display_slot}`} config={adConfig} active={audible || !!player.ad?.started} />}
      </article> : exactSelected && exact.resource.state !== "ready" ? <PublicState resource={exact.resource} retry={exact.retry} />
        : <div className="public-message"><WarningCircle size={28} /><h2>This recording is no longer available.</h2><p>Choose another story from this station.</p><Button variant="outline" onClick={() => setSelected("")}>Choose the latest story<ArrowRight /></Button></div>}
      {recording && <div className="listen-evidence"><RecordingEvidence recording={recording} /></div>}
      <aside className="listen-list" aria-label="Stories on this station">
        <h2>Stories</h2>
        <p>Press play once. When a story ends, the next one starts.</p>
        <ol>{listed.map(item => {
          const current = recording?.id === item.id;
          return <li key={item.id}><button onClick={() => play(item)} aria-current={current || undefined} aria-label={`${current && busy ? "Pause" : "Play"} ${item.title}`}>
            <StoryThumb id={item.story_id ?? ""} /><span><strong>{item.title}</strong><small>{recordingDuration(item.duration_seconds)} · {storyDate(item.published_at)}{isPreviewRecording(item) ? " · Demo" : ""}</small></span>{current ? <Playing on={busy} /> : <Play size={14} weight="fill" />}
          </button></li>;
        })}</ol>
        {listed.length < queue.length && <Button variant="outline" className="listen-more" onClick={() => setShowAll(true)}>Show all {queue.length} stories</Button>}
      </aside>
    </div>}
  </section>;
}
