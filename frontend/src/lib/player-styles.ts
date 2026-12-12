import { localSetting } from "@/lib/local-setting";
import { PLAYER_STYLE_IDS, type ListenerPlayerStyle, type PlayerStyle } from "@/lib/models";

/** The four player styles: how the Listen stage draws the hosts while a story plays. */
export const playerStyles: Record<PlayerStyle, { name: string; line: string }> = {
  cover: { name: "Cover ring", line: "The story's cover, with the conversation traced around its edge in each speaker's color." },
  neon: { name: "Neon faces", line: "Two neon signs, one face per host; the speaker's sign is on and its mouth follows the voice." },
  disc: { name: "Disc ring", line: "The Rill disc turns like a record while the conversation is traced around it." },
  lines: { name: "Lines", line: "Two glowing lines, each drawing its host's own voice." },
};

/** Every station starts here, and every chain of choices ends here. */
export const defaultPlayerStyle: PlayerStyle = "disc";

// Keep listening visually simple while retaining saved choices for a future return.
export const PLAYER_STYLES_ENABLED = false;

export const isPlayerStyle = (value: unknown): value is PlayerStyle => PLAYER_STYLE_IDS.includes(value as PlayerStyle);

/** The listener's own choice, then the station's default, then the system default.
 * Unknown values fall through, so an older or newer server never blanks the stage. */
export function resolvePlayerStyle(listener: ListenerPlayerStyle | null | undefined, station: PlayerStyle | null | undefined): PlayerStyle {
  if (!PLAYER_STYLES_ENABLED) return defaultPlayerStyle;
  if (listener !== "station" && isPlayerStyle(listener)) return listener;
  if (isPlayerStyle(station)) return station;
  return defaultPlayerStyle;
}

const lighter = localSetting<"off" | "on">("finalfm.lighter-visuals", ["off", "on"], "off");

/** Lighter visuals: no glow and fewer frames, remembered on this device only. */
export const useLighterVisuals = () => lighter.useValue() === "on";
export const setLighterVisuals = (on: boolean) => lighter.set(on ? "on" : "off");
