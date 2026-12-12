import type { ReactNode } from "react";
import "./stat.css";

export function Stat({ label, value, detail, progress, children }: { label: string; value: ReactNode; detail?: ReactNode; progress?: { value: number; max: number }; children?: ReactNode }) {
  return <div className="stat">
    <dl><dt>{label}</dt><dd>{value}</dd></dl>
    {progress && <progress className="stat-progress" aria-label={`${label} progress`} value={Math.min(progress.value, Math.max(1, progress.max))} max={Math.max(1, progress.max)} />}
    {detail && <p className="stat-detail">{detail}</p>}{children}
  </div>;
}
export function StatGroup({ children, compact = false }: { children: ReactNode; compact?: boolean }) {
  return <div className={`stat-group${compact ? " stat-group-compact" : ""}`}>{children}</div>;
}
