import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { ArrowRight, Check, Headphones, Heart, Play, Radio, Waveform } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { PageHeader, SectionHeading } from "@/components/page-header";
import type { Player } from "@/hooks/use-player";
import { useListenerPreferences } from "@/hooks/use-listener-preferences";
import { betaFeatures } from "@/lib/beta-features";
import { PlayerStylePreview } from "@/components/player-style-preview";
import { TransitionSoundPicker } from "@/components/transition-sound-picker";
import { stageHosts } from "@/components/player-stage";
import { Switch } from "@/components/ui/switch";
import { PLAYER_STYLE_IDS, type ListenerPlayerStyle, type TransitionStyle } from "@/lib/models";
import { PLAYER_STYLES_ENABLED, defaultPlayerStyle, playerStyles, resolvePlayerStyle, setLighterVisuals, useLighterVisuals } from "@/lib/player-styles";
import type { Channel } from "@/lib/api";
import { listenerApi, type ListenerHistoryItem, type ListenerInsights, type ListenerPreferencePatch } from "@/lib/listener-api";
import { ReportProblemButton } from "@/components/listener-reporter";
import { HistorySegmentRating } from "@/components/segment-rating";
import "./user-settings.css";

const count = (value: number) => new Intl.NumberFormat("en-US").format(value);
const minutes = (ms: number) => ms > 0 && ms < 6000 ? "<0.1" : new Intl.NumberFormat("en-US", { maximumFractionDigits: ms > 0 && ms < 60000 ? 1 : 0 }).format(ms / 60000);
const duration = (ms: number) => ms > 0 && ms < 6000 ? "Less than 0.1 min" : `${minutes(ms)} min`;
const message = (error: unknown) => error instanceof Error ? error.message : "Your listening activity could not be loaded.";
const calendarDate = (date: string) => new Date(`${date}T12:00:00Z`);
const dateLabel = (date: string) => calendarDate(date).toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: "UTC" });

export type ListeningInsightsProps = {
  channels: Channel[];
  onOpenStation: (stationId: string) => void;
  onPlayHistory: (entry: ListenerHistoryItem) => void;
};

/** Measured listening, finished stories and favorite stations. */
export function ListeningInsights({ channels, onOpenStation, onPlayHistory }: ListeningInsightsProps) {
  const [days, setDays] = useState(30);
  const [insights, setInsights] = useState<ListenerInsights | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  const preferences = useListenerPreferences();
  useEffect(() => {
    const controller = new AbortController();
    let active = false;
    setLoading(true);
    setError("");
    setInsights(null);
    const load = async () => {
      if (active || document.hidden) return;
      active = true;
      try {
        const value = await listenerApi.insights(days, controller.signal);
        if (!controller.signal.aborted) { setInsights(value); setError(""); }
      } catch (error) { if (!controller.signal.aborted) setError(message(error)); }
      finally { active = false; if (!controller.signal.aborted) setLoading(false); }
    };
    void load();
    const timer = window.setInterval(() => { void load(); }, 10000);
    const focus = () => { void load(); };
    window.addEventListener("focus", focus);
    document.addEventListener("visibilitychange", focus);
    return () => { controller.abort(); clearInterval(timer); window.removeEventListener("focus", focus); document.removeEventListener("visibilitychange", focus); };
  }, [days, retry]);
  const favorites = channels.filter(channel => preferences.preferences?.favorite_station_ids.includes(channel.id));
  const chart = insights?.daily.slice(-14) || [];
  const maximum = Math.max(60000, ...chart.map(day => day.listened_ms));
  const top = insights?.stations[0];
  return <section className="settings-page listener-settings page-width" aria-label="Your listening">
    <PageHeader title="Your listening" status={days === 0 ? "Since tracking began" : "Calendar days in UTC"} actions={<div className="period-choices" aria-label="Listening period">
      {([[7, "7 days"], [30, "30 days"], [0, "All time"]] as const).map(([value, label]) => <Button key={value} variant="ghost" aria-pressed={days === value} onClick={() => setDays(value)}>{label}</Button>)}
    </div>} />
    {error && <p role="alert" className="listener-error">{error} <Button variant="outline" onClick={() => setRetry(value => value + 1)}>Retry listening activity</Button><ReportProblemButton fromError /></p>}
    {loading && <p role="status" className="listener-loading"><Loader />Loading your listening activity</p>}
    {insights && <>
      <div className="listener-overview">
        <article className="listener-stat listener-time"><div className="listener-stat-label"><Headphones /><span>Time listening</span></div><strong data-testid="listening-minutes">{minutes(insights.total.listened_ms)}<small>min</small></strong></article>
        <article className="listener-stat listener-sessions"><div className="listener-stat-label"><Waveform /><span>Listening sessions</span></div><strong>{count(insights.total.sessions)}</strong><p>{insights.total.active_days ? `Across ${insights.total.active_days} active ${insights.total.active_days === 1 ? "day" : "days"}.` : "Press play to start your first session."}</p></article>
        <article className="listener-stat listener-finished"><div className="listener-stat-label"><Check /><span>Finished stories</span></div><strong>{count(insights.total.finished_stories)}</strong></article>
      </div>
      <div className="listener-detail-grid">
        <section className="page-section listener-section listener-activity" aria-label="Daily listening">
          <SectionHeading title="Daily listening" description={`Last ${chart.length} days`} />
          <ol className="listener-chart" aria-label="Daily listening time in minutes">{chart.map(day => <li key={day.date} title={`${dateLabel(day.date)}: ${duration(day.listened_ms)}, ${day.sessions} sessions`}><div className="listener-chart-column"><span className="listener-chart-bar" style={{ height: `${day.listened_ms ? Math.max(4, day.listened_ms / maximum * 100) : 0}%` }} /><span className="listener-chart-zero" /></div><span className="listener-chart-date" aria-hidden="true">{calendarDate(day.date).getUTCDate()}</span><span className="sr-only">{dateLabel(day.date)}: {duration(day.listened_ms)}, {day.sessions} sessions</span></li>)}</ol>
          <p className="listener-caption">{insights.total.listened_ms ? `${duration(insights.total.listened_ms)} in ${days === 0 ? "your tracked listening history" : `the last ${days} calendar days`}.` : "Bars appear as you listen."}</p>
        </section>
        <section className="page-section listener-section listener-stations" aria-label="Listening by station">
          <SectionHeading title="Time by station" />
          {!insights.stations.length
            ? <p className="page-empty"><strong>No station time yet.</strong>Listen to a station to see your time here.</p>
            : <div className="listener-station-rows">{insights.stations.slice(0, 5).map(station => <div className="listener-station-row" key={station.station_id || "library"}><div><strong>{station.station_name}</strong><span>{station.sessions} {station.sessions === 1 ? "session" : "sessions"}{station.station_id === top?.station_id ? " · Most listened" : ""}</span><div className="listener-station-meter"><i style={{ width: `${Math.max(3, station.listened_ms / insights.total.listened_ms * 100)}%` }} /></div></div><span>{duration(station.listened_ms)}</span>{station.station_id && <Button variant="ghost" size="icon" aria-label={`Open ${station.station_name}`} onClick={() => onOpenStation(station.station_id!)}><ArrowRight /></Button>}</div>)}</div>}
        </section>
      </div>
      <section className="page-section listener-section listener-history" aria-label="Recently finished stories">
        <SectionHeading title="Recently finished" description={`${count(insights.total.completed_recordings)} completed ${insights.total.completed_recordings === 1 ? "recording" : "recordings"}`} />
        {!insights.recent.length
          ? <p className="page-empty"><strong>No finished stories yet.</strong>Stories you skip or only partly hear are not marked finished.</p>
          : <div className="listener-history-list">{insights.recent.map(item => <article key={item.segment_id}><div className="listener-history-mark"><Check /></div><div><h3>{item.title}</h3><p>{item.station_name || (item.station_id ? channels.find(channel => channel.id === item.station_id)?.name : (item.listened_ms === null ? "Listening history" : "Story library")) || "Listening history"}<span> · </span><time dateTime={item.completed_at}>{new Date(item.completed_at).toLocaleDateString(undefined, { month: "short", day: "numeric" })}</time><span> · </span>{item.listened_ms === null ? "Time not tracked" : `${duration(item.listened_ms)} tracked playback`}</p>{item.station_id && <HistorySegmentRating stationID={item.station_id} segmentID={item.segment_id} />}</div><Button variant="ghost" aria-label={`Play again: ${item.title}`} onClick={() => onPlayHistory(item)}><Play weight="fill" /><span>Listen again</span></Button></article>)}</div>}
      </section>
      {insights.history_without_listening_time > 0 && <p className="listener-tracking-note">{insights.history_without_listening_time} older completed {insights.history_without_listening_time === 1 ? "recording has" : "recordings have"} no measured listening time.</p>}
    </>}
    <section className="page-section listener-section listener-favorites" aria-label="Favorite stations">
      <SectionHeading title="Favorite stations" />
      {preferences.loading ? <p className="listener-loading"><Loader />Loading favorites</p>
        : !preferences.preferences ? <p className="listener-caption">Favorites could not be loaded.</p>
        : !favorites.length ? <p className="page-empty"><strong>No favorites yet.</strong>Tap a station's heart in Stations to save it here.</p>
        : <div className="listener-favorite-list">{favorites.map(channel => <article key={channel.id}><button className="listener-favorite-open" onClick={() => onOpenStation(channel.id)}><Radio /><span><strong>{channel.name}</strong><small>{channel.labels.slice(0, 2).join(" · ") || "Your saved station"}</small></span><ArrowRight /></button><button type="button" className="favorite-toggle" disabled={preferences.saving} aria-label={`Remove ${channel.name} from favorites`} onClick={() => { void preferences.toggleFavorite(channel.id); }}><Heart weight="fill" /></button></article>)}</div>}
    </section>
  </section>;
}

/** Speed, transitions, volume, player style and interests, saved to the listener
 * profile; Lighter visuals stays on this device. */
export function PlaybackPreferences({ player, station }: { player?: Player; station?: Channel | null }) {
  const [saved, setSaved] = useState("");
  const [volume, setVolume] = useState(player?.volume ?? .8);
  const preferences = useListenerPreferences();
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  useEffect(() => { if (preferences.preferences) setVolume(preferences.preferences.volume); }, [preferences.preferences?.volume]);
  const savePlayback = async (patch: ListenerPreferencePatch) => {
    setSaved("");
    const value = await preferences.update(patch);
    if (value && mounted.current) {
      if (patch.playback_rate !== undefined) player?.setRate(value.playback_rate);
      if (patch.volume !== undefined) player?.setVolume(value.volume);
      setSaved("Playback preferences saved.");
    }
  };
  const unavailable = !preferences.preferences || preferences.saving;
  const lighter = useLighterVisuals();
  // The choice shows at once while its save is in flight.
  const [choosing, setChoosing] = useState<ListenerPlayerStyle | null>(null);
  const [choosingSound, setChoosingSound] = useState<TransitionStyle | null>(null);
  const chosen: ListenerPlayerStyle = choosing || preferences.preferences?.player_style || "station";
  const stationStyle = resolvePlayerStyle("station", station?.player_style);
  const shown = resolvePlayerStyle(chosen, station?.player_style);
  return <section className="settings-page listener-settings page-width" aria-label="Preferences">
    <PageHeader title="Preferences" />
    <section className="page-section listener-section listener-preferences" aria-label="Playback preferences">
      <SectionHeading title="Playback" />
      <label className="listener-preference-row"><span><strong>Listening speed</strong></span><select aria-label="Preferred listening speed" value={preferences.preferences?.playback_rate ?? 1} disabled={unavailable} onChange={event => { void savePlayback({ playback_rate: Number(event.target.value) }); }}>{[.5, .75, 1, 1.25, 1.5, 2].map(rate => <option value={rate} key={rate}>{rate}×{rate === 1 ? " · Normal" : ""}</option>)}</select></label>
      <div className="listener-preference-row transition-preference"><TransitionSoundPicker choice={choosingSound || preferences.preferences?.transition_style || "station"} onChange={transition_style => { setChoosingSound(transition_style); void savePlayback({ transition_style }).finally(() => { if (mounted.current) setChoosingSound(null); }); }} volume={player?.volume ?? volume} disabled={unavailable} followStation name="listener-transition-sound" legend="Between stories" description="The sound between stories. Saved to your account." /></div>
      {PLAYER_STYLES_ENABLED && <div className="listener-preference-row style-preference">
        <div className="style-preference-copy">
          <strong id="player-style-label">Player style</strong><small>How the hosts are drawn while you listen. Saved to your account.</small>
          <div className="style-options" role="radiogroup" aria-labelledby="player-style-label">
            {(["station", defaultPlayerStyle, ...PLAYER_STYLE_IDS.filter(id => id !== defaultPlayerStyle)] as const).map(value => <label key={value} className="style-option">
              <input type="radio" name="player-style" value={value} checked={chosen === value} disabled={unavailable} onChange={() => { setChoosing(value); void savePlayback({ player_style: value }).finally(() => { if (mounted.current) setChoosing(null); }); }} />
              {value === "station" ? <>Each station's default{" "}<em>{station ? `${playerStyles[stationStyle].name} on ${station.name}` : `${playerStyles[stationStyle].name} unless a station chooses another`}</em></> : <>{playerStyles[value].name}{value === defaultPlayerStyle && <>{" "}<em>Default</em></>}</>}
            </label>)}
          </div>
        </div>
        {chosen !== "station" && <figure className="style-preference-preview" aria-label={`Preview: ${playerStyles[shown].name}`}><PlayerStylePreview style={shown} phase="playing" hosts={stageHosts(station?.hosts || [])} compact /><figcaption>Preview · {playerStyles[shown].name}</figcaption></figure>}
      </div>}
      <div className="listener-preference-row listener-volume-preference"><span><strong>Default volume</strong></span><label><span className="sr-only">Preferred volume</span><input aria-label="Preferred volume" type="range" min={0} max={1} step={.05} disabled={unavailable} value={volume} onChange={event => { setVolume(Number(event.target.value)); }} onPointerUp={() => { void savePlayback({ volume }); }} onKeyUp={event => { if (["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) void savePlayback({ volume }); }} /><output>{Math.round(volume * 100)}%</output></label></div>
      {saved && <p role="status" className="listener-saved"><Check />{saved}</p>}
      {preferences.error && <p role="alert" className="listener-error">{preferences.error} {!preferences.preferences && <Button variant="ghost" onClick={() => { void preferences.refresh(); }}>Retry preferences</Button>}<ReportProblemButton fromError /></p>}
    </section>
    <section className="page-section listener-section listener-preferences" aria-label="On this device">
      <SectionHeading title="On this device" />
      <div className="listener-preference-row"><span><strong id="lighter-visuals-label">Lighter visuals</strong><small>No glow and fewer frames, for older phones and battery. Only on this device.</small></span><Switch aria-labelledby="lighter-visuals-label" checked={lighter} onCheckedChange={setLighterVisuals} /></div>
    </section>
    <section className="page-section listener-section listener-preferences" aria-label="Interests">
      <SectionHeading title="Interests" />
      <div className="listener-preference-row" aria-disabled={!betaFeatures.interestsOnboarding}>
        <span><strong>Starter stations from your interests</strong>{!betaFeatures.interestsOnboarding && <small>Browse Stations for now.</small>}</span>
        {betaFeatures.interestsOnboarding ? <Button variant="outline" asChild><Link to="/">Choose interests</Link></Button> : <Button variant="outline" disabled>Choose interests</Button>}
      </div>
    </section>
  </section>;
}
