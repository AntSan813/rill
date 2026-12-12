import { TRANSITION_SOUND_IDS, type LocalTransitionSound, type TransitionSound, type TransitionStyle } from "@/lib/models";

export const defaultTransitionSound: LocalTransitionSound = "chime";
export const transitionSounds: Record<TransitionSound, { name: string; line: string }> = {
  chime: { name: "Bright chime", line: "Four bright notes between stories." },
  ident: { name: "Station ident", line: "A short two-tone station signature." },
  classic: { name: "Classic chime", line: "The original three notes, at a clearer volume." },
  host: { name: "Host segue", line: "The hosts speak a short line between stories." },
};

const isSound = (value?: string | null): value is TransitionSound => TRANSITION_SOUND_IDS.some(id => id === value);

export function normalizeTransitionStyle(value?: string | null): TransitionStyle {
  return isSound(value) ? value : "station";
}

export function resolveTransitionSound(listener?: string | null, station?: string | null): TransitionSound {
  return isSound(listener) ? listener : isSound(station) ? station : defaultTransitionSound;
}

export function localTransitionSound(sound?: string | null): LocalTransitionSound {
  return isSound(sound) && sound !== "host" ? sound : defaultTransitionSound;
}
