import { ArrowRight, BookOpen, Broadcast, CaretDown, Check, DotsThree, Flag, Headphones, Info, Radio } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { useMemo, useRef, type CSSProperties } from "react";
import { DropdownMenu as Menu } from "radix-ui";
import { useNavigate } from "react-router";
import { Button } from "@/components/ui/button";
import { Controls, Coverage, Progress, Queue, Volume } from "@/components/studio";
import { StoryCover } from "@/components/story-cover";
import { PlayerStage, useListenStageFeed } from "@/components/player-stage";
import { LiveCaption } from "@/components/live-caption";
import { NextStory, useNextStory } from "@/components/next-story";
import { AudioAdvertisement, StationAds } from "@/components/station-ads";
import { StationWait } from "@/components/station-wait";
import { ListeningOnboarding } from "@/components/listening-onboarding";
import { PlayerStoryDetails } from "@/components/pipeline-node-details";
import { ReportProblemButton, useReporter } from "@/components/listener-reporter";
import { SegmentRating } from "@/components/segment-rating";
import { betaFeatures } from "@/lib/beta-features";
import { reviewLabel } from "@/lib/provenance";
import { storyCover } from "@/lib/story-cover";
import { storyHueStyle } from "@/lib/story-hues";
import { listenStagePhase } from "@/lib/listen-stage";
import { resolvePlayerStyle } from "@/lib/player-styles";
import { olderStoryLabel, upNextState, waitingStory } from "@/lib/up-next";
import type { Channel } from "@/lib/api";
import { useShell } from "@/shell-context";

const switcherLimit = 8;

export function ListenPage() {
  const shell = useShell();
  const reporter = useReporter();
  const reportMenuTrigger = useRef<HTMLButtonElement | null>(null);
  const navigate = useNavigate();
  const { channel, channels, player, controls, radio, busy, news, nowPlaying, preferences, recordingsRequired } = shell;
  const entry = player.boundary && (player.transition || player.phase === "preparing") ? player.boundary.from : player.entry;
  const current = entry?.segment;
  const ageLabel = entry && olderStoryLabel({ older: entry.older, first_eligible_at: (entry.coverage || entry.item?.coverage)?.first_eligible_at });
  const next = useNextStory(player);
  const caughtUp = player.phase === "waiting" && player.waitState === "caught_up";
  const reportingIssue = news.error || news.status?.error || news.status?.production_error;
  const favorites = preferences.preferences?.favorite_station_ids || [];
  const tuneIn = (station: Channel) => void shell.listenStation(station).catch(() => {});
  const library = () => navigate("/stories", { viewTransition: true });
  const waitPhase = busy && player.phase === "idle" ? "preparing" : player.phase;
  const selected = radio.selection?.selected;
  // The card has reading windows and updates after render. Boundary readiness
  // comes directly from the exact successor, including before those card updates.
  const successor = player.phase === "preparing" ? player.boundary?.to || (player.nextEdition ? player.nextEntry : null) : null;
  const upcomingStory = successor ? waitingStory(successor) : waitPhase === "preparing" && selected ? waitingStory(selected) : null;
  const readyBoundary = !!current && !!successor && upNextState(upcomingStory!.readiness, recordingsRequired) === "ready";
  const holding = !!successor && player.phase === "preparing" && !player.transition && !player.adBreak && !readyBoundary;
  const waiting = holding || radio.started && !readyBoundary && !player.transition && !player.adBreak && (player.nextEdition || player.phase === "waiting" || player.phase === "blocked" || !current && !!busy);
  // The cover on show: the story waited for, else the story on air, else the station's own.
  const art = waiting && upcomingStory ? upcomingStory.storyID : !waiting && current ? current.story_id : `station:${channel?.id || "rill"}`;
  const tint = useMemo(() => storyCover(art).mid, [art]);
  const publishers = current ? [...new Set((current.reporting_sources ?? current.sources).map(source => source.publisher))].join(", ") : "";
  const disclosure = player.transition ? "Station transition" : nowPlaying.voices;
  // Resolve the effective style without changing either saved preference.
  const style = resolvePlayerStyle(preferences.preferences?.player_style, channel?.player_style);
  const preparing = busy === "Preparing your station" || player.phase === "preparing" && !player.adBreak && !player.transition && !readyBoundary;
  const stagePhase = listenStagePhase(player, preparing, caughtUp);
  const feed = useListenStageFeed(player, nowPlaying.hosts, stagePhase);
  const wake = [player.audible, player.entry, player.transition, player.boundary, player.nextEntry];
  const stage = (
    <div className="listening-layout">
      <div className="listening-wash" aria-hidden="true" style={{ "--artwork-tint": tint } as CSSProperties} />
      <section className="listening-stage" aria-label="Now playing">
        <h1 className="sr-only">{channel?.name || "Rill"}</h1>
        <div className="stage-topline">
          <StationSwitcher current={channel} channels={channels} favorites={favorites} onChoose={tuneIn} onBrowse={() => navigate("/stations", { viewTransition: true })} />
          <Menu.Root><Menu.Trigger asChild><Button ref={reportMenuTrigger} className="player-overflow" variant="ghost" size="icon" aria-label="Player menu"><DotsThree /></Button></Menu.Trigger><Menu.Portal><Menu.Content className="theme-menu" align="end" sideOffset={8}>{current && <Menu.Item className="theme-menu-item" onSelect={shell.showVoiceInfo}><Info /><span>About these voices</span></Menu.Item>}<Menu.Item className="theme-menu-item" onSelect={() => reporter?.open(undefined, reportMenuTrigger.current)}><Flag /><span>Report a problem or idea</span></Menu.Item></Menu.Content></Menu.Portal></Menu.Root>
        </div>
        <div className="stage-body" data-style={style} style={storyHueStyle(current?.story_id)}>
          <div className="stage-art">
            <PlayerStage style={style} feed={feed} wake={wake} art={<StoryCover key={art} identity={art} className="stage-cover" style={{ "--artwork-tint": tint } as CSSProperties} />} />
          </div>
          <div className="stage-copy">
            {player.adBreak ? (
              <AudioAdvertisement ad={player.adBreak} player={controls} />
            ) : waiting ? (
              <StationWait
                phase={waitPhase}
                selection={radio.selection}
                message={player.waitMessage || player.error}
                station={channel?.name || "this station"}
                next={upcomingStory}
                recordingsRequired={recordingsRequired}
                onToggle={() => { if (player.phase === "waiting" && radio.selection?.state === "production_blocked") void player.startStation(); else controls.toggle(); }}
                onStop={controls.stop}
              />
            ) : current ? (
              <div className="current-story">
                {nowPlaying.status && <p className="current-story-label">
                  <i className="stage-light" aria-hidden="true" />
                  <span>{nowPlaying.status}</span>
                  <Coverage mode={entry?.item?.mode || current.mode} breaking={entry?.item?.breaking} />
                </p>}
                {nowPlaying.tag && <p className="host-names">
                  <button className="host-tag" onClick={shell.showVoiceInfo} aria-haspopup="dialog" aria-label={`${nowPlaying.tag}: about these voices`}>{nowPlaying.tag}</button>
                </p>}
                <h2>{current.title}</h2>
                {ageLabel && <p className="story-age">{ageLabel}</p>}
                {publishers && <p className="story-publishers"><BookOpen aria-hidden="true" />{publishers}</p>}
                {(next || !player.transition && ["playing", "paused"].includes(player.phase)) && <div className="stage-story-detail">
                  {next ? <NextStory entry={next} player={player}/> : <LiveCaption key={current.id} player={player}/>}
                </div>}
                {(disclosure || current.source_review) && <p className="voice-disclosure">
                  {disclosure}
                  {current.source_review && !player.transition && <span className="voice-origin-disclosure">Original transcript: {reviewLabel(current.source_review)}</span>}
                </p>}
                <Progress player={player} />
                <div className="stage-transport">
                  <Controls player={controls} />
                  <Volume player={controls} />
                </div>
                {!player.transition && <SegmentRating publicationID={(entry?.coverage || entry?.item?.coverage)?.publication_id || current.publication_id} context={shell.ratingContext} />}
                <button className="source-link" onClick={() => shell.openSources(current)}>
                  <BookOpen aria-hidden="true" />Transcript & sources
                </button>
                <PlayerStoryDetails administrator={shell.canAdmin} segmentID={current.id} title={current.title} />
              </div>
            ) : (
              <div className="empty-edition">
                <h2>Ready for your first story.</h2>
                <p>Start listening and your hosts will prepare the conversation.</p>
                {channel && <Button disabled={!!busy} onClick={() => tuneIn(channel)}>{busy ? <Loader /> : <Headphones />}Start listening</Button>}
                {news.status?.producing && <p className="empty-progress"><Loader /> Your hosts are preparing the stories</p>}
              </div>
            )}
            {player.error && <p className="playback-error" role="alert">{player.error}<ReportProblemButton fromError /></p>}
            {waiting && reportingIssue && <p className="edition-footnote" role="status">{reportingIssue}</p>}
          </div>
        </div>
        <StationAds player={player} config={shell.advertising} />
      </section>
      <Queue
        key={channel?.id}
        stationID={channel?.id}
        arrivalsLoaded={!!channel && radio.selection?.station_id === channel.id}
        entries={player.station && entry && !player.nextEdition ? [entry] : []}
        played={player.station ? entry === player.boundary?.from ? player.played.slice(0, -1) : player.played : []}
        startIndex={0}
        activeIndex={player.station && !player.nextEdition ? 0 : undefined}
        playing={player.phase === "playing" && player.audible}
        onPlay={() => { if (player.phase !== "playing") controls.toggle(); }}
        onReplay={entry => { if (player.station && !radio.started) radio.begin((entry.coverage || entry.item?.coverage)?.station_id || channel?.id); player.replay(entry); }}
        upcoming={[...(radio.selection?.selected ? [radio.selection.selected] : []), ...(radio.selection?.upcoming || [])].filter(candidate => candidate.segment_id !== entry?.segment.id || !player.station || player.nextEdition)}
        onUpcomingPlay={candidate => void shell.playCandidate(candidate)}
        onUpcomingRead={candidate => void shell.readCandidate(candidate)}
        onSources={shell.openSources}
        onLibrary={library}
        recordingsRequired={recordingsRequired}
        advertisement={player.adBreak?.kind === "sponsor" ? { sponsor: player.adBreak.sponsor, elapsed: player.elapsed, duration: player.duration } : undefined}
      />
    </div>
  );
  return betaFeatures.interestsOnboarding
    ? <ListeningOnboarding onboarding={shell.onboarding} channels={channels} playbackError={player.error} onListen={shell.listenStation} onBrowse={() => navigate("/stations")}>{stage}</ListeningOnboarding>
    : stage;
}

/** Favorites and owned stations first, so the switcher stays short. */
function switcherOrder(channels: Channel[], favorites: string[]) {
  const rank = (station: Channel) => favorites.includes(station.id) ? 0 : station.owned ? 1 : 2;
  return [...channels].sort((a, b) => rank(a) - rank(b));
}

function StationSwitcher({ current, channels, favorites, onChoose, onBrowse }: { current: Channel | null; channels: Channel[]; favorites: string[]; onChoose: (station: Channel) => void; onBrowse: () => void }) {
  return (
    <Menu.Root>
      <Menu.Trigger asChild>
        <button className="station-switcher" aria-label={`Station: ${current?.name || "none selected"}. Switch station`}>
          <Broadcast />
          <span>{current?.name || "Choose a station"}</span>
          <CaretDown />
        </button>
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content className="theme-menu station-menu" sideOffset={8} align="start">
          <Menu.Label className="theme-menu-label">Tune in</Menu.Label>
          {switcherOrder(channels, favorites).slice(0, switcherLimit).map(station => (
            <Menu.Item key={station.id} className="theme-menu-item" onSelect={() => onChoose(station)}>
              <Radio />
              <span>{station.name}</span>
              {station.id === current?.id && <Check />}
            </Menu.Item>
          ))}
          <Menu.Separator className="menu-separator" />
          <Menu.Item className="theme-menu-item" onSelect={onBrowse}>
            <ArrowRight />
            <span>Browse all stations</span>
          </Menu.Item>
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  );
}
