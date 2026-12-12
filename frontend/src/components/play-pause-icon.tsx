import type { CSSProperties } from "react";

/** Two joined pieces keep the play triangle continuous as it becomes pause. */
export function PlayPauseIcon({ playing }: { playing: boolean }) {
  const paths = playing ? ["M6 4L10 4L10 20L6 20Z", "M14 4L18 4L18 20L14 20Z"] : ["M7 4L13 8L13 16L7 20Z", "M13 8L19 12L19 12L13 16Z"];
  return <svg className="play-pause-icon" data-playing={playing} viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false">
    {paths.map((d, index) => <path key={index} d={d} style={{ d: `path("${d}")` } as CSSProperties} />)}
  </svg>;
}
