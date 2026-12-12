import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useState, type ReactNode } from "react";
import { ArrowLeft, ArrowSquareOut, Info } from "@phosphor-icons/react";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Loader } from "@/components/loader";
import { developerSettingsAPI } from "@/lib/developer-settings-api";
import { formatLabel } from "@/lib/formats";
import { lineageAPI, lengthNotRecorded, type LineageKind, type PipelineNodeDetail } from "@/lib/pipeline-lineage";
import "./pipeline-node-details.css";

export type DetailTarget = { kind: LineageKind; id: string; label?: string };
const kinds: Record<LineageKind, string> = { source: "Source", article: "Article", story: "Story", segment: "Segment", station: "Station" };
const when = (at?: string) => at ? new Date(at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) : "Not recorded";
const amount = (value: number | null | undefined) => value == null ? "Not recorded" : value.toLocaleString();
const money = (value: number | null) => value == null ? "Unknown" : new Intl.NumberFormat(undefined, { style: "currency", currency: "USD", maximumFractionDigits: 6 }).format(value);
const stage = (value: string) => ({ dialogue: "Writing", editorial_review: "Checking", audio: "Voicing", speech: "Voicing", story_audio: "Voicing", segment_audio: "Voicing", story_judge: "Story review", story_matching: "Story matching", story_frame: "Story grouping", story_frame_review: "Grouping review", creator_dialogue: "Writing", creator_review: "Checking" })[value] || "Other work";
function Section({ title, children }: { title: string; children: ReactNode }) { return <section className="node-detail-section"><h3>{title}</h3>{children}</section>; }
function Rows({ rows }: { rows: [string, ReactNode][] }) { return <dl className="node-detail-facts">{rows.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>; }

/** Both the map and the player resolve the same protected, on-demand read. */
export function PipelineNodeSheet({ target, onClose }: { target: DetailTarget | null; onClose: () => void }) {
  const [value, setValue] = useState<PipelineNodeDetail | null>(null), [error, setError] = useState(false), [retry, setRetry] = useState(0);
  const [trail, setTrail] = useState<DetailTarget[]>([]);
  const active = trail.at(-1) || target;
  useEffect(() => { setTrail([]); }, [target?.kind, target?.id]);
  useEffect(() => {
    setValue(null); setError(false);
    if (!active) return;
    const controller = new AbortController();
    void lineageAPI.detail(active.kind, active.id, controller.signal).then(next => { if (!controller.signal.aborted) setValue(next); }).catch(() => { if (!controller.signal.aborted) setError(true); });
    return () => controller.abort();
  }, [active?.kind, active?.id, retry]);
  const open = (kind: LineageKind, id: string, label?: string) => setTrail(previous => [...previous, { kind, id, label }]);
  return <Dialog open={!!target} onOpenChange={open => { if (!open) onClose(); }}>
    <DialogContent className="pipeline-node-sheet" aria-describedby="node-detail-description">
      <DialogHeader>
        {trail.length > 0 && <button className="node-detail-back" onClick={() => setTrail(previous => previous.slice(0, -1))}><ArrowLeft />Back</button>}
        <DialogDescription id="node-detail-description">{active ? kinds[active.kind] : "Story details"}</DialogDescription>
        <DialogTitle>{value?.label || active?.label || "Story details"}</DialogTitle>
      </DialogHeader>
      <div className="node-detail-scroll" key={`${active?.kind}:${active?.id}`}>
        {!value && !error && <p className="node-detail-loading" role="status"><Loader />Loading details…</p>}
        {error && <div role="alert"><p>These details could not be loaded.</p><Button variant="outline" onClick={() => setRetry(value => value + 1)}>Try again</Button><ReportProblemButton fromError /></div>}
        {value && <NodeDetail value={value} open={open} />}
      </div>
    </DialogContent>
  </Dialog>;
}

function NodeDetail({ value, open }: { value: PipelineNodeDetail; open: (kind: LineageKind, id: string, label?: string) => void }) {
  const link = (kind: LineageKind, id: string, title: string) => <button className="node-detail-link" key={`${kind}:${id}`} onClick={() => open(kind, id, title)}>{title}<span aria-hidden="true">→</span></button>;
  const { source, article, story, segment, station } = value;
  return <>
    {source && <>
      <Section title="Source"><Rows rows={[["State", source.source.enabled ? "Active" : "Paused"], ["Topics", source.source.categories.join(", ") || "None"]]} />{source.source.url && <a className="node-detail-original" href={source.source.url} target="_blank" rel="noreferrer">Open feed<ArrowSquareOut /></a>}</Section>
      <Section title="Articles">{source.articles.length ? source.articles.map(item => link("article", item.id, item.title)) : <p>No articles recorded.</p>}</Section>
    </>}
    {article && <>
      <Section title="Article"><Rows rows={[["Publisher", article.report.publisher], ["Published", when(article.report.published_at)], ["Received", when(article.report.retrieved_at)]]} /><a className="node-detail-original" href={article.report.url} target="_blank" rel="noreferrer">Open original article<ArrowSquareOut /></a></Section>
      <Section title={article.evidence.used === "fuller_capture" ? "Full article" : "Feed summary"}><p className="node-detail-text">{article.evidence.text || "No article text was stored."}</p><p className="node-detail-note">Saved reporting; a published segment may use an earlier version or a shorter excerpt.</p></Section>
      {article.evidence.used === "fuller_capture" && <Section title="Original feed summary"><p className="node-detail-text">{article.evidence.feed_summary || "No feed summary was stored."}</p></Section>}
      {article.evidence.used !== "fuller_capture" && article.evidence.fuller_capture?.text && <Section title="Saved article capture"><p className="node-detail-text">{article.evidence.fuller_capture.text}</p></Section>}
      <Section title="Grouping"><p>{article.reason || article.matching?.reason || "No grouping decision was recorded."}</p>{article.matching && <p className="node-detail-note">{({ matched: "Matched to a story", none: "No same-event match", low_confidence: "Match uncertain", failed: "Matching did not finish", pending: "Matching pending" })[article.matching.status] || "Decision recorded"}</p>}{article.story_id && link("story", article.story_id, "Open story")}</Section>
      {article.versions.length > 1 && <Section title="Earlier article text">{article.versions.map(item => <details key={item.version}><summary>Version {item.version}</summary><p className="node-detail-text">{item.report.excerpt}</p>{item.report.fuller_evidence?.text && <p className="node-detail-text">{item.report.fuller_evidence.text}</p>}</details>)}</Section>}
    </>}
    {story && <>
      <Section title="Story digest"><p className="node-detail-text">{story.story.summary || "No digest was stored."}</p></Section>
      <Section title="Articles">{story.articles.map(item => link("article", item.id, `${item.publisher}: ${item.title}`))}</Section>
      <Section title="Story history">{story.versions.map(item => <article className="node-detail-revision" key={item.version}><h4>{item.version === 1 ? "First reporting" : `Update ${item.version}`}</h4><time>{when(item.updated_at)}</time><p>{item.change_reason || "No change reason was recorded."}</p><details><summary>Read digest</summary><p className="node-detail-text">{item.summary}</p></details></article>)}</Section>
      {!!story.matching.length && <Section title="Grouping decisions">{story.matching.map((item, index) => <p key={index}>{item.reason || "No reason was recorded."}</p>)}</Section>}
      <Section title="Story review"><p className="node-detail-note">Saved decisions; current station rules may have changed.</p>{story.judgments.length ? story.judgments.map((item, index) => <article key={index}><h4>{item.state !== "succeeded" ? "Review not completed" : !item.judgment.fit || item.judgment.weight === "skip" ? "Ignored" : ({ mention: "Brief", segment: "Standard", deep: "Deep" })[item.judgment.weight] || "Reviewed"}</h4>{item.station_name && <p className="node-detail-note">{item.station_name}</p>}<p>{item.judgment.reason || "No decision was recorded."}</p></article>) : <p>No story review was recorded.</p>}</Section>
      <Section title="Segments">{story.segments.length ? story.segments.map(item => link("segment", item.id, item.title)) : <p>No segment has been written.</p>}</Section>
    </>}
    {segment && <>
      <Section title="Why this story"><p>{segment.selection_reasons.length ? segment.selection_reasons.join(" ") : "No selection reason was recorded."}</p></Section>
      <Section title="Length & format"><Rows rows={[["Format", formatLabel(segment.format)], ["Why this format", segment.script.format_reason || "Not recorded"], ["Shortlist", segment.script.format_shortlist?.length ? segment.script.format_shortlist.map(formatLabel).join(" · ") : "Not recorded"], ...(segment.length ? [["Depth", ({ auto: "Auto", brief: "Brief", standard: "Standard", deep: "Deep" })[segment.length.depth]], ...(segment.length.long_form ? [["Long-form", ({ not_permitted: "Not permitted", permitted: "Permitted", preferred: "Preferred" })[segment.length.long_form]]] : []), ["Words", `${amount(segment.length.words)} of ${amount(segment.length.word_ceiling)} maximum`], ["Evidence", `${segment.length.evidence ? ({ thin: "Thin", normal: "Normal", rich: "Rich" })[segment.length.evidence] + " · " : ""}${amount(segment.length.evidence_chars)} characters`]] as [string, ReactNode][] : []), ["Reason", segment.length?.reason || segment.length_reason || lengthNotRecorded], ["Recording", segment.recordings.length ? segment.recordings.map(item => `${Math.round(item.duration_seconds)} seconds`).join(", ") : "Not recorded"]]} /></Section>
      <Section title="Stations">{segment.stations.length ? segment.stations.map(item => <div key={item.id}>{link("station", item.id, item.name)}<p className="node-detail-note">{item.publications.length} saved {item.publications.length === 1 ? "publication" : "publications"}</p></div>) : <p>No station publication recorded.</p>}</Section>
      <Section title="Listening"><Rows rows={[["Listeners", amount(segment.listening.listeners)], ["Completions", amount(segment.listening.completions)]]} />{segment.listening.note && <p className="node-detail-note">{segment.listening.note}</p>}</Section>
      <Section title="Models & cost"><Rows rows={[["Estimated cost", `${money(segment.cost.estimated_usd)}${segment.cost.unknown_cost_attempts && segment.cost.estimated_usd !== null ? " + unknown" : ""}`]]} />{segment.models.length ? <ul className="node-detail-models">{segment.models.map((item, index) => <li key={index}><span>{item.scope === "story" ? `Shared ${stage(item.stage).toLowerCase()}` : stage(item.stage)}</span><strong>{item.model || item.provider}</strong><small>{item.attempts} {item.attempts === 1 ? "attempt" : "attempts"} · {money(item.estimated_usd)}{item.unknown_cost_attempts && item.estimated_usd !== null ? " + unknown" : ""}</small></li>)}</ul> : <p className="node-detail-note">No model attempts recorded for this segment.</p>}<p className="node-detail-note">Shared models and costs cover this story’s full history.</p></Section>
      <Section title="Script">{segment.script.turns.map((turn, index) => <p className="node-detail-turn" key={index}><strong>{segment.script.hosts.find(host => host.id === turn.host_id)?.name || "Host"}</strong>{turn.text}</p>)}</Section>
      {link("story", segment.script.story_id, "Open story digest")}
    </>}
    {station && <>
      <Section title="Station"><p>{station.station.description || "No description saved."}</p><Rows rows={[["Hosts", station.station.hosts.map(host => host.name).join(" & ")], ["Sharing", ({ private: "Private", public: "Public", community: "Community" })[station.station.visibility || "public"]]]} /></Section>
      <Section title="Published segments">{station.publications.length ? station.publications.map(item => <div key={item.id}>{link("segment", item.segment_id, "Open segment")}<time className="node-detail-note">{when(item.at)}</time></div>) : <p>No publications recorded.</p>}</Section>
    </>}
  </>;
}

export function PlayerStoryDetails({ administrator, segmentID, title }: { administrator: boolean; segmentID: string; title: string }) {
  const [enabled, setEnabled] = useState<boolean | null>(null), [open, setOpen] = useState(false);
  useEffect(() => {
    setEnabled(null); setOpen(false);
    if (!administrator) return;
    const controller = new AbortController();
    void developerSettingsAPI.get(controller.signal)
      .then(value => { if (!controller.signal.aborted) setEnabled(value.show_story_details !== false); })
      .catch(() => { if (!controller.signal.aborted) setEnabled(true); });
    return () => controller.abort();
  }, [administrator]);
  if (!administrator || enabled !== true) return null;
  return <><button className="source-link player-details-button" onClick={() => setOpen(true)}><Info aria-hidden="true" />Details</button><PipelineNodeSheet key={segmentID} target={open ? { kind: "segment", id: segmentID, label: title } : null} onClose={() => setOpen(false)} /></>;
}
