// Sleeve's mark: a disc with a rill pressed into it, like a record's groove.

/** A closed wavy ring in the mark's 64-unit box: radius r, swinging by amplitude across the given lobes. */
const groove = (r: number, amplitude: number, lobes: number) => Array.from({ length: 121 }, (_, i) => {
  const angle = (i / 120) * Math.PI * 2, radius = r + Math.sin(angle * lobes) * amplitude;
  return `${i ? "L" : "M"}${(32 + Math.cos(angle) * radius).toFixed(2)} ${(32 + Math.sin(angle) * radius).toFixed(2)}`;
}).join(" ") + "Z";

const outerGroove = groove(20.5, 1.6, 7), innerGroove = groove(13, 0.9, 5), smallGroove = groove(18, 2.6, 7);

/** Below 24 px two grooves blur together, so the mark keeps one heavier groove (as favicon.svg does). */
export function RillMark({ size = 32, turning = false }: { size?: number; turning?: boolean }) {
  const small = size < 24;
  return <svg className="rill-mark" data-turning={turning || undefined} width={size} height={size} viewBox="0 0 64 64" aria-hidden="true" focusable="false">
    <circle cx="32" cy="32" r="30" fill="var(--mark-disc)" />
    <g fill="none" stroke="var(--mark-groove)">
      {small
        ? <path className="rill-mark-groove" d={smallGroove} strokeWidth="4.4" />
        : <><path className="rill-mark-groove" d={outerGroove} strokeWidth="2.6" /><path className="rill-mark-groove rill-mark-inner" d={innerGroove} strokeWidth="2.2" /></>}
    </g>
    <circle cx="32" cy="32" r={small ? 5 : 4} fill="var(--mark-groove)" />
  </svg>;
}

/** The lowercase wordmark with the disc as the dot of its i. The disc turns while audio is audible. */
export function RillWordmark({ turning = false }: { turning?: boolean }) {
  return <span className="rill-wordmark">
    <span className="sr-only">Rill</span>
    <span className="rill-wordmark-word" aria-hidden="true">r<span className="rill-wordmark-i">ı<span className="rill-wordmark-dot"><RillMark size={16} turning={turning} /></span></span>ll</span>
  </span>;
}
