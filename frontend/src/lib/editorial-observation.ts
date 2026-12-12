import type { Entry } from "@/lib/models";
import type { ListeningSkip } from "@/lib/listener-api";
import type { PlaybackWaitEvent } from "@/lib/playback-waits";

export type EditorialObservation = { phase: string; audible: boolean; transition: boolean; entry: Entry | null; station: boolean; adBreak?: unknown };
export type ListeningObservation = EditorialObservation & { skip?: ListeningSkip; wait?: PlaybackWaitEvent };
export const editorialAudible = (value: EditorialObservation) => value.phase === "playing" && value.audible === true && !value.transition && !value.adBreak;
