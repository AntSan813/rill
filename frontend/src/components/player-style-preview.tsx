import { useRef } from "react";
import { PlayerStage } from "@/components/player-stage";
import { StoryCover } from "@/components/story-cover";
import type { StageFeed } from "@/hooks/use-stage-loop";
import { useReducedMotion } from "@/lib/motion";
import type { PlayerStyle } from "@/lib/models";
import { resolvePlayerStyle } from "@/lib/player-styles";
import { storyHueStyle } from "@/lib/story-hues";
import { SAMPLE_START, sampleStory } from "@/lib/player-style-sample";
import { stageSpeakerAt, voiceAt } from "@/lib/stage-story";
import { silence } from "@/lib/voice-levels";
import type { StagePhase } from "@/lib/voice-renderers";

export type PreviewPhase = Extract<StagePhase, "playing" | "waiting" | "caught-up">;

/** The sample story's clock: it loops while motion is allowed and holds mid-conversation otherwise.
 * An offset starts several previews on one page at different moments of the sample. */
function useSampleFeed(phase: PreviewPhase, hosts: readonly [string, string], offset: number): StageFeed {
  const still = useReducedMotion(), start = useRef(performance.now()), story = sampleStory;
  const position = () => (SAMPLE_START + offset + (still ? 0 : (performance.now() - start.current) / 1000)) % story.duration;
  return {
    phase, story: phase === "waiting" ? null : story, hosts,
    position,
    sample: () => {
      if (phase !== "playing") return silence;
      const at = position(), speaking = stageSpeakerAt(story, at), levels: [number, number] = [0, 0];
      if (speaking !== null) levels[speaking] = voiceAt(story, speaking, at);
      return { levels, speaking };
    },
    boundary: () => null,
  };
}

/** A live preview with the fictional sample story, in the playing, waiting or caught-up state.
 * `cover` is the story identity for its artwork and hue, the sample story's own by default.
 * A `recording` feed replaces the sample while that recording plays. */
export function PlayerStylePreview({ style, phase, hosts, compact = false, cover = "player-style-sample", offset = 0, recording }: { style: PlayerStyle; phase: PreviewPhase; hosts: readonly [string, string]; compact?: boolean; cover?: string; offset?: number; recording?: StageFeed }) {
  const sample = useSampleFeed(phase, hosts, offset), feed = recording ?? sample;
  style = resolvePlayerStyle(style, null);
  return <div className="style-preview" style={storyHueStyle(cover)} data-style={style} data-compact={compact || undefined} data-voice={recording ? "measured" : undefined}>
    <PlayerStage style={style} feed={feed} wake={[cover]} fps={30} art={<StoryCover identity={phase === "waiting" ? `${cover}-next` : cover} className="stage-cover" />} />
  </div>;
}
