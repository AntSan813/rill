import { useMemo, useRef, type ReactNode } from "react";
import { RillMark } from "@/components/brand";
import type { Player } from "@/hooks/use-player";
import { useStageLoop, type StageFeed } from "@/hooks/use-stage-loop";
import { useVoiceMap } from "@/hooks/use-voice-map";
import { useVoiceSampler } from "@/hooks/use-voice-sampler";
import { stageHandoff } from "@/lib/listen-stage";
import type { Host, PlayerStyle } from "@/lib/models";
import { stageRenderers } from "@/lib/renderers";
import { stageStory, type StageStory } from "@/lib/stage-story";
import type { StagePhase } from "@/lib/voice-renderers";
import "./player-stage.css";

/** The hosts' names in cast order, for the styles that label them. */
export const stageHosts = (hosts: Pick<Host, "name">[]): readonly [string, string] => [hosts[0]?.name || "Mara", hosts[1]?.name || "Jules"];

/**
 * One drawn player style. The canvas is decorative: the caption, the transcript
 * and the controls carry the meaning. Cover ring frames the story's cover, passed
 * as the art; Disc ring turns the Rill disc while a story plays.
 */
export function PlayerStage({ style, feed, art, wake = [], fps }: { style: PlayerStyle; feed: StageFeed; art?: ReactNode; wake?: unknown[]; /** Previews draw at most this often. */ fps?: number }) {
  const canvas = useRef<HTMLCanvasElement>(null), root = useRef<HTMLDivElement>(null);
  const { still } = useStageLoop(canvas, root, stageRenderers[style], feed, wake, fps);
  return <div ref={root} className="player-stage" data-style={style} data-state={feed.phase} data-preparing={feed.phase === "waiting"} data-still={still} aria-hidden="true">
    <canvas ref={canvas} aria-hidden="true" />
    {style === "cover" && art}
    {style === "disc" && <span className="stage-disc"><RillMark size={256} /></span>}
  </div>;
}

/** The story on air as the stage sees it. While a transition plays, the finished
 * story and its measured map stay on stage until the next story starts. */
function useStageStory(player: Player, hosts: Host[]): StageStory | null {
  const map = useVoiceMap(player.recording);
  const entry = player.boundary && (player.transition || player.phase === "preparing") ? player.boundary.from : player.entry;
  const segment = entry?.segment;
  const loaded = !!entry && entry === player.entry && !player.transition;
  const ids = hosts.map(host => host.id).join("\n");
  const retained = useRef<{ id: string; story: StageStory } | null>(null);
  const story = useMemo(() => {
    if (!segment) return null;
    const kept = retained.current?.id === segment.id ? retained.current.story : null;
    const measured = loaded && map && player.recording.includes(`/segments/${segment.id}/`) ? map : null;
    if (kept && (!loaded || !measured && kept.levels)) return kept;
    return stageStory(segment, ids.split("\n"), measured, loaded ? player.duration : 0);
  }, [segment, map, loaded, player.duration, player.recording, ids]);
  retained.current = story && segment ? { id: segment.id, story } : null;
  return story;
}

/** The Listen stage's feed: the player's phase, story, position and voices. */
export function useListenStageFeed(player: Player, hosts: Host[], phase: StagePhase): StageFeed {
  const sample = useVoiceSampler(player, hosts);
  const story = useStageStory(player, hosts);
  const names = stageHosts(hosts);
  return {
    phase, story, hosts: names, sample,
    position: () => {
      if (!story) return 0;
      if (player.transition || player.phase === "preparing" && (player.boundary || player.nextEdition)) return story.duration;
      // Device speech knows its turn exactly, so the stage follows that turn.
      const turn = !player.recorded && player.turn >= 0 ? story.turns[player.turn] : undefined;
      if (turn) return Math.min(turn.end, turn.start + player.turnPosition());
      return Math.min(story.duration, player.position());
    },
    boundary: gentle => stageHandoff(player, gentle),
  };
}
