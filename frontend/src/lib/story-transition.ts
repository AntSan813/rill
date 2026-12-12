import type { LocalTransitionSound } from "@/lib/models";
import { defaultTransitionSound } from "@/lib/transition-sounds";

const phrases = [
  [220, 330, 440],
  [261.63, 392, 523.25],
  [293.66, 440, 587.33],
  [246.94, 369.99, 493.88],
  [196, 293.66, 392],
  [233.08, 349.23, 466.16],
];
const sampleRate = 24000;
const sounds = {
  classic: { notes: phrases[0], spacing: .07, decay: 13, duration: .46, harmonics: [[1, 1]], gain: .065 },
  chime: { notes: [523.25, 659.25, 783.99, 1046.5], spacing: .085, decay: 4.5, duration: 1, harmonics: [[1, 1], [2, .25]], gain: 1 },
  ident: { notes: [783.99, 1174.66], spacing: .16, decay: 3.2, duration: 1.1, harmonics: [[1, 1], [2, .3], [3, .1]], gain: 1 },
};

export const storyTransitionDuration = (sound: LocalTransitionSound) => sounds[sound].duration;

function activeRMS(samples: Float64Array): number {
  const window = Math.floor(sampleRate * .05);
  let squares = 0, active = 0;
  for (let start = 0; start < samples.length - window; start += window) {
    let square = 0;
    for (let i = start; i < start + window; i++) square += samples[i] ** 2;
    const rms = Math.sqrt(square / window);
    if (rms > 10 ** (-50 / 20)) { squares += rms ** 2; active++; }
  }
  return Math.sqrt(squares / active);
}

function match(samples: Float64Array): Float64Array {
  const gain = 10 ** (-21.5 / 20) / activeRMS(samples);
  return samples.map(value => value * gain);
}

function synth(sequence: number, sound: LocalTransitionSound): Float64Array {
  const { spacing, decay, duration, harmonics, gain } = sounds[sound];
  const phrase = phrases[sequence % phrases.length];
  const notes = sound === "classic" ? phrase : sounds[sound].notes.map(note => note * phrase[0] / phrases[0][0]);
  return Float64Array.from({ length: Math.round(sampleRate * duration) }, (_, i) => {
    const time = i / sampleRate, tail = Math.min(1, (duration - time) / .07);
    return notes.reduce((sum, frequency, note) => {
      const age = time - note * spacing;
      if (age < 0) return sum;
      const envelope = Math.min(1, age / .012) * Math.exp(-age * decay) * tail;
      return sum + harmonics.reduce((value, [harmonic, amplitude]) => value + Math.sin(2 * Math.PI * frequency * harmonic * age) * amplitude, 0) * envelope * gain;
    }, 0);
  });
}

export function storyTransitionWave(sequence: number, sound: LocalTransitionSound = defaultTransitionSound): ArrayBuffer {
  // Matching can bring quiet windows above the active threshold; remeasure the
  // normalized signal so its audible part retains the target level.
  const samples = match(match(synth(sequence, sound)));
  const buffer = new ArrayBuffer(44 + samples.length * 2);
  const view = new DataView(buffer);
  const text = (offset: number, value: string) => {
    for (let i = 0; i < value.length; i++) view.setUint8(offset + i, value.charCodeAt(i));
  };
  text(0, "RIFF");view.setUint32(4, buffer.byteLength - 8, true);
  text(8, "WAVE");text(12, "fmt ");view.setUint32(16, 16, true);
  view.setUint16(20, 1, true);view.setUint16(22, 1, true);
  view.setUint32(24, sampleRate, true);view.setUint32(28, sampleRate * 2, true);
  view.setUint16(32, 2, true);view.setUint16(34, 16, true);
  text(36, "data");view.setUint32(40, samples.length * 2, true);
  for (let i = 0; i < samples.length; i++) {
    const value = samples[i];
    if (Math.abs(value) >= .98) throw new Error("Transition sound exceeds its peak limit.");
    view.setInt16(44 + i * 2, Math.round(value * 32767), true);
  }
  return buffer;
}

export type StoryTransition = {
  finished: Promise<"ended" | "failed" | "canceled">;
  cancel: () => void;
  setVolume: (volume: number) => void;
  setRate: (rate: number) => void;
  position: () => { seconds: number; duration: number; variant: 0 | 1 | null };
};
type TransitionResult = "ended" | "failed" | "canceled";
type TransitionContinuation = (result: TransitionResult) => void;

// WebKit grants playback permission per element. Stories, host lines and cues
// change the source of the listener's persistent element; preloaders never play.
function playTransition(audio: HTMLAudioElement, url: string, duration: number, variant: 0 | 1 | null, volume: number, rate: number, release: () => void, continuePlayback?: TransitionContinuation): StoryTransition {
  let settled = false;
  let deadline = 0;
  let resolve!: (result: "ended" | "failed" | "canceled") => void;
  const finished = new Promise<"ended" | "failed" | "canceled">(done => {resolve = done;});
  const finish = (result: "ended" | "failed" | "canceled") => {
    if (settled) return;
    settled = true;
    window.clearTimeout(deadline);
    audio.onended = audio.onerror = audio.onstalled = null;
    // Failure can leave a cue audible. Stop and detach it before either a
    // fallback cue or device speech continues; only successful recorded
    // handoffs may replace the source without unloading first.
    if (result !== "ended" || !continuePlayback) {
      audio.pause(); audio.removeAttribute("src"); audio.load();
    }
    // Native ended must replace the source and call play in this same stack.
    // Resolving `finished` first would insert a promise turn into iOS handoff.
    if (continuePlayback && result !== "canceled") continuePlayback(result);
    release();
    resolve(result);
  };
  const setRate = (value: number) => {
    audio.playbackRate = variant === null ? 1 : value;
    window.clearTimeout(deadline);
    deadline = window.setTimeout(() => finish("failed"), Math.min(24000, Math.max(0, duration - audio.currentTime) / audio.playbackRate * 1000 + (variant === null ? 740 : 1200)));
  };
  audio.onended = () => finish("ended");
  audio.onerror = audio.onstalled = () => finish("failed");
  audio.src = url;
  audio.load();
  audio.volume = Math.max(0, Math.min(1, volume));
  setRate(rate);
  void audio.play().catch(() => finish("failed"));
  return {finished,cancel:()=>finish("canceled"),setVolume:value=>{audio.volume=Math.max(0,Math.min(1,value));},setRate,position:()=>({seconds:audio.currentTime,duration,variant})};
}

// Use an already buffered short host line. Never wait for a speech request at
// the boundary; the player selects the local cue when this asset is not ready.
export function playHostTransition(audio: HTMLAudioElement, buffered: HTMLAudioElement, sourceURL: string, volume: number, rate: number, release: () => void, continuePlayback?: TransitionContinuation): StoryTransition {
  const match = sourceURL.match(/\/transitions\/[^/]+\/[^/]+\/([01])\/audio(?:[?#]|$)/);
  const variant = match ? Number(match[1]) as 0 | 1 : null;
  return playTransition(audio, buffered.src, buffered.duration, variant, volume, rate, release, continuePlayback);
}

export function playStoryTransition(audio: HTMLAudioElement, sequence: number, volume: number, sound: LocalTransitionSound = defaultTransitionSound, continuePlayback?: TransitionContinuation): StoryTransition {
  const url = URL.createObjectURL(new Blob([storyTransitionWave(sequence, sound)], {type:"audio/wav"}));
  return playTransition(audio, url, storyTransitionDuration(sound), null, volume, 1, () => URL.revokeObjectURL(url), continuePlayback);
}

let silentSource = "";
/** Called synchronously by explicit listening gestures, before preparation
 * awaits a response. Silence unlocks the same element for delayed/device speech
 * starts without counting as listening or being mistaken for a boundary cue. */
export function unlockStoryAudio(audio: HTMLAudioElement) {
  if (audio.src || !navigator.userActivation?.isActive) return;
  if (!silentSource) {
    const wave = storyTransitionWave(0, "classic");
    new Uint8Array(wave, 44).fill(0);
    silentSource = `data:audio/wav;base64,${btoa(String.fromCharCode(...new Uint8Array(wave)))}`;
  }
  audio.src = silentSource;
  const clear = () => {
    // A delayed resolution must not stop a story that has replaced the silence.
    if (audio.src !== silentSource) return;
    audio.pause(); audio.removeAttribute("src"); audio.load();
  };
  void audio.play().then(clear, clear);
}
