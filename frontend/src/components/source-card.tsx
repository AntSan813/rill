import { useId, type ReactNode } from "react";
import { Badge } from "@/components/ui/badge";
import { DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { dayLabel, elapsed, timeOfDay } from "@/lib/format";
import type { SourceActivity, SourceConfig } from "@/lib/models";
import { healthView, itemsRate, sourceAddressLabel, sourceInitials, sourceKindLabel } from "@/lib/sources";
import { toneFor } from "@/lib/tone";
import "@/components/fuller-evidence.css";
import "./source-card.css";

/** All connector kinds share this shell; callers supply the available actions. */
export function SourceCard({ source, activity, topics, usage, edit, actions }: {
  source: SourceConfig; activity?: SourceActivity; topics: string[]; usage?: string; edit?: ReactNode; actions: ReactNode;
}) {
  const nameId = useId();
  const owned = !!source.owned;
  const health = activity && healthView(activity.health, owned ? "owned" : "catalog", Date.now());
  const address = owned ? sourceAddressLabel(source) : "";
  const latest = activity?.recent[0];
  return <article className={`catalog-card source-card${!source.enabled ? " catalog-paused" : ""}`} aria-labelledby={nameId}>
    <div className="source-card-identity">
      <span className="source-card-initials" data-tone={toneFor(source.id)} aria-hidden="true">{sourceInitials(source.name)}</span>
      <div className="source-card-name"><h3 id={nameId}>{source.kind === "bluesky" ? <bdi>{source.name}</bdi> : source.name}</h3><div className={`source-card-kind${source.kind === "bluesky" ? " source-card-account" : ""}`}><Badge variant="outline">{sourceKindLabel(source.kind)}</Badge><span>{source.kind === "bluesky" && address ? <bdi dir="ltr">{address}</bdi> : address || source.categories.join(" · ")}</span></div></div>
      {edit}
    </div>
    <div className="source-card-status">{health && <><Badge variant={health.variant}>{health.label}</Badge><span>{health.detail}</span></>}</div>
    <div className="source-card-activity">
      {activity && <p className="source-card-volume">{itemsRate(activity)}{owned && ` · ${source.fuller_evidence?.enabled ? "Full article" : "Summaries only"}`}</p>}
      {latest && <p className="source-card-latest">{elapsed(latest.published_at)} · {latest.title}</p>}
    </div>
    {!!topics.length && <div className="catalog-tags">{topics.map(topic => <span key={topic}>{topic}</span>)}</div>}
    <footer className="source-card-footer">
      {usage !== undefined && <p>{usage}</p>}
      <div className="source-card-actions">{actions}</div>
    </footer>
  </article>;
}

/** Shared dialog content reads only the activity already loaded by its parent. */
export function SourceItemsDialog({ source, activity }: { source: SourceConfig; activity?: SourceActivity }) {
  return <>
    <DialogHeader><DialogTitle>Recent from {source.name}</DialogTitle><DialogDescription>The newest items Rill has read from this source in the last 30 days.</DialogDescription></DialogHeader>
    <div className="admin-dialog-body source-items-dialog">
      {activity?.recent.length ? <ol className="feed-preview-items">{activity.recent.map((item, index) => <li key={`${item.url}-${index}`}><article>
        <h3><a href={item.url} target="_blank" rel="noreferrer">{item.title}</a></h3>
        <time className="feed-preview-count" dateTime={item.published_at}>{dayLabel(item.published_at)} · {timeOfDay(item.published_at)}</time>
      </article></li>)}</ol> : <p className="settings-help">Nothing read in the last 30 days.{source.owned && " Use Edit, then Preview, to check the address now."}</p>}
    </div>
  </>;
}
