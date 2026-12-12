import type { Selection } from "@/lib/api";

export function SelectionDetails({selection,recordedAt}:{selection:Selection;recordedAt?:string}) {
  const score=selection.score;
  const rows:[string,number][]=[["Importance",score.importance],["Topic match",score.relevance],["Freshness",score.freshness],["Publisher coverage",score.coverage],["Coverage mode",score.mode],["Publisher preference",score.source_preference],["Variety adjustment",-score.diversity_penalty]];
  return <div className="selection-details">
    <ul>{selection.reasons.map(reason=><li key={reason}>{reason}</li>)}</ul>
    <p className="settings-help">{selection.publishers.join(" · ")} · Latest reporting was {selection.age_hours<24 ? `${Math.floor(selection.age_hours)} hours` : `${Number((selection.age_hours/24).toFixed(1))} days`} old at selection.{recordedAt && ` Selected with the edition from ${new Date(recordedAt).toLocaleString()}.`}</p>
    <details className="selection-score"><summary>How it ranked</summary><dl>{rows.map(([label,value])=><div key={label}><dt>{label}</dt><dd>{value>0 ? "+" : ""}{value.toFixed(2)}</dd></div>)}<div className="score-total"><dt>Selection score</dt><dd>{score.total.toFixed(2)}</dd></div></dl></details>
  </div>;
}
