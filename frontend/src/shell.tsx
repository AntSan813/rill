import { useCallback, useEffect, useRef, useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router";
import { Books, Check, Headphones, MagnifyingGlass, Radio, RssSimple, WarningCircle } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Controls, Evidence, Progress, Volume } from "@/components/studio";
import { RillMark, RillWordmark } from "@/components/brand";
import { AccountMenu } from "@/components/account-menu";
import { SegmentFeedback } from "@/components/segment-feedback";
import { ReportProblemButton, useReporter } from "@/components/listener-reporter";
import { SegmentRatingsProvider } from "@/components/segment-rating";
import { StoryListenButton } from "@/components/story-listen-button";
import { PlayerStoryDetails } from "@/components/pipeline-node-details";
import { useStationAdvertising } from "@/hooks/use-station-advertising";
import { usePlayer } from "@/hooks/use-player";
import { isListeningActive } from "@/lib/player-phase";
import { useMediaSession } from "@/hooks/use-media-session";
import { useStationFeed } from "@/hooks/use-station-feed";
import { useListenerPreferences } from "@/hooks/use-listener-preferences";
import { useListeningTracker } from "@/hooks/use-listening-tracker";
import { usePlayTelemetry } from "@/hooks/use-play-telemetry";
import { resolvePlayerStyle, useLighterVisuals } from "@/lib/player-styles";
import { useCompletionOutbox } from "@/hooks/use-completion-outbox";
import { useStationListening } from "@/hooks/use-station-listening";
import { useOnboarding } from "@/hooks/use-onboarding";
import { useVoiceMap } from "@/hooks/use-voice-map";
import { useStoryTitleTransition } from "@/hooks/use-story-title-transition";
import { useReducedMotion } from "@/lib/motion";
import { isCreatorReview } from "@/lib/provenance";
import { storyHueStyle } from "@/lib/story-hues";
import { accessDate, hasCapability, isAdministrator, planName } from "@/lib/access";
import { betaFeatures } from "@/lib/beta-features";
import { readSharedLink } from "@/lib/share-links";
import { authSnapshot, isCurrentAccount, subscribeAuth, type ActiveSession } from "@/lib/session";
import { finiteAPI, type StationCandidate } from "@/lib/finite-api";
import { api, ApiError, type Capabilities, type Channel, type Segment, type Show, type Story, type Topic } from "@/lib/api";
import { dayLabel, storyTopic, timeOfDay } from "@/lib/format";
import type { HistoryEntry, NowPlaying, Shell as ShellState } from "@/shell-context";
import { turnAt } from "@/lib/voice-levels";
import { listeningStatus } from "@/lib/listen-stage";
import { localTransitionSound, resolveTransitionSound } from "@/lib/transition-sounds";
import { flushSponsorReceipt } from "@/lib/sponsor-spots";

const sections = [
  { to: "/", title: "Listen", icon: Headphones, end: true },
  { to: "/stories", title: "Stories", icon: Books, end: false },
  { to: "/stations", title: "Stations", icon: Radio, end: false },
] as const;
// Creator and Studio accounts manage their own feeds apart from any one station.
const sourcesSection = { to: "/sources", title: "Sources", icon: RssSimple, end: false } as const;
const message = (error: unknown) =>
  error instanceof Error ? error.message : "Something went wrong. Please try again.";

export function Shell({ session, onSignOut }: { session: ActiveSession; onSignOut: () => void }) {
  const canAdmin = isAdministrator(session);
  const navigation = hasCapability(session, "create_sources") ? [...sections, sourcesSection] : sections;
  const location = useLocation();
  const navigate = useNavigate();
  const still = useReducedMotion();
  const storyTransition = useStoryTitleTransition();
  const accountGeneration = useRef(authSnapshot().generation).current;
  const sharedLink = useRef(readSharedLink(window.location.pathname, window.location.search));
  const firstLocation = useRef(location.key);
  const [sharedUnavailable, setSharedUnavailable] = useState(false);
  const [ready, setReady] = useState(false);
  const [channels, setChannels] = useState<Channel[]>([]);
  const [topics, setTopics] = useState<Topic[]>([]);
  const [channel, setChannel] = useState<Channel | null>(null);
  const [capabilities, setCapabilities] = useState<Capabilities | null>(null);
  const [stories, setStories] = useState<Story[]>([]);
  const [incomingStories, setIncomingStories] = useState<Story[] | null>(null);
  const [busy, setBusy] = useState("Connecting to the station");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [sourceSegment, setSourceSegment] = useState<Segment | null>(null);
  const [sourceStation, setSourceStation] = useState<string | undefined>(undefined);
  const [sourceStory, setSourceStory] = useState<Story | null>(null);
  const [infoOpen, setInfoOpen] = useState(false);
  const [libraryBusy, setLibraryBusy] = useState<string | null>(null);
  const alive = useRef(true);
  const signingOut = useRef(false);
  const stationRun = useRef(0);
  const stationRequest = useRef<AbortController | null>(null);
  const stationStarting = useRef(false);
  const libraryRequest = useRef<AbortController | null>(null);
  const channelRef = useRef(channel);
  channelRef.current = channel;
  const preferences = useListenerPreferences();
  const reporter = useReporter();
  const preferencesRef = useRef(preferences);
  preferencesRef.current = preferences;
  const onboarding = useOnboarding();
  const storiesRef = useRef(stories);
  storiesRef.current = stories;
  const completions = useCompletionOutbox();
  const listeningObserver = useRef<Pick<ReturnType<typeof useListeningTracker>, "observe" | "editorialMillis" | "sessionID"> | null>(null);
  const lighterVisuals = useLighterVisuals();
  const telemetry = usePlayTelemetry(() => {
    const session_id = listeningObserver.current?.sessionID();
    return session_id ? { session_id, player_style: resolvePlayerStyle(preferences.preferences?.player_style, channel?.player_style), lighter_visuals: lighterVisuals } : null;
  });
  const refreshCapabilities = useCallback(async (signal: AbortSignal) => {
    const value = await api.capabilities(signal);
    if (!signal.aborted && alive.current && isCurrentAccount(accountGeneration)) setCapabilities(value);
    return value;
  }, [accountGeneration]);
  const generatedSpeech = capabilities?.speech_generation_available ?? capabilities?.recorded_audio ?? false;
  const radio = useStationListening(channel?.id, generatedSpeech, completions.coverageIDs);
  const player = usePlayer(capabilities?.recorded_audio || false, {
    selection: radio.selection, next: radio.next, prepareAhead: radio.prepareAhead, complete: completions.enqueue, pass: radio.pass,
    stop: () => { stationStarting.current = false; stationRequest.current?.abort(); libraryRequest.current?.abort(); stationRun.current++; setBusy(""); radio.stop(); },
    generatedSpeech, refreshCapabilities, validateContinuation: radio.validateContinuation, acceptContinuation: radio.acceptContinuation, telemetry,
    observe: value => listeningObserver.current?.observe(value), editorialMillis: () => listeningObserver.current?.editorialMillis() || 0,
  }, resolveTransitionSound(preferences.preferences?.transition_style, channel?.transition_sound), localTransitionSound(channel?.transition_sound));
  const adSetupRoute = location.pathname === "/" || /^\/stations(?:\/[^/]+)?$/.test(location.pathname);
  const advertising = useStationAdvertising(player, adSetupRoute && !!channel && (location.pathname !== "/" || player.station || !player.entry));
  radio.pin(player.station && radio.started ? player.entry : null);
  const listening = useListeningTracker(player, (player.entry?.coverage || player.entry?.item?.coverage)?.station_id || player.entry?.segment.channel_id || channel?.id || null);
  listeningObserver.current = listening;
  const preferencesApplied = useRef(false);
  useEffect(() => {
    if (!preferences.loading && !preferences.error && preferences.preferences && !preferencesApplied.current) {
      preferencesApplied.current = true;
      player.setRate(preferences.preferences.playback_rate);
      player.setVolume(preferences.preferences.volume);
    }
  }, [preferences.loading, preferences.error, preferences.preferences]);
  const playbackControls = {
    ...player,
    play: () => {
      if (stationStarting.current) return;
      if (playerRef.current.station && !radio.isStarted() && channelRef.current) void listenStation(channelRef.current).catch(() => {});
      else playerRef.current.play();
    },
    pause: () => {
      if (stationStarting.current) { stationStarting.current = false; playerRef.current.stop(); }
      else playerRef.current.pause();
    },
    toggle: () => {
      if (busy === "Preparing your station") { stationRequest.current?.abort(); stationRun.current++; setBusy(""); if (player.phase === "idle") player.stop(); else player.toggle(); }
      else if (player.station && !radio.started && channelRef.current) void listenStation(channelRef.current).catch(() => {});
      else player.toggle();
    },
    skip: () => { if (player.station && !radio.started) radio.begin((player.entry?.coverage || player.entry?.item?.coverage)?.station_id || channelRef.current?.id); player.skip(); },
    stop: player.stop,
    setRate: (value: number) => { player.setRate(value); void preferences.update({ playback_rate: value }).catch(() => {}); },
    setVolume: (value: number) => { player.setVolume(value); void preferences.update({ volume: value }).catch(() => {}); },
  };
  useMediaSession(playbackControls);
  const playerRef = useRef(player);
  playerRef.current = player;
  const playbackContext = useCallback(() => {
    const current = playerRef.current;
    // Background playback can advance without timeupdate or a React render.
    // Between stories or during cues/ads, retain the story's clock.
    const position = !current.nextEdition && !current.transition && !current.adBreak && ["playing", "paused"].includes(current.phase)
      ? current.position() : current.elapsed;
    return { ...telemetry.snapshot(current.entry?.segment.id), position_ms: Math.floor(Math.max(0, position * 1000)) };
  }, [telemetry]);
  useEffect(() => reporter?.register(() => {
    const currentPlayer = playerRef.current, segment = currentPlayer.entry?.segment;
    const coverage = currentPlayer.entry?.coverage || currentPlayer.entry?.item?.coverage;
    const stationID = coverage?.station_id || segment?.channel_id || channelRef.current?.id;
    return { station_id: stationID || undefined, segment_id: segment?.id, publication_id: coverage?.publication_id || segment?.publication_id,
      stationName: channelRef.current?.id === stationID ? channelRef.current?.name : undefined, segmentTitle: segment?.title,
      context: { ...playbackContext(),
        player_style: resolvePlayerStyle(preferencesRef.current.preferences?.player_style, channelRef.current?.player_style),
        format: segment?.format, play_state: currentPlayer.phase === "preparing" ? "waiting" : currentPlayer.phase === "blocked" ? "error" : currentPlayer.phase } };
  }), [reporter?.register, playbackContext]);
  useEffect(() => subscribeAuth(() => {
    if (!isCurrentAccount(accountGeneration)) playerRef.current.stop();
  }), [accountGeneration]);
  const sponsorRoute = useRef(location.key);
  useEffect(() => {
    if (sponsorRoute.current !== location.key && playerRef.current.adBreak?.kind === "sponsor") playerRef.current.stop();
    sponsorRoute.current = location.key;
  }, [location.key]);
  useEffect(() => {
    if (!radio.isStarted() && radio.preview && !playerRef.current.entry && !sharedLink.current) playerRef.current.load([radio.preview]);
  }, [radio.preview, radio.started]);
  useEffect(() => {
    if (radio.started && player.phase === "waiting" && radio.selection?.selected && ["ready", "preparing"].includes(radio.selection.state)) playerRef.current.continue();
  }, [radio.started, radio.selection, player.phase]);
  // A shared station link only shapes the first visit; any navigation ends it.
  useEffect(() => {
    if (!sharedLink.current || location.key === firstLocation.current) return;
    sharedLink.current = null;
    setSharedUnavailable(false);
  }, [location.key]);
  const receiveFeed = useCallback(async (nextStories: Story[], _show: Show | null, signal: AbortSignal, stationID: string) => {
    if (!alive.current || signal.aborted || stationID !== channelRef.current?.id) return;
    const previous = storiesRef.current;
    const changed = nextStories.some((story) => !previous.some((old) => old.id === story.id && old.version === story.version));
    if (changed && previous.length) setIncomingStories(nextStories);
    else {
      setStories(nextStories);
      storiesRef.current = nextStories;
      setIncomingStories(null);
    }
  }, []);
  const news = useStationFeed(channel?.id, receiveFeed);
  const showIncomingStories = () => {
    if (!incomingStories) return;
    setStories(incomingStories);
    storiesRef.current = incomingStories;
    setIncomingStories(null);
  };
  const connect = useCallback(async () => {
    stationRequest.current?.abort();
    const controller = new AbortController(); stationRequest.current = controller;
    const run = ++stationRun.current;
    const active = () => alive.current && !controller.signal.aborted && run === stationRun.current;
    setError("");
    setBusy("Connecting to the station");
    try {
      const [stations, caps, sourceTopics] = await Promise.all([
        api.channels(controller.signal),
        api.capabilities(controller.signal),
        api.topics(controller.signal),
      ]);
      if (!active()) return;
      setChannels(stations);
      setCapabilities(caps);
      setTopics(sourceTopics);
      const link = sharedLink.current;
      const linked = link && !link.invalid ? stations.find(station => station.id === link.station) : undefined;
      if (link && !linked) { setSharedUnavailable(true); return; }
      let savedStation = "";
      try { savedStation = localStorage.getItem("finalfm.station") || ""; } catch { /* Optional local preference. */ }
      const first = linked || stations.find(station => station.id === savedStation) || stations.find(station => station.id === "ai-tech") || stations[0];
      if (!first) throw new Error("This station has not been set up yet.");
      setChannel(first);
      channelRef.current = first;
      if (linked) { setSharedUnavailable(false); return; }
      const sourceStories = await api.stories(controller.signal, first.id);
      if (!active()) return;
      setStories(sourceStories); storiesRef.current = sourceStories;
    } catch (error) {
      if (active()) setError(message(error));
    } finally {
      if (active()) { setBusy(""); setReady(true); }
    }
  }, []);
  useEffect(() => {
    alive.current = true;
    void connect();
    return () => {
      alive.current = false;
      stationRequest.current?.abort();
      libraryRequest.current?.abort();
    };
  }, [connect]);
  const openStory = async (story: Story, play: boolean, trigger?: HTMLElement) => {
    libraryRequest.current?.abort(); const controller = new AbortController(); libraryRequest.current = controller; const run = stationRun.current;
    setLibraryBusy(story.id);
    setError("");
    try {
      const detail = await api.story(story.id, controller.signal, channelRef.current?.id);
      if (controller.signal.aborted || run !== stationRun.current || !alive.current) return;
      const segment = detail.segments.find(segment => segment.id === story.latest_segment_id) || detail.segments.find(segment => segment.channel_id === channelRef.current?.id);
      if (play && !segment) {
        setNotice("This story has no conversation yet.");
        return;
      }
      if (play) {
        await playHistory({ segment_id: segment!.id, story_id: segment!.story_id, station_id: channelRef.current?.id || segment!.channel_id || null });
      } else {
        storyTransition.open(() => {
          setLibraryBusy(null);
          setSourceStory(detail.story);
          const matching = segment && segment.story_version === detail.story.version ? segment : null;
          setSourceSegment(matching);
          if (matching) setSourceStation(channelRef.current?.id || matching.channel_id);
        }, trigger);
      }
    } catch (error) {
      if (!controller.signal.aborted && run === stationRun.current) setError(message(error));
    } finally {
      if (!controller.signal.aborted && run === stationRun.current) setLibraryBusy(null);
    }
  };
  const openSources = (segment: Segment, station?: string) => {
    const entry = [playerRef.current.entry, ...playerRef.current.queue, ...playerRef.current.played.map(item => item.entry)].find(entry => entry?.segment.id === segment.id);
    setSourceStation(station || (entry?.coverage || entry?.item?.coverage)?.station_id || segment.channel_id);
    setSourceStory(storiesRef.current.find(story => story.id === segment.story_id && story.version === segment.story_version && story.latest_segment_id === segment.id) || null);
    setSourceSegment(segment);
  };
  const playCandidate = async (candidate: StationCandidate) => {
    if (!candidate.segment_id || !candidate.script_ready || !channelRef.current) return;
    const pressedAt = playerRef.current.initializePlayback();
    libraryRequest.current?.abort();
    const controller = new AbortController(); libraryRequest.current = controller;
    const station = channelRef.current, run = stationRun.current;
    setLibraryBusy(candidate.story_id); setError("");
    try {
      const [segment, coverage] = await Promise.all([api.segment(candidate.segment_id, controller.signal), finiteAPI.coverage(station.id, candidate.segment_id, controller.signal, accountGeneration)]);
      if (controller.signal.aborted || run !== stationRun.current || !alive.current) return;
      if (playerRef.current.station && radio.started && playerRef.current.entry) radio.pass(playerRef.current.entry);
      if (!radio.started) radio.begin(station.id);
      playerRef.current.load([{ segment, coverage, older: candidate.older }], true, 0, true, radio.started, pressedAt);
    } catch (error) { if (!controller.signal.aborted && run === stationRun.current) setError(message(error)); }
    finally { if (!controller.signal.aborted && run === stationRun.current) setLibraryBusy(null); }
  };
  const readCandidate = async (candidate: StationCandidate) => {
    if (!candidate.segment_id) return;
    libraryRequest.current?.abort(); const controller = new AbortController(); libraryRequest.current = controller;
    const run = stationRun.current; setLibraryBusy(candidate.story_id);
    try { const segment = await api.segment(candidate.segment_id, controller.signal); if (!controller.signal.aborted && run === stationRun.current) openSources(segment, radio.selection?.station_id); }
    catch (error) { if (!controller.signal.aborted && run === stationRun.current) setError(message(error)); }
    finally { if (!controller.signal.aborted && run === stationRun.current) setLibraryBusy(null); }
  };
  const current = player.entry?.segment;
  const hosts = current?.hosts || channel?.hosts || [];
  const hostLine = hosts.map((host) => host.name).join(" & ");
  const creatorWritten = current?.writer === "creator" || isCreatorReview(current?.review);
  const generated = !!current && current.review !== "source-excerpt-preview";
  // The tag says who wrote the words; the detail adds how they are voiced when that is not the default.
  const tag = creatorWritten ? "A creator's conversation · Unreviewed" : generated || !current ? "" : "Excerpt preview";
  const voices = player.recorded ? generated || creatorWritten ? "" : "Recorded voices" : "Device voices";
  const status = listeningStatus(player);
  const nowPlaying: NowPlaying = { segment: current, hosts, status, tag, voices, generated, creatorWritten };
  // Device speech reports the turn it is speaking; a recording follows its measured turn timing.
  const voiceMap = useVoiceMap(player.recording);
  const spokenTurn = player.turn >= 0 ? player.turn : voiceMap ? turnAt(voiceMap.turns, player.elapsed) : -1;
  const viewSources = sourceSegment?.reporting_sources ?? sourceSegment?.sources ?? sourceStory?.sources ?? [];
  const viewTime = sourceStory?.latest_published_at || viewSources.reduce((latest, source) => source.published_at > latest ? source.published_at : latest, "") || sourceSegment?.created_at;
  const viewTopic = sourceSegment?.origin === "creator" ? "Original story" : storyTopic(sourceStory || {labels:viewSources.flatMap(source => source.labels)});
  const viewSummary = sourceStory?.summary || sourceSegment?.context || viewSources[0]?.excerpt;
  const viewOnAir = sourceSegment?.story_id === current?.story_id && (player.phase === "playing" || player.phase === "paused");
  const sourceEntry = [player.entry, ...player.queue, ...player.played.map(item => item.entry)].find(entry => entry && entry.segment.id === sourceSegment?.id
    && (!sourceStation || (entry.coverage || entry.item?.coverage)?.station_id === sourceStation));
  const sourcePublication = (sourceEntry?.coverage || sourceEntry?.item?.coverage)?.publication_id
    || (sourceSegment?.channel_id === sourceStation ? sourceSegment?.publication_id : undefined);
  const stationSaved = (updated: Channel) => {
    setChannels(old => old.some(station => station.id === updated.id) ? old.map(station => station.id === updated.id ? { ...station, ...updated } : station) : [...old, updated]);
    if (channelRef.current?.id === updated.id) { setChannel(old => old ? { ...old, ...updated } : updated); channelRef.current = { ...channelRef.current, ...updated }; }
  };
  const catalogSaved = async () => { const [stations, sourceTopics] = await Promise.all([api.channels(), api.topics()]); if (!alive.current) return; setChannels(stations); const active = stations.find(station => station.id === channelRef.current?.id); if (active) { setChannel(active); channelRef.current = active; } setTopics(sourceTopics); };
  const listenStation = async (station: Channel) => {
    if (channelRef.current?.id === station.id && stationStarting.current) return;
    if (channelRef.current?.id === station.id && radio.isStarted() && playerRef.current.station) { if (!isListeningActive(playerRef.current.phase)) playerRef.current.play(); return; }
    const pressedAt = playerRef.current.initializePlayback();
    const run = ++stationRun.current;
    stationRequest.current?.abort(); const controller = new AbortController(); stationRequest.current = controller;
    stationStarting.current = true;
    libraryRequest.current?.abort(); setLibraryBusy(null);
    playerRef.current.load([]);
    setChannel(station); channelRef.current = station;
    radio.begin(station.id);
    setStories([]); storiesRef.current = []; setIncomingStories(null); setError(""); setNotice(""); setBusy("Preparing your station");
    try { localStorage.setItem("finalfm.station", station.id); } catch { /* Playback remains available. */ }
    try {
      const nextStories = await api.stories(controller.signal, station.id);
      if (controller.signal.aborted || run !== stationRun.current) return;
      setStories(nextStories); storiesRef.current = nextStories;
      await playerRef.current.startStation(pressedAt);
    } catch (error) { if (!controller.signal.aborted && run === stationRun.current) { setError(message(error)); throw error; } }
    finally {
      if (stationRequest.current === controller) stationStarting.current = false;
      if (!controller.signal.aborted && run === stationRun.current) setBusy("");
    }
  };
  const playHistory = async (entry: HistoryEntry) => {
    const pressedAt = playerRef.current.initializePlayback();
    stationRequest.current?.abort(); libraryRequest.current?.abort();
    playerRef.current.stop();
    const run = ++stationRun.current;
    const controller = new AbortController(); stationRequest.current = controller;
    setLibraryBusy(entry.story_id); setError(""); setBusy("Loading your conversation");
    const active = () => alive.current && !controller.signal.aborted && run === stationRun.current;
    try {
      const segment = await api.segment(entry.segment_id, controller.signal);
      if (!active()) return;
      const station = channels.find(station => station.id === (entry.station_id || segment.channel_id));
      const changed = station && station.id !== channelRef.current?.id;
      if (station) {
        setChannel(station); channelRef.current = station;
        try { localStorage.setItem("finalfm.station", station.id); } catch { /* Optional local preference. */ }
        if (changed) {
          setStories([]); storiesRef.current = []; setIncomingStories(null);
          const scopedStories = await api.stories(controller.signal, station.id);
          if (!active()) return;
          setStories(scopedStories); storiesRef.current = scopedStories;
        }
      }
      const stationID = entry.station_id || segment.channel_id;
      let coverage;
      if (stationID) { try { coverage = await finiteAPI.coverage(stationID, segment.id, controller.signal, accountGeneration); } catch (error) { if (!(error instanceof ApiError && error.status === 404)) throw error; } }
      if (!active()) return;
      setNotice(coverage ? "" : "This older recording has no reliable station history mapping. It won't mark a station story as heard.");
      playerRef.current.load([{ segment, coverage }], true, 0, false, false, pressedAt);
    } catch (error) { if (active()) setError(message(error)); }
    finally { if (active()) { setLibraryBusy(null); setBusy(""); } }
  };
  const shell: ShellState = {
    session, canAdmin, ready, channel, channels, topics, stories,
    hasIncomingStories: !!incomingStories, showIncomingStories,
    player, advertising, controls: playbackControls, radio, preferences, onboarding, news, nowPlaying, recordingsRequired: generatedSpeech,
    busy, libraryBusy, sharedUnavailable,
    listenStation, playHistory, openStory, openSources, playCandidate, readCandidate,
    stationSaved, catalogSaved,
    modelsSaved: () => { const controller = new AbortController(); void refreshCapabilities(controller.signal).catch(() => {}); },
    showVoiceInfo: () => setInfoOpen(true),
    ratingContext: playbackContext,
  };
  const onListenPage = location.pathname === "/";
  const issue = error || preferences.error || listening.error || radio.error;
  const incomingCount = radio.selection?.incoming_count;
  const signOut = async () => {
    if (signingOut.current) return;
    signingOut.current = true;
    const generation = authSnapshot().generation;
    const receipt = playerRef.current.stop();
    // Deliver the departing account's last spot time before signOut revokes its
    // request authority. The deadline never permits delivery as another account.
    if (receipt) await flushSponsorReceipt(receipt);
    if (isCurrentAccount(generation)) onSignOut();
  };
  return (
    <SegmentRatingsProvider enabled={capabilities?.features?.segment_ratings === true}><div className="studio-app">
      <a href="#main" className="skip-link">Skip to content</a>
      <header className="app-header">
        <NavLink to="/" end className="wordmark" aria-label="Rill home"><RillWordmark turning={player.phase === "playing" && player.audible} /></NavLink>
        <nav className="desktop-nav" aria-label="Main navigation">
          {navigation.map(item => <NavLink key={item.to} to={item.to} end={item.end} viewTransition={!still}>
            {item.title}
            {item.to === "/stories" && <NewStoriesCount count={incomingCount} />}
          </NavLink>)}
        </nav>
        <div className="header-actions">
          <Button variant="ghost" size="icon" aria-label="Search stories" onClick={() => navigate("/stories", { state: { focusSearch: true }, viewTransition: !still })}><MagnifyingGlass /></Button>
          <AccountMenu session={session} canAdmin={canAdmin} onSignOut={() => { void signOut(); }} />
        </div>
      </header>
      <main id="main" className="main-content">
        {betaFeatures.planBanner && session.mode === "invited" && session.access?.grant_active && session.access.grant && <div className="account-access-notice" role="note" aria-label="Complimentary plan"><strong>{planName(session.access.grant.tier)} complimentary access</strong><span>Ends {accessDate(session.access.grant.expires_at)} · After expiry: {planName(session.access.base_tier)}</span></div>}
        {(issue || notice) && (
          <div className={`station-notice ${issue ? "notice-error" : ""}`} role={issue ? "alert" : "status"}>
            {issue ? <WarningCircle /> : <Check />}
            <span>{error || notice || preferences.error || listening.error || radio.error}</span>
            {error && !channel && <Button variant="outline" onClick={() => void connect()}>Retry</Button>}
            {issue && <ReportProblemButton fromError />}
          </div>
        )}
        {/* Work in progress floats over the page so starting a story never shifts the list being read. */}
        {busy && <div className="busy-status" role="status"><Loader />{busy}</div>}
        {completions.error && <div className="station-notice notice-error completion-notice" role="alert"><WarningCircle /><span>{completions.error}</span><Button variant="outline" onClick={completions.retry}>Retry history sync</Button><ReportProblemButton fromError /></div>}
        <Outlet context={shell} />
      </main>
      {current && !onListenPage && (
        <footer className="persistent-player" aria-label="Persistent player" style={storyHueStyle(current.story_id)}>
          <NavLink to="/" end className="persistent-story" aria-label="Open the player" viewTransition={!still}>
            <RillMark size={48} />
            <div>
              <strong>
                {player.adBreak || player.transition ? status : player.nextEdition ? player.phase === "paused" ? "Listening paused" : status : current.title}
              </strong>
              <span>{channel?.name}</span>
            </div>
          </NavLink>
          <Progress player={player} compact />
          <Controls player={playbackControls} compact />
          <Button
            variant="ghost"
            className="footer-speed"
            aria-label={`Playback speed ${player.rate}x`}
            onClick={() => playbackControls.setRate(player.rate === 1 ? 1.25 : player.rate === 1.25 ? 1.5 : 1)}
          >
            {player.rate}×
          </Button>
          <Volume player={playbackControls} />
          <Button variant="ghost" size="icon" className="footer-sources" aria-label="Open transcript and sources" onClick={() => openSources(current)}>
            <Books />
          </Button>
          <PlayerStoryDetails administrator={canAdmin} segmentID={current.id} title={current.title} />
        </footer>
      )}
      <nav className="mobile-nav" aria-label="Mobile navigation">
        {navigation.map(item => <NavLink key={item.to} to={item.to} end={item.end} viewTransition={!still}>
          {({ isActive }) => <><item.icon weight={isActive ? "fill" : "regular"} /><span>{item.title}</span>{item.to === "/stories" && <NewStoriesCount count={incomingCount} />}</>}
        </NavLink>)}
      </nav>
      <Dialog
        open={!!sourceSegment || !!sourceStory}
        onOpenChange={(open) => { if (!open) storyTransition.close(() => { setSourceSegment(null); setSourceStory(null); }); }}
      >
        <DialogContent className="source-dialog story-dialog" aria-describedby={viewSummary ? "story-view-description" : undefined} onCloseAutoFocus={storyTransition.restoreFocus}>
          <DialogHeader>
            <div className="story-view-meta">
              <span>{viewTopic}</span>
              {(viewSources[0]?.publisher || sourceSegment?.author_handle) && <span>{viewSources[0]?.publisher || sourceSegment?.author_handle}</span>}
              {viewTime && <time dateTime={viewTime}>{dayLabel(viewTime)} · {timeOfDay(viewTime)}</time>}
            </div>
            <DialogTitle ref={storyTransition.title}>{sourceSegment?.title || sourceStory?.title || "Reporting behind the story"}</DialogTitle>
            {viewSummary && <DialogDescription id="story-view-description">{viewSummary}</DialogDescription>}
            {sourceSegment ? <StoryListenButton labelled aired onAir={viewOnAir} playing={player.phase === "playing"} busy={libraryBusy === sourceSegment.story_id || sourceSegment.id === current?.id && player.phase === "preparing"} onToggle={playbackControls.toggle} onListen={() => void playHistory({segment_id:sourceSegment.id,story_id:sourceSegment.story_id,station_id:sourceStation || sourceSegment.channel_id || null})} /> : <p className="story-unaired">Not aired yet. A conversation is not available.</p>}
            {(error || player.error) && <p className="voice-form-error" role="alert">{error || player.error}<ReportProblemButton fromError /></p>}
          </DialogHeader>
          {(sourceSegment || sourceStory) && (
            <Evidence
              key={sourceSegment?.id || sourceStory?.id}
              segment={sourceSegment || undefined}
              story={sourceStory || undefined}
              administrator={canAdmin}
              selection={[...player.queue, ...player.played.map(item => item.entry)].find(entry => entry.segment.id === sourceSegment?.id)?.item?.selection}
              activeTurn={sourceSegment?.id === current?.id && !player.transition ? spokenTurn : -1}
            />
          )}
          {sourceSegment && (sourceStation || sourceSegment.channel_id) && <footer className="story-view-footer"><SegmentFeedback stationId={sourceStation || sourceSegment.channel_id!} segmentId={sourceSegment.id} publicationId={sourcePublication} title={sourceSegment.title} /></footer>}
        </DialogContent>
      </Dialog>
      <Dialog open={infoOpen} onOpenChange={setInfoOpen}>
        <DialogContent className="voice-dialog">
          <DialogHeader>
            <DialogTitle>{creatorWritten ? "A creator's conversation" : generated ? "Meet your AI hosts" : "You're listening to a preview"}</DialogTitle>
            <DialogDescription>
              {creatorWritten
                ? `${current?.author_handle || "The creator"} wrote or edited this transcript. It is unreviewed.`
                : generated
                  ? `${hostLine || "Your hosts"} are AI voices, working from the reporting linked to each story.`
                  : "These scripts are source-excerpt previews."}
            </DialogDescription>
          </DialogHeader>
          <p>
            {player.recorded
              ? "This station uses recorded, synthetic voices."
              : "Playback uses your device's speech voices."}
          </p>

          <Button onClick={() => setInfoOpen(false)}>Got it</Button>
        </DialogContent>
      </Dialog>
    </div></SegmentRatingsProvider>
  );
}

/**
 * Stories that arrived since this listening run began. A null count means the
 * server could not compare against the run's starting point, so the badge says
 * so instead of presenting the whole backlog as new.
 */
function NewStoriesCount({ count }: { count: number | null | undefined }) {
  if (count === null) return <span className="nav-count" aria-label="New-story count unavailable">?</span>;
  if (!count) return null;
  return <span className="nav-count" aria-label={`${count} new ${count === 1 ? "story" : "stories"}`}>{count}</span>;
}
