import { useOutletContext } from "react-router";
import type { GoogleAdConfig } from "@/lib/advertising-api";
import type { Player } from "@/hooks/use-player";
import type { OnboardingController } from "@/hooks/use-onboarding";
import type { useStationListening } from "@/hooks/use-station-listening";
import type { useListenerPreferences } from "@/hooks/use-listener-preferences";
import type { useStationFeed } from "@/hooks/use-station-feed";
import type { ActiveSession } from "@/lib/session";
import type { StationCandidate } from "@/lib/finite-api";
import type { ListenerHistoryItem } from "@/lib/listener-api";
import type { Channel, Host, Segment, Story, Topic } from "@/lib/api";

export type HistoryEntry = Pick<ListenerHistoryItem, "segment_id" | "story_id" | "station_id">;

/** What the persistent player is doing, phrased for every surface that shows it. */
export type NowPlaying = {
  segment?: Segment;
  hosts: Host[];
  /** Short state, e.g. "Now playing" or "Caught up". */
  status: string;
  /** Exception label for creator transcripts and excerpt previews; otherwise empty. */
  tag: string;
  /** How the words are voiced, when that is not the station's recorded default. */
  voices: string;
  generated: boolean;
  creatorWritten: boolean;
};

/**
 * State and actions owned by the app shell. The shell stays mounted across
 * routes so playback, listening history and station selection survive
 * navigation; pages read it through the router outlet.
 */
export type Shell = {
  session: ActiveSession;
  canAdmin: boolean;
  /** The station catalog has loaded (or failed to load) at least once. */
  ready: boolean;
  channel: Channel | null;
  channels: Channel[];
  topics: Topic[];
  stories: Story[];
  /** A newer story list arrived for the current station but is not shown yet. */
  hasIncomingStories: boolean;
  showIncomingStories: () => void;
  /** Raw player state and transport. */
  player: Player;
  advertising: GoogleAdConfig | null;
  /** Transport actions that also manage the station run and saved preferences. */
  controls: Player;
  radio: ReturnType<typeof useStationListening>;
  preferences: ReturnType<typeof useListenerPreferences>;
  onboarding: OnboardingController;
  news: ReturnType<typeof useStationFeed>;
  nowPlaying: NowPlaying;
  /** Stories need their recording before they can play; false when the device speaks scripts. */
  recordingsRequired: boolean;
  busy: string;
  libraryBusy: string | null;
  sharedUnavailable: boolean;
  listenStation: (station: Channel) => Promise<void>;
  playHistory: (entry: HistoryEntry) => Promise<void>;
  openStory: (story: Story, play: boolean, trigger?: HTMLElement) => Promise<void>;
  openSources: (segment: Segment, station?: string) => void;
  playCandidate: (candidate: StationCandidate) => Promise<void>;
  readCandidate: (candidate: StationCandidate) => Promise<void>;
  stationSaved: (station: Channel) => void;
  catalogSaved: () => Promise<void>;
  modelsSaved: () => void;
  showVoiceInfo: () => void;
  ratingContext: () => { play_id?: string; position_ms: number };
};

export const useShell = () => useOutletContext<Shell>();
