import { useId, useMemo, type CSSProperties } from "react";
import { coverSeed, storyCover } from "@/lib/story-cover";

/** A story's generated cover. Size comes from CSS; the art scales with its box. */
export function StoryCover({ identity, className = "", style }: { identity: string; className?: string; style?: CSSProperties }) {
  const cover = useMemo(() => storyCover(identity), [identity]);
  // Several copies of one cover can share a page, so gradient ids are per instance.
  const id = `cover-${useId().replace(/[^\w-]/g, "")}`;
  return <span className={`story-cover ${className}`} style={style} aria-hidden="true" data-cover={coverSeed(identity)}>
    <svg viewBox="0 0 100 100" preserveAspectRatio="xMidYMid slice">
      <defs>
        <linearGradient id={`${id}-ground`} x1="0" y1="0" x2=".4" y2="1"><stop offset="0" stopColor={cover.mid} /><stop offset="1" stopColor={cover.deep} /></linearGradient>
        <radialGradient id={`${id}-light`}><stop offset="0" stopColor={cover.light} stopOpacity=".95" /><stop offset=".55" stopColor={cover.light} stopOpacity=".25" /><stop offset="1" stopColor={cover.light} stopOpacity="0" /></radialGradient>
      </defs>
      <rect width="100" height="100" fill={`url(#${id}-ground)`} />
      <circle cx={cover.glow.x} cy={cover.glow.y} r="30" fill={`url(#${id}-light)`} />
      {cover.lines.map((path, line) => <path key={line} d={path} fill="none" stroke={cover.light} strokeWidth={line === 2 ? .9 : .45} opacity={.35 + (line === 2 ? .5 : line * .05)} />)}
    </svg>
  </span>;
}
